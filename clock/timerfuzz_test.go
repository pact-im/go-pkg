package clock_test

import (
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

// Pair-stream encoding for FuzzEventTimer:
//
// Each 2-byte chunk (data[i], data[i+1]) encodes (opcode, arg) where
// opcode = data[i] % fuzzTimerOpCount selects a fuzzTimerOp* action and arg
// scales the duration parameter in seconds.
const (
	fuzzTimerOpReset byte = iota
	fuzzTimerOpStop
	fuzzTimerOpRecv
	fuzzTimerOpAdvance
	fuzzTimerOpCount
)

const (
	fuzzTimerResetSpan   = 7 // d in [-1s, 5s]
	fuzzTimerResetOffset = 1
	fuzzTimerAdvSpan     = 7 // d in [0s, 6s]
)

// FuzzEventTimer checks the portable fallback timer over bareScheduler against
// a reference single-shot timer model across arbitrary Reset/Stop/Recv/Advance
// sequences.
func FuzzEventTimer(f *testing.F) {
	f.Add([]byte{
		fuzzTimerOpReset, 2, fuzzTimerOpAdvance, 2, fuzzTimerOpStop, 0,
		fuzzTimerOpReset, 2, fuzzTimerOpAdvance, 1, fuzzTimerOpRecv, 1,
	})
	f.Add([]byte{
		fuzzTimerOpReset, 0, fuzzTimerOpRecv, 0, fuzzTimerOpStop, 0,
		fuzzTimerOpReset, 5, fuzzTimerOpAdvance, 5, fuzzTimerOpRecv, 1,
	})
	f.Add([]byte{
		fuzzTimerOpReset, 3, fuzzTimerOpReset, 1, fuzzTimerOpAdvance, 1,
		fuzzTimerOpReset, 4, fuzzTimerOpAdvance, 4, fuzzTimerOpRecv, 1,
	})

	f.Fuzz(func(t *testing.T, data []byte) {
		synctest.Test(t, func(t *testing.T) {
			fc := fakeclock.Unix()
			tm := clock.New(bareScheduler{fc}).Timer(time.Hour)
			tm.Stop()

			var (
				armed   bool
				pending bool
				when    int64
				mono    int64
				chFull  bool
				chVal   int64
			)

			for i := 0; i+1 < len(data); i += 2 {
				op := data[i] % fuzzTimerOpCount
				arg := int64(data[i+1])
				switch op {
				case fuzzTimerOpReset:
					d := (arg % fuzzTimerResetSpan) - fuzzTimerResetOffset
					tm.Reset(time.Duration(d) * time.Second)
					synctest.Wait()
					armed = true
					if d <= 0 {
						pending = false
						chFull = true
						chVal = mono
					} else {
						pending = true
						when = mono + d
						chFull = false
					}
				case fuzzTimerOpStop:
					got := tm.Stop()
					synctest.Wait()
					if got != armed {
						t.Fatalf("Stop() = %v, want %v", got, armed)
					}
					armed = false
					pending = false
					chFull = false
				case fuzzTimerOpRecv:
					if chFull {
						expectChan(t, tm.C(), time.Unix(chVal, 0).UTC())
						armed = false
						chFull = false
					} else {
						expectEmpty(t, tm.C())
					}
				case fuzzTimerOpAdvance:
					d := arg % fuzzTimerAdvSpan
					fc.Advance(time.Duration(d) * time.Second)
					synctest.Wait()
					mono += d
					if pending && when <= mono {
						pending = false
						chFull = true
						chVal = mono
					}
				}

				if (len(tm.C()) > 0) != chFull {
					t.Fatalf("chan full=%v, want %v", len(tm.C()) > 0, chFull)
				}
			}

			tm.Stop()
			synctest.Wait()
		})
	})
}
