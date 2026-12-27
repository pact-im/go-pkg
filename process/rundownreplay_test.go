package process_test

import (
	"testing"

	"go.pact.im/x/process"
)

type itfRundown struct {
	Closed bool   `json:"closed"`
	Refs   itfInt `json:"refs"`
}

type itfRundownState struct {
	Rundown     itfRundown `json:"rundown"`
	ClosedCount itfInt     `json:"closedCount"`
}

type itfRundownFrame struct {
	Action string          `json:"mbt::actionTaken"`
	State  itfRundownState `json:"rundownSmall::rundown::s"`
}

func chanClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestQuintRundownReplay(t *testing.T) {
	traces := loadITFTraces[itfRundownFrame](t, "rundown*.itf.json")

	t.Run("ActionCoverage", func(t *testing.T) {
		assertITFActionCoverage(t, traces, func(f itfRundownFrame) string { return f.Action }, []string{
			"acquire", "release", "close",
		})
	})

	for _, tr := range traces {
		t.Run(tr.name, func(t *testing.T) {
			var r process.Rundown
			done := r.Done()
			prevClosed := false

			for i, st := range tr.states {
				switch st.Action {
				case "init":
				case "acquire":
					if !r.Acquire() {
						t.Fatalf("step %d (acquire): Acquire() = false, want true", i)
					}
				case "release":
					r.Release()
				case "close":
					if got := r.Close(); got != !prevClosed {
						t.Fatalf("step %d (close): Close() = %v, want %v", i, got, !prevClosed)
					}
				default:
					t.Fatalf("step %d: unknown rundown action %q", i, st.Action)
				}

				want := st.State
				if got := r.Closed(); got != want.Rundown.Closed {
					t.Fatalf("step %d (%s): Closed() = %v, want %v", i, st.Action, got, want.Rundown.Closed)
				}
				if got := r.Len(); got != int(want.Rundown.Refs) {
					t.Fatalf("step %d (%s): Len() = %d, want %d", i, st.Action, got, want.Rundown.Refs)
				}
				wantDrained := want.ClosedCount == 1
				if got := chanClosed(done); got != wantDrained {
					t.Fatalf("step %d (%s): Done() closed = %v, want %v", i, st.Action, got, wantDrained)
				}
				if wantDrained && !chanClosed(r.Done()) {
					t.Fatalf("step %d (%s): subsequent Done() not closed", i, st.Action)
				}
				if want.Rundown.Closed && r.Acquire() {
					t.Fatalf("step %d (%s): Acquire() = true after Close, want false", i, st.Action)
				}
				prevClosed = want.Rundown.Closed
			}
		})
	}
}
