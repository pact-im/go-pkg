package clock_test

import (
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
	"go.pact.im/x/clock/fakeclock"
)

// Pair-stream encoding for FuzzEventTimer and FuzzEventTicker:
//
// Each 2-byte chunk (data[i], data[i+1]) encodes (opcode, arg) where
// opcode = data[i] % fuzzClockOpCount selects a fuzzClockOp* action and arg
// scales the duration parameter in seconds within the range constants below.
const (
	fuzzClockOpReset byte = iota
	fuzzClockOpStop
	fuzzClockOpRecv
	fuzzClockOpAdvance
	fuzzClockOpCount
)

const (
	fuzzTimerResetSpan   = 7 // d in [-1s, 5s]
	fuzzTimerResetOffset = 1
	fuzzTimerAdvSpan     = 7 // d in [0s, 6s]

	fuzzTickerPeriodSpan = 4 // p in [1s, 4s]
	fuzzTickerAdvSpan    = 5 // d in [1s, 5s]
)

// FuzzEventTimer checks the portable fallback timer over bareScheduler against
// a reference single-shot timer model across arbitrary Reset/Stop/Recv/Advance
// sequences.
func FuzzEventTimer(f *testing.F) {
	f.Add([]byte{
		fuzzClockOpReset, 2, fuzzClockOpAdvance, 2, fuzzClockOpStop, 0,
		fuzzClockOpReset, 2, fuzzClockOpAdvance, 1, fuzzClockOpRecv, 1,
	})
	f.Add([]byte{
		fuzzClockOpReset, 0, fuzzClockOpRecv, 0, fuzzClockOpStop, 0,
		fuzzClockOpReset, 5, fuzzClockOpAdvance, 5, fuzzClockOpRecv, 1,
	})
	f.Add([]byte{
		fuzzClockOpReset, 3, fuzzClockOpReset, 1, fuzzClockOpAdvance, 1,
		fuzzClockOpReset, 4, fuzzClockOpAdvance, 4, fuzzClockOpRecv, 1,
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
				op := data[i] % fuzzClockOpCount
				arg := int64(data[i+1])
				switch op {
				case fuzzClockOpReset:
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
				case fuzzClockOpStop:
					got := tm.Stop()
					synctest.Wait()
					if got != armed {
						t.Fatalf("Stop() = %v, want %v", got, armed)
					}
					armed = false
					pending = false
					chFull = false
				case fuzzClockOpRecv:
					if chFull {
						expectChan(t, tm.C(), time.Unix(chVal, 0).UTC())
						armed = false
						chFull = false
					} else {
						expectEmpty(t, tm.C())
					}
				case fuzzClockOpAdvance:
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

// FuzzEventTicker checks the portable fallback ticker over bareScheduler across
// arbitrary Reset/Stop/Recv/Advance sequences, asserting no stale or
// non-monotonic ticks and an empty channel while stopped.
func FuzzEventTicker(f *testing.F) {
	f.Add([]byte{
		fuzzClockOpReset, 2, fuzzClockOpAdvance, 2, fuzzClockOpRecv, 0,
		fuzzClockOpAdvance, 2, fuzzClockOpStop, 0, fuzzClockOpAdvance, 5,
		fuzzClockOpRecv, 0,
	})
	f.Add([]byte{
		fuzzClockOpReset, 1, fuzzClockOpAdvance, 1, fuzzClockOpAdvance, 1,
		fuzzClockOpReset, 3, fuzzClockOpRecv, 0, fuzzClockOpAdvance, 3,
		fuzzClockOpRecv, 0, fuzzClockOpStop, 0,
	})
	f.Add([]byte{
		fuzzClockOpReset, 3, fuzzClockOpAdvance, 3, fuzzClockOpStop, 0,
		fuzzClockOpRecv, 0, fuzzClockOpReset, 2, fuzzClockOpAdvance, 2,
		fuzzClockOpRecv, 0, fuzzClockOpStop, 0,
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
				op := data[i] % fuzzClockOpCount
				arg := int64(data[i+1])
				switch op {
				case fuzzClockOpReset:
					p := (arg % fuzzTickerPeriodSpan) + 1
					tk.Reset(time.Duration(p) * time.Second)
					synctest.Wait()
					running = true
					hasRecv = false
					genStart = fc.Now()
					expectEmpty(t, tk.C())
				case fuzzClockOpStop:
					tk.Stop()
					synctest.Wait()
					running = false
					hasRecv = false
					expectEmpty(t, tk.C())
				case fuzzClockOpRecv:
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
				case fuzzClockOpAdvance:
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
