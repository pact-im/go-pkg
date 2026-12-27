package clock_test

import (
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

// Pair-stream encoding for FuzzEventTicker:
//
// Each 2-byte chunk (data[i], data[i+1]) encodes (opcode, arg) where
// opcode = data[i] % fuzzTickerOpCount selects a fuzzTickerOp* action and arg
// scales the duration parameter in seconds.
const (
	fuzzTickerOpReset byte = iota
	fuzzTickerOpStop
	fuzzTickerOpRecv
	fuzzTickerOpAdvance
	fuzzTickerOpCount
)

const (
	fuzzTickerPeriodSpan = 4 // p in [1s, 4s]
	fuzzTickerAdvSpan    = 5 // d in [1s, 5s]
)

// FuzzEventTicker checks the portable fallback ticker over bareScheduler across
// arbitrary Reset/Stop/Recv/Advance sequences, asserting no stale or
// non-monotonic ticks and an empty channel while stopped.
func FuzzEventTicker(f *testing.F) {
	f.Add([]byte{
		fuzzTickerOpReset, 2, fuzzTickerOpAdvance, 2, fuzzTickerOpRecv, 0,
		fuzzTickerOpAdvance, 2, fuzzTickerOpStop, 0, fuzzTickerOpAdvance, 5,
		fuzzTickerOpRecv, 0,
	})
	f.Add([]byte{
		fuzzTickerOpReset, 1, fuzzTickerOpAdvance, 1, fuzzTickerOpAdvance, 1,
		fuzzTickerOpReset, 3, fuzzTickerOpRecv, 0, fuzzTickerOpAdvance, 3,
		fuzzTickerOpRecv, 0, fuzzTickerOpStop, 0,
	})
	f.Add([]byte{
		fuzzTickerOpReset, 3, fuzzTickerOpAdvance, 3, fuzzTickerOpStop, 0,
		fuzzTickerOpRecv, 0, fuzzTickerOpReset, 2, fuzzTickerOpAdvance, 2,
		fuzzTickerOpRecv, 0, fuzzTickerOpStop, 0,
	})

	f.Fuzz(func(t *testing.T, data []byte) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Unix()
			tk := clock.New(bareScheduler{fc}).Ticker(time.Hour)
			tk.Stop()

			var (
				running  bool
				lastRecv time.Time
				hasRecv  bool
				genStart time.Time
			)

			for i := 0; i+1 < len(data); i += 2 {
				op := data[i] % fuzzTickerOpCount
				arg := int64(data[i+1])
				switch op {
				case fuzzTickerOpReset:
					p := (arg % fuzzTickerPeriodSpan) + 1
					tk.Reset(time.Duration(p) * time.Second)
					synctest.Wait()
					running = true
					hasRecv = false
					genStart = fc.Now()
					expectEmpty(t, tk.C())
				case fuzzTickerOpStop:
					tk.Stop()
					synctest.Wait()
					running = false
					hasRecv = false
					expectEmpty(t, tk.C())
				case fuzzTickerOpRecv:
					select {
					case got := <-tk.C():
						if !running {
							t.Fatalf("received tick %v from stopped ticker", got)
						}
						if !got.After(genStart) {
							t.Fatalf("stale tick %v not after genStart %v", got, genStart)
						}
						if hasRecv && !got.After(lastRecv) {
							t.Fatalf("non-monotonic tick %v after %v", got, lastRecv)
						}
						lastRecv = got
						hasRecv = true
					default:
					}
				case fuzzTickerOpAdvance:
					d := (arg % fuzzTickerAdvSpan) + 1
					fc.Advance(time.Duration(d) * time.Second)
					synctest.Wait()
					if !running {
						expectEmpty(t, tk.C())
					}
				}
			}

			tk.Stop()
			synctest.Wait()
		})
	})
}
