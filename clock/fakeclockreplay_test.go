package clock_test

import (
	"encoding/json/v2"
	"testing"
	"time"

	"go.pact.im/x/clock/fakeclock"
)

type itfFakeClockItem struct {
	Active bool   `json:"active"`
	Ch     itfTag `json:"ch"`
}

type itfFakeClockState struct {
	Action string                       `json:"mbt::actionTaken"`
	Picks  map[string]itfOption[itfInt] `json:"mbt::nondetPicks"`
	State  struct {
		Wall  itfInt                           `json:"wall"`
		Items itfMap[itfInt, itfFakeClockItem] `json:"items"`
	} `json:"fakeclockSmall::fakeclock::s"`
}

func TestQuintFakeClockReplay(t *testing.T) {
	traces := loadITFTraces[itfFakeClockState](t, "fakeclock*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(s itfFakeClockState) string { return s.Action }, []string{
			"timerReset", "timerStop", "tickerReset", "tickerStop",
			"recv", "advance", "nextEvent", "setWall", "addWall",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			const unit = time.Second
			base := time.Unix(0, 0).UTC()
			states := tr.states

			fc := fakeclock.Time(base.Add(100 * unit))
			tm := fc.Timer(time.Hour)
			tm.Stop()
			tk := fc.Ticker(time.Hour)
			tk.Stop()

			for i, st := range states {
				switch st.Action {
				case "init":
				case "timerReset":
					tm.Reset(time.Duration(st.Picks["d"].must(t)) * unit)
				case "timerStop":
					prev := states[i-1].State.Items[1]
					want := prev.Active || prev.Ch.Tag == "ChFull"
					if got := tm.Stop(); got != want {
						t.Fatalf("step %d (timerStop): Stop() = %v, want %v", i, got, want)
					}
				case "tickerReset":
					tk.Reset(time.Duration(st.Picks["p"].must(t)) * unit)
				case "tickerStop":
					tk.Stop()
				case "recv":
					id := st.Picks["id"].must(t)
					var wall itfInt
					if err := json.Unmarshal(states[i-1].State.Items[id].Ch.Value, &wall); err != nil {
						t.Fatalf("step %d (recv %d): unmarshal ChFull: %v", i, id, err)
					}
					ch := tm.C()
					if id == 2 {
						ch = tk.C()
					}
					expectChan(t, ch, base.Add(time.Duration(wall)*unit))
				case "advance":
					fc.Advance(time.Duration(st.Picks["adv"].must(t)) * unit)
				case "nextEvent":
					if _, ok := fc.Next(); !ok {
						t.Fatalf("step %d (nextEvent): Next() = false, want true", i)
					}
				case "setWall":
					fc.SetWall(base.Add(time.Duration(st.Picks["w"].must(t)) * unit))
				case "addWall":
					fc.AddWall(time.Duration(st.Picks["dw"].must(t)) * unit)
				default:
					t.Fatalf("step %d: unknown fakeclock action %q", i, st.Action)
				}

				wantNow := base.Add(time.Duration(st.State.Wall) * unit)
				if got := fc.Now(); !got.Equal(wantNow) {
					t.Fatalf("step %d (%s): Now() = %v, want %v", i, st.Action, got, wantNow)
				}
				if got, want := len(tm.C()) > 0, st.State.Items[1].Ch.Tag == "ChFull"; got != want {
					t.Fatalf("step %d (%s): timer chan full=%v, want %v", i, st.Action, got, want)
				}
				if got, want := len(tk.C()) > 0, st.State.Items[2].Ch.Tag == "ChFull"; got != want {
					t.Fatalf("step %d (%s): ticker chan full=%v, want %v", i, st.Action, got, want)
				}
			}
		})
	}
}
