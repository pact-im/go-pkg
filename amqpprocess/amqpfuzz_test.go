package amqpprocess

import (
	"errors"
	"testing"
	"testing/synctest"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Byte-stream encoding for FuzzConnChannel:
//
//	bits 0..3: opcode (fuzzAMQP*)
//	bit  4:    channel selector (0 -> channel 1, 1 -> channel 2)
const (
	fuzzAMQPOpMask  byte = 0x0F
	fuzzAMQPChanBit byte = 1 << 4
)

const (
	fuzzAMQPConnDialOk byte = iota
	fuzzAMQPConnDrop
	fuzzAMQPConnNotifyClose
	fuzzAMQPChanStart
	fuzzAMQPChanOpenOk
	fuzzAMQPChanOpenFail
	fuzzAMQPChanDrop
	fuzzAMQPLeaseAcquire
	fuzzAMQPLeaseRelease
	fuzzAMQPWaiterStart
	fuzzAMQPWaiterCancel
	fuzzAMQPChanStop
)

// FuzzConnChannel drives connCore and two channelHandles with arbitrary
// interleaved operations under [testing/synctest], verifying monotonic
// connection generations, lease/waiter cleanup, and fail-fast invariants.
func FuzzConnChannel(f *testing.F) {
	f.Add([]byte{
		fuzzAMQPConnDialOk, fuzzAMQPChanStart, fuzzAMQPChanOpenOk,
		fuzzAMQPLeaseAcquire, fuzzAMQPChanStop, fuzzAMQPLeaseRelease,
	})
	f.Add([]byte{
		fuzzAMQPChanStart, fuzzAMQPWaiterStart, fuzzAMQPConnDialOk,
		fuzzAMQPChanOpenOk, fuzzAMQPWaiterCancel, fuzzAMQPChanDrop,
	})
	f.Add([]byte{
		fuzzAMQPConnDialOk, fuzzAMQPChanStart, fuzzAMQPChanStart | fuzzAMQPChanBit,
		fuzzAMQPChanOpenOk, fuzzAMQPChanOpenOk | fuzzAMQPChanBit,
		fuzzAMQPConnDrop, fuzzAMQPConnNotifyClose, fuzzAMQPConnDialOk,
	})

	f.Fuzz(func(t *testing.T, ops []byte) {
		synctest.Test(t, func(t *testing.T) {
			h := newReplayHarness()
			defer h.cleanup(t)

			h.startConn(t.Context())
			var prevGen uint64

			for _, b := range ops {
				op := b & fuzzAMQPOpMask
				id := 1
				if b&fuzzAMQPChanBit != 0 {
					id = 2
				}
				rc := h.chans[id]

				switch op {
				case fuzzAMQPConnDialOk:
					h.conn.mu.Lock()
					needDial := h.conn.epoch == nil
					h.conn.mu.Unlock()
					if needDial {
						fc := newFakeConn()
						h.curConn = fc
						select {
						case h.dialGate <- fc:
							synctest.Wait()
						default:
						}
					}
				case fuzzAMQPConnDrop:
					if h.curConn != nil && !h.curConn.IsClosed() {
						h.curConn.drop(&amqp.Error{Code: 320, Reason: "fuzz"}, true)
						synctest.Wait()
					}
				case fuzzAMQPConnNotifyClose:
					if h.curConn != nil && h.curConn.IsClosed() {
						h.curConn.signalNotifyClose(&amqp.Error{Code: 320, Reason: "fuzz"})
						synctest.Wait()
					}
				case fuzzAMQPChanStart:
					if !rc.running {
						rc.start(t.Context(), &h.conn)
					}
				case fuzzAMQPChanOpenOk:
					if rc.running {
						select {
						case rc.openGate <- nil:
							synctest.Wait()
						default:
						}
					}
				case fuzzAMQPChanOpenFail:
					if rc.running {
						select {
						case rc.openGate <- errors.New("fuzz setup fail"):
							synctest.Wait()
						default:
						}
					}
				case fuzzAMQPChanDrop:
					rc.mu.Lock()
					ch := rc.curCh
					rc.mu.Unlock()
					if ch != nil && !ch.IsClosed() {
						ch.drop(&amqp.Error{Code: 404, Reason: "fuzz"})
						synctest.Wait()
					}
				case fuzzAMQPLeaseAcquire:
					if a, err := rc.handle.acquire(t.Context(), true); err == nil {
						rc.leases = append(rc.leases, a)
						synctest.Wait()
					}
				case fuzzAMQPLeaseRelease:
					if len(rc.leases) > 0 {
						rc.releaseLease(t)
					}
				case fuzzAMQPWaiterStart:
					if rc.running && len(rc.waiters) < 2 {
						rc.startWaiter(t.Context())
					}
				case fuzzAMQPWaiterCancel:
					if len(rc.waiters) > 0 {
						rc.cancelWaiter(t)
					}
				case fuzzAMQPChanStop:
					if rc.running {
						rc.stopGraceful()
						for len(rc.leases) > 0 {
							rc.releaseLease(t)
						}
						for len(rc.waiters) > 0 {
							rc.cancelWaiter(t)
						}
						rc.waitDone(t)
					}
				}

				h.conn.mu.Lock()
				gen := h.conn.nextGen
				h.conn.mu.Unlock()
				if gen < prevGen {
					t.Fatalf("nextGen regressed from %d to %d", prevGen, gen)
				}
				prevGen = gen
			}
		})
	})
}
