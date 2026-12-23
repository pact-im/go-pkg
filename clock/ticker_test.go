package clock_test

import (
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

func TestTicker(t *testing.T) {
	t.Run("StaleFree", func(t *testing.T) {
		for _, h := range allClockHarnesses() {
			t.Run(h.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, advance := h.make()
					start := c.Now()

					tk := c.Ticker(time.Second)
					advance(time.Second)
					expectChan(t, tk.C(), start.Add(time.Second))

					// Slow receiver: two periods elapse without reading; first kept, second dropped.
					advance(time.Second)
					advance(time.Second)
					expectChan(t, tk.C(), start.Add(2*time.Second))
					expectEmpty(t, tk.C())

					// Stop drains unread tick.
					advance(time.Second)
					tk.Stop()
					expectEmpty(t, tk.C())
					advance(2 * time.Second)
					expectEmpty(t, tk.C())

					// Reset restarts stopped ticker and drains unread ticks on subsequent Reset.
					tk.Reset(time.Second)
					advance(time.Second)
					tk.Reset(2 * time.Second)
					expectEmpty(t, tk.C())

					advance(time.Second)
					expectEmpty(t, tk.C())

					advance(time.Second)
					expectChan(t, tk.C(), start.Add(9*time.Second))
					tk.Stop()
				})
			})
		}
	})

	t.Run("NonPositivePanics", func(t *testing.T) {
		for _, h := range allClockHarnesses() {
			t.Run(h.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					c, _ := h.make()
					func() {
						defer func() {
							if recover() == nil {
								t.Fatal("Ticker(0) did not panic")
							}
						}()
						c.Ticker(0)
					}()

					tk := c.Ticker(time.Second)
					defer tk.Stop()
					defer func() {
						if recover() == nil {
							t.Fatal("Ticker.Reset(-1) did not panic")
						}
					}()
					tk.Reset(-1)
				})
			})
		}
	})
}

func TestEventTickerAdversarial(t *testing.T) {
	t.Run("TickThenStopCancelsNextSync", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tk := clock.New(s).Ticker(time.Second)

			ts1 := time.Unix(1, 0).UTC()
			s.event(1).fire(ts1)
			got := <-tk.C()
			if !got.Equal(ts1) {
				t.Fatalf("tick 1 = %v, want %v", got, ts1)
			}

			// Event 2 is already installed before tick 1 is sent, so Stop cancels it immediately.
			tk.Stop()
			if s.event(2).State() != evStopped {
				t.Fatalf("ev2 state = %v, want evStopped", s.event(2).State())
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("OvertakenTickNoReorder", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tk := clock.New(s).Ticker(time.Second)

			ts1 := time.Unix(1, 0).UTC()
			ts2 := time.Unix(2, 0).UTC()
			gate := newStepGate()

			s.onSched = func(id int, _ time.Duration, ev *scriptedEvent) {
				if id == 2 {
					ev.fire(ts2)
					gate.entered <- id
					<-gate.release
				}
			}

			s.event(1).fire(ts1)
			<-gate.entered

			got := <-tk.C()
			if !got.Equal(ts2) {
				t.Fatalf("received %v, want newer tick %v", got, ts2)
			}

			close(gate.release)
			synctest.Wait()

			expectEmpty(t, tk.C())
			if s.event(3).State() != evActive {
				t.Fatalf("ev3 state = %v, want evActive", s.event(3).State())
			}

			tk.Stop()
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("StopDuringTickSchedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tk := clock.New(s).Ticker(time.Second)
			gate := newStepGate()

			s.onSched = func(id int, _ time.Duration, _ *scriptedEvent) {
				if id == 2 {
					gate.entered <- id
					<-gate.release
				}
			}

			s.event(1).fire(time.Unix(1, 0).UTC())
			<-gate.entered

			tk.Stop()
			close(gate.release)
			synctest.Wait()

			expectEmpty(t, tk.C())
			if s.event(2).State() != evStopped {
				t.Fatalf("ev2 state = %v, want evStopped", s.event(2).State())
			}
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})

	t.Run("ResetDuringTickSchedule", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := newScriptedScheduler()
			tk := clock.New(s).Ticker(time.Second)
			gate := newStepGate()

			s.onSched = func(id int, _ time.Duration, _ *scriptedEvent) {
				if id == 2 {
					gate.entered <- id
					<-gate.release
				}
			}

			s.event(1).fire(time.Unix(1, 0).UTC())
			<-gate.entered

			tk.Reset(5 * time.Second) // schedules ev3
			close(gate.release)
			synctest.Wait()

			expectEmpty(t, tk.C())
			if s.event(2).State() != evStopped {
				t.Fatalf("ev2 state = %v, want evStopped", s.event(2).State())
			}
			if s.event(3).State() != evActive {
				t.Fatalf("ev3 state = %v, want evActive", s.event(3).State())
			}

			tsNew := time.Unix(10, 0).UTC()
			s.event(3).fire(tsNew)
			got := <-tk.C()
			if !got.Equal(tsNew) {
				t.Fatalf("post-Reset tick = %v, want %v", got, tsNew)
			}

			tk.Stop()
			if n := s.activeCount(); n != 0 {
				t.Fatalf("leaked %d active events", n)
			}
		})
	})
}
