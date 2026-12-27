package process_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"go.pact.im/x/process"
)

const (
	goRundownTraceSeeds = 20
	goRundownTraceSteps = 25
	goRundownMaxRefs    = 4
)

type goRundownFrame struct {
	Action string          `json:"mbt::actionTaken"`
	Picks  struct{}        `json:"mbt::nondetPicks"`
	State  itfRundownState `json:"rundownSmall::rundown::s"`
}

// TestRecordRundownGoTraces drives the real [process.Rundown] implementation
// with deterministic randomized schedules and writes ITF traces to
// [testing.T.ArtifactDir] for reverse validation by Lean's `tracecheck`
// (`Go → Lean`).
func TestRecordRundownGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	for seed := range uint64(goRundownTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(seed+1, 0xD04E))
			frames := recordRundownRun(t, rng)
			writeITFTrace(t, dir, fmt.Sprintf("rundown_go%d.itf.json", seed), frames)
		})
	}
}

func recordRundownRun(t *testing.T, rng *rand.Rand) []goRundownFrame {
	t.Helper()

	var r process.Rundown
	done := r.Done()
	drained := false
	var closedCount int64

	snapshot := func(act string) goRundownFrame {
		if !drained && chanClosed(done) {
			drained = true
			closedCount++
		}
		return goRundownFrame{
			Action: act,
			State: itfRundownState{
				Rundown: itfRundown{
					Closed: r.Closed(),
					Refs:   itfInt(r.Len()),
				},
				ClosedCount: itfInt(closedCount),
			},
		}
	}

	frames := []goRundownFrame{snapshot("init")}
	postDrainCloses := 0

	for range goRundownTraceSteps {
		var choices []string
		if !r.Closed() && r.Len() < goRundownMaxRefs {
			choices = append(choices, "acquire")
		}
		if r.Len() > 0 {
			choices = append(choices, "release")
		}
		if !drained || postDrainCloses < 2 {
			choices = append(choices, "close")
		}
		if len(choices) == 0 {
			break
		}

		act := choices[rng.IntN(len(choices))]
		switch act {
		case "acquire":
			if !r.Acquire() {
				t.Fatal("Acquire() = false while not closed")
			}
		case "release":
			r.Release()
		case "close":
			wasClosed := r.Closed()
			if got := r.Close(); got != !wasClosed {
				t.Fatalf("Close() = %v, want %v", got, !wasClosed)
			}
			if drained {
				postDrainCloses++
			}
		}
		frames = append(frames, snapshot(act))
	}

	return frames
}
