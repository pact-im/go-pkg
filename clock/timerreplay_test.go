package clock_test

import (
	"encoding/json/v2"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

type itfTimerEvent struct {
	Gen   itfInt `json:"gen"`
	State itfTag `json:"state"`
}

func (e itfTimerEvent) eventStateTag() string { return e.State.Tag }

type itfTimerState struct {
	Action string                       `json:"mbt::actionTaken"`
	Picks  map[string]itfOption[itfInt] `json:"mbt::nondetPicks"`
	State  struct {
		AbsState   itfTag                        `json:"absState"`
		Ch         itfTag                        `json:"ch"`
		InstalledE itfTag                        `json:"installedE"`
		Events     itfMap[itfInt, itfTimerEvent] `json:"events"`
	} `json:"timerSmall::timer::s"`
}

func TestQuintTimerReplay(t *testing.T) {
	traces := loadITFTraces[itfTimerState](t, "timer*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(s itfTimerState) string { return s.Action }, []string{
			"resetStart", "resetCancelOld", "resetSchedule", "resetInstall", "resetCancelNew",
			"stopStart", "stopCancelOld", "schedExpire", "fireCommit", "recv",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				states := tr.states
				s := newReplayScheduler()
				tm := clock.New(s).Timer(time.Hour)
				tm.Stop()
				s.arm()

				stopResult := make(map[int]chan bool)
				stopExpected := make(map[int]bool)

				for i, st := range states {
					switch st.Action {
					case "init":
					case "resetStart":
						owner := ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}
						s.mu.Lock()
						s.nextSchedOwner = owner
						s.nextStopOwner = owner
						s.mu.Unlock()
						go tm.Reset(time.Second)
						synctest.Wait()
					case "resetCancelOld":
						owner := ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}
						s.releaseStopGate(t, owner, new(owner))
					case "resetSchedule":
						s.releaseGate(t, s.schedEntry, ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}, "Schedule entry")
					case "resetInstall":
						s.releaseSchedRet(t, ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))})
					case "resetCancelNew":
						s.releaseStopGate(t, ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}, nil)
					case "stopStart":
						tid := int(st.Picks["tid"].must(t))
						wantActive := states[i-1].State.AbsState.Tag == "AbsArmed"
						resCh := make(chan bool, 1)
						stopResult[tid] = resCh
						stopExpected[tid] = wantActive
						s.mu.Lock()
						s.nextStopOwner = ownerKey{kind: "thread", id: tid}
						s.mu.Unlock()
						go func() { resCh <- tm.Stop() }()
						synctest.Wait()
						if states[i-1].State.InstalledE.Tag == "NoEid" {
							if got := <-resCh; got != wantActive {
								t.Fatalf("step %d (stopStart): Stop() = %v, want %v", i, got, wantActive)
							}
							delete(stopResult, tid)
						}
					case "stopCancelOld":
						tid := int(st.Picks["tid"].must(t))
						s.releaseStopGate(t, ownerKey{kind: "thread", id: tid}, nil)
						if got := <-stopResult[tid]; got != stopExpected[tid] {
							t.Fatalf("step %d (stopCancelOld): Stop() = %v, want %v", i, got, stopExpected[tid])
						}
						delete(stopResult, tid)
					case "schedExpire":
						s.expire(t, int(st.Picks["eid"].must(t)))
					case "fireCommit":
						rawID := st.Picks["eid"].must(t)
						eid := int(rawID)
						ts := time.Unix(int64(st.State.Events[rawID].Gen), 0).UTC()
						s.mu.Lock()
						cb := s.pendingCB[eid]
						delete(s.pendingCB, eid)
						s.mu.Unlock()
						go cb(ts)
						synctest.Wait()
					case "recv":
						var prev struct {
							TS itfInt `json:"ts"`
						}
						if err := json.Unmarshal(states[i-1].State.Ch.Value, &prev); err != nil {
							t.Fatalf("step %d: unmarshal ChFull: %v", i, err)
						}
						expectChan(t, tm.C(), time.Unix(int64(prev.TS), 0).UTC())
					default:
						t.Fatalf("step %d: unknown timer action %q", i, st.Action)
					}

					if got, want := len(tm.C()) > 0, st.State.Ch.Tag == "ChFull"; got != want {
						t.Fatalf("step %d (%s): chan full=%v, want %v", i, st.Action, got, want)
					}
					checkReplayEvents(t, i, st.Action, s, st.State.Events)
				}

				s.drainAll()
				synctest.Wait()
				tm.Stop()
			})
		})
	}
}
