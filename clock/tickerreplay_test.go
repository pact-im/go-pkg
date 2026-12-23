package clock_test

import (
	"encoding/json/v2"
	"testing"
	"testing/synctest"
	"time"

	"go.pact.im/x/clock"
)

type itfTickerEvent struct {
	Gen   itfInt `json:"gen"`
	Step  itfInt `json:"step"`
	State itfTag `json:"state"`
}

func (e itfTickerEvent) eventStateTag() string { return e.State.Tag }

type itfTickerState struct {
	Action string                       `json:"mbt::actionTaken"`
	Picks  map[string]itfOption[itfInt] `json:"mbt::nondetPicks"`
	State  struct {
		Ch     itfTag                         `json:"ch"`
		Events itfMap[itfInt, itfTickerEvent] `json:"events"`
	} `json:"tickerSmall::ticker::s"`
}

func TestQuintTickerReplay(t *testing.T) {
	traces := loadITFTraces[itfTickerState](t, "ticker*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(s itfTickerState) string { return s.Action }, []string{
			"resetStart", "resetCancelOld", "resetSchedule", "resetInstall", "resetCancelNew",
			"stopStart", "stopCancelOld", "schedExpire",
			"tickBegin", "tickSchedule", "tickCommit", "tickCancelNew", "recv",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				states := tr.states
				s := newReplayScheduler()
				tk := clock.New(s).Ticker(time.Hour)
				tk.Stop()
				s.arm()

				for i, st := range states {
					switch st.Action {
					case "init":
					case "resetStart":
						owner := ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}
						s.mu.Lock()
						s.nextSchedOwner = owner
						s.nextStopOwner = owner
						s.mu.Unlock()
						go tk.Reset(time.Second)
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
						s.mu.Lock()
						s.nextStopOwner = ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}
						s.mu.Unlock()
						go tk.Stop()
						synctest.Wait()
					case "stopCancelOld":
						s.releaseStopGate(t, ownerKey{kind: "thread", id: int(st.Picks["tid"].must(t))}, nil)
					case "schedExpire":
						s.expire(t, int(st.Picks["eid"].must(t)))
					case "tickBegin":
						rawID := st.Picks["eid"].must(t)
						eid := int(rawID)
						ev := st.State.Events[rawID]
						ts := time.Unix(int64(ev.Gen)*1000+int64(ev.Step), 0).UTC()
						s.mu.Lock()
						s.nextSchedOwner = ownerKey{kind: "tick", id: eid}
						cb := s.pendingCB[eid]
						delete(s.pendingCB, eid)
						s.mu.Unlock()
						go cb(ts)
						synctest.Wait()
					case "tickSchedule":
						s.releaseGate(t, s.schedEntry, ownerKey{kind: "tick", id: int(st.Picks["eid"].must(t))}, "Schedule entry")
					case "tickCommit":
						s.releaseSchedRet(t, ownerKey{kind: "tick", id: int(st.Picks["eid"].must(t))})
					case "tickCancelNew":
						s.releaseStopGate(t, ownerKey{kind: "tick", id: int(st.Picks["eid"].must(t))}, nil)
					case "recv":
						var prev struct {
							Gen  itfInt `json:"gen"`
							Step itfInt `json:"step"`
						}
						if err := json.Unmarshal(states[i-1].State.Ch.Value, &prev); err != nil {
							t.Fatalf("step %d: unmarshal ChFull: %v", i, err)
						}
						expectChan(t, tk.C(), time.Unix(int64(prev.Gen)*1000+int64(prev.Step), 0).UTC())
					default:
						t.Fatalf("step %d: unknown ticker action %q", i, st.Action)
					}

					if got, want := len(tk.C()) > 0, st.State.Ch.Tag == "ChFull"; got != want {
						t.Fatalf("step %d (%s): chan full=%v, want %v", i, st.Action, got, want)
					}
					checkReplayEvents(t, i, st.Action, s, st.State.Events)
				}

				s.drainAll()
				synctest.Wait()
				tk.Stop()
			})
		})
	}
}
