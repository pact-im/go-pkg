package fakeclock_test

import (
	"testing"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

// Pair-stream encoding for FuzzFakeClock:
//
// Each 2-byte chunk (ops[i], ops[i+1]) encodes (opcode, arg) where
// opcode = ops[i] % fuzzFCOpCount selects a fuzzFCOp* transition and arg scales
// durations or wall-clock offsets in fuzzFCUnit increments.
const (
	fuzzFCOpTimerReset byte = iota
	fuzzFCOpTimerStop
	fuzzFCOpTickerReset
	fuzzFCOpTickerStop
	fuzzFCOpTimerRecv
	fuzzFCOpTickerRecv
	fuzzFCOpAdvance
	fuzzFCOpNext
	fuzzFCOpSetWall
	fuzzFCOpAddWall
	fuzzFCOpCount
)

const (
	fuzzFCUnit           = time.Millisecond
	fuzzFCBaseUnixSec    = 1000
	fuzzFCTimerResetSpan = 13 // d in [-2ms, 10ms]
	fuzzFCTimerResetOff  = 2
	fuzzFCTickerSpan     = 8   // p in [1ms, 8ms]
	fuzzFCAdvanceSpan    = 16  // d in [0ms, 15ms]
	fuzzFCSetWallSpan    = 200 // w in [-100ms, 99ms] relative to base
	fuzzFCSetWallOffset  = 100
	fuzzFCAddWallSpan    = 101 // dw in [-50ms, 50ms]
	fuzzFCAddWallOffset  = 50
)

// FuzzFakeClock checks [fakeclock.Clock] (dual monotonic/wall axes, timers,
// tickers, Next, SetWall, and AddWall) against an in-test reference model.
func FuzzFakeClock(f *testing.F) {
	f.Add([]byte{
		fuzzFCOpTimerReset, 5, fuzzFCOpTimerRecv, 0, fuzzFCOpAdvance, 3,
		fuzzFCOpNext, 0, fuzzFCOpTickerRecv, 0, fuzzFCOpTickerReset, 3,
		fuzzFCOpTimerRecv, 0, fuzzFCOpAdvance, 4, fuzzFCOpSetWall, 10,
		fuzzFCOpAddWall, 5,
	})
	f.Add([]byte{
		fuzzFCOpTimerReset, 0, fuzzFCOpTimerStop, 0, fuzzFCOpTickerReset, 10,
		fuzzFCOpAdvance, 25, fuzzFCOpTimerRecv, 0, fuzzFCOpNext, 0,
		fuzzFCOpSetWall, 8, fuzzFCOpAddWall, 9,
	})
	f.Add([]byte{
		fuzzFCOpTickerReset, 4, fuzzFCOpAdvance, 11, fuzzFCOpSetWall, 200,
		fuzzFCOpAddWall, 50, fuzzFCOpNext, 0, fuzzFCOpTickerReset, 3,
		fuzzFCOpTimerStop, 0,
	})

	f.Fuzz(func(t *testing.T, ops []byte) {
		base := time.Unix(fuzzFCBaseUnixSec, 0).UTC()

		fc := fakeclock.Time(base)
		tm := fc.Timer(time.Hour)
		tm.Stop()
		tk := fc.Ticker(time.Hour)
		tk.Stop()

		var (
			mono        int64
			wall        int64
			timerActive bool
			timerWhen   int64
			timerChFull bool
			timerChVal  int64

			tickerActive bool
			tickerWhen   int64
			tickerOrigin int64
			tickerPeriod int64
			tickerChFull bool
			tickerChVal  int64
		)

		fireDue := func() {
			if timerActive && timerWhen <= mono {
				timerActive = false
				if !timerChFull {
					timerChFull = true
					timerChVal = wall
				}
			}
			if tickerActive && tickerWhen <= mono {
				if !tickerChFull {
					tickerChFull = true
					tickerChVal = wall
				}
				delay := mono - tickerWhen
				tickerWhen += tickerPeriod * (1 + delay/tickerPeriod)
			}
		}

		for i := 0; i+1 < len(ops); i += 2 {
			op := ops[i] % fuzzFCOpCount
			arg := int64(ops[i+1])
			switch op {
			case fuzzFCOpTimerReset:
				d := (arg % fuzzFCTimerResetSpan) - fuzzFCTimerResetOff
				tm.Reset(time.Duration(d) * fuzzFCUnit)
				if d <= 0 {
					timerActive = false
					timerChFull = true
					timerChVal = wall
				} else {
					timerActive = true
					timerWhen = mono + d
					timerChFull = false
				}
			case fuzzFCOpTimerStop:
				want := timerActive || timerChFull
				if got := tm.Stop(); got != want {
					t.Fatalf("Timer.Stop() = %v, want %v", got, want)
				}
				timerActive = false
				timerChFull = false
			case fuzzFCOpTickerReset:
				p := (arg % fuzzFCTickerSpan) + 1
				tk.Reset(time.Duration(p) * fuzzFCUnit)
				tickerActive = true
				tickerOrigin = mono
				tickerPeriod = p
				tickerWhen = mono + p
				tickerChFull = false
			case fuzzFCOpTickerStop:
				tk.Stop()
				tickerActive = false
				tickerChFull = false
			case fuzzFCOpTimerRecv:
				if timerChFull {
					expectChan(t, tm.C(), base.Add(time.Duration(timerChVal)*fuzzFCUnit))
					timerChFull = false
				} else {
					expectEmpty(t, tm.C())
				}
			case fuzzFCOpTickerRecv:
				if tickerChFull {
					expectChan(t, tk.C(), base.Add(time.Duration(tickerChVal)*fuzzFCUnit))
					tickerChFull = false
				} else {
					expectEmpty(t, tk.C())
				}
			case fuzzFCOpAdvance:
				d := arg % fuzzFCAdvanceSpan
				fc.Advance(time.Duration(d) * fuzzFCUnit)
				mono += d
				wall += d
				fireDue()
			case fuzzFCOpNext:
				gotWall, gotOK := fc.Next()
				hasActive := timerActive || tickerActive
				if gotOK != hasActive {
					t.Fatalf("Next() ok=%v, want %v", gotOK, hasActive)
				}
				if hasActive {
					var nextWhen int64
					switch {
					case timerActive && tickerActive:
						nextWhen = min(timerWhen, tickerWhen)
					case timerActive:
						nextWhen = timerWhen
					default:
						nextWhen = tickerWhen
					}
					wall += nextWhen - mono
					mono = nextWhen
					fireDue()
				}
				if !gotWall.Equal(base.Add(time.Duration(wall) * fuzzFCUnit)) {
					t.Fatalf("Next() wall=%v, want %v", gotWall, base.Add(time.Duration(wall)*fuzzFCUnit))
				}
			case fuzzFCOpSetWall:
				w := (arg % fuzzFCSetWallSpan) - fuzzFCSetWallOffset
				fc.SetWall(base.Add(time.Duration(w) * fuzzFCUnit))
				wall = w
			case fuzzFCOpAddWall:
				dw := (arg % fuzzFCAddWallSpan) - fuzzFCAddWallOffset
				fc.AddWall(time.Duration(dw) * fuzzFCUnit)
				wall += dw
			}

			if got := fc.Now(); !got.Equal(base.Add(time.Duration(wall) * fuzzFCUnit)) {
				t.Fatalf("Now() = %v, want %v", got, base.Add(time.Duration(wall)*fuzzFCUnit))
			}
			if (len(tm.C()) > 0) != timerChFull {
				t.Fatalf("timer chan full=%v, want %v", len(tm.C()) > 0, timerChFull)
			}
			if (len(tk.C()) > 0) != tickerChFull {
				t.Fatalf("ticker chan full=%v, want %v", len(tk.C()) > 0, tickerChFull)
			}
			if tickerActive && (tickerWhen-tickerOrigin)%tickerPeriod != 0 {
				t.Fatalf("ticker phase drift: when=%d origin=%d period=%d", tickerWhen, tickerOrigin, tickerPeriod)
			}
		}
	})
}
