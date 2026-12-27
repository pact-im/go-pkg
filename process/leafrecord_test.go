package process_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"testing"
	"testing/synctest"

	"go.pact.im/x/process"
)

const goLeafTraceSeeds = 20

type goLeafFrame struct {
	Action string `json:"mbt::actionTaken"`
	Picks  struct {
		HasStop itfOption[bool]   `json:"hasStop"`
		Err     itfOption[itfTag] `json:"err"`
	} `json:"mbt::nondetPicks"`
	State struct {
		HasStop        bool   `json:"hasStop"`
		ParentCanceled bool   `json:"parentCanceled"`
		BgCanceled     bool   `json:"bgCanceled"`
		Fg             itfTag `json:"fg"`
		Main           itfTag `json:"main"`
		CBErr          itfTag `json:"cbErr"`
		StopErr        itfTag `json:"stopErr"`
		RunErr         itfTag `json:"runErr"`
		ResultErr      itfTag `json:"resultErr"`
	} `json:"s"`
}

// TestRecordLeafGoTraces drives the real [process.Leaf] implementation with
// deterministic randomized schedules under [testing/synctest] and writes ITF
// traces to [testing.T.ArtifactDir] for reverse validation by Lean's
// `tracecheck` (`Go → Lean`).
func TestRecordLeafGoTraces(t *testing.T) {
	dir := t.ArtifactDir()
	for seed := range uint64(goLeafTraceSeeds) {
		t.Run(fmt.Sprintf("seed%d", seed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				rng := rand.New(rand.NewPCG(seed+1, 0x1EAF))
				frames := recordLeafRun(t, rng, seed%2 == 0)
				writeITFTrace(t, dir, fmt.Sprintf("leaf_go%d.itf.json", seed), frames)
			})
		})
	}
}

func recordLeafRun(t *testing.T, rng *rand.Rand, hasStop bool) []goLeafFrame {
	t.Helper()

	errCB := errors.New("go cb err")
	errStop := errors.New("go stop err")
	errRun := errors.New("go run err")

	tagForErr := func(err error) string {
		switch {
		case err == nil:
			return "ErrNone"
		case errors.Is(err, errCB):
			return "ErrCB"
		case errors.Is(err, errStop):
			return "ErrStop"
		case errors.Is(err, errRun):
			return "ErrRun"
		default:
			t.Fatalf("unexpected error %v", err)
			return ""
		}
	}

	parentCtx, parentCancel := context.WithCancel(t.Context())
	defer parentCancel()

	fgRelease := make(chan error, 1)
	cbRelease := make(chan error, 1)
	stopRelease := make(chan error, 1)
	bgCtxCh := make(chan context.Context, 1)
	runDone := make(chan error, 1)

	var stopFn func(context.Context) error
	if hasStop {
		stopFn = func(_ context.Context) error { return <-stopRelease }
	}
	runner := process.Leaf(func(bgctx context.Context) error {
		bgCtxCh <- bgctx
		return <-fgRelease
	}, stopFn)

	go func() {
		runDone <- runner.Run(parentCtx, func(_ context.Context) error {
			return <-cbRelease
		})
	}()
	synctest.Wait()
	bgCtx := <-bgCtxCh

	parentCanceled := false
	fgStage := "FgRunning"
	mainStage := "MInCB"
	cbErrTag := "ErrNone"
	stopErrTag := "ErrNone"
	runErrTag := "ErrNone"
	resErrTag := "ErrNone"

	snapshot := func(act, errPick string, initHasStop *bool) goLeafFrame {
		var f goLeafFrame
		f.Action = act
		if initHasStop != nil {
			f.Picks.HasStop = itfSome(*initHasStop)
		}
		if errPick != "" {
			f.Picks.Err = itfSome(itfUnitTag(errPick))
		}
		f.State.HasStop = hasStop
		f.State.ParentCanceled = parentCanceled
		f.State.BgCanceled = bgCtx.Err() != nil
		f.State.Fg = itfUnitTag(fgStage)
		f.State.Main = itfUnitTag(mainStage)
		f.State.CBErr = itfUnitTag(cbErrTag)
		f.State.StopErr = itfUnitTag(stopErrTag)
		f.State.RunErr = itfUnitTag(runErrTag)
		f.State.ResultErr = itfUnitTag(resErrTag)
		return f
	}

	frames := []goLeafFrame{snapshot("init", "", &hasStop)}

	for mainStage != "MDone" {
		var choices []string
		if fgStage == "FgRunning" {
			choices = append(choices, "fgFinish")
		}
		if mainStage == "MInCB" {
			choices = append(choices, "mainFinishCB")
		}
		if mainStage == "MInStop" {
			choices = append(choices, "mainFinishStop")
		}
		if mainStage == "MJoining" && fgStage == "FgDone" {
			choices = append(choices, "mainJoin")
		}
		if !parentCanceled {
			choices = append(choices, "parentCancel")
		}

		switch choices[rng.IntN(len(choices))] {
		case "fgFinish":
			var err error
			if rng.IntN(2) == 1 {
				err = errRun
			}
			runErrTag = tagForErr(err)
			fgStage = "FgDone"
			fgRelease <- err
			synctest.Wait()
			frames = append(frames, snapshot("fgFinish", runErrTag, nil))
		case "mainFinishCB":
			var err error
			if rng.IntN(2) == 1 {
				err = errCB
			}
			cbErrTag = tagForErr(err)
			if hasStop {
				mainStage = "MInStop"
			} else {
				mainStage = "MJoining"
			}
			cbRelease <- err
			synctest.Wait()
			frames = append(frames, snapshot("mainFinishCB", cbErrTag, nil))
		case "mainFinishStop":
			var err error
			if rng.IntN(2) == 1 {
				err = errStop
			}
			stopErrTag = tagForErr(err)
			mainStage = "MJoining"
			stopRelease <- err
			synctest.Wait()
			frames = append(frames, snapshot("mainFinishStop", stopErrTag, nil))
		case "mainJoin":
			got := <-runDone
			mainStage = "MDone"
			resErrTag = tagForErr(got)
			frames = append(frames, snapshot("mainJoin", "", nil))
		case "parentCancel":
			parentCanceled = true
			parentCancel()
			synctest.Wait()
			frames = append(frames, snapshot("parentCancel", "", nil))
		}
	}

	return frames
}
