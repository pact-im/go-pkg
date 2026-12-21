package syncer

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

const defaultMaxRounds = 8

// Options configures Converge.
type Options struct {
	// MaxRounds bounds the number of work-sync -> tidy rounds (default 8).
	MaxRounds int
	// Concurrency limits parallel go mod tidy executions per replace layer.
	Concurrency int
	// Progress, if non-nil, receives human-readable status updates.
	Progress func(string)
}

// Result summarizes a converged synchronization pass.
type Result struct {
	Rounds         int      `json:"rounds"`
	TidiedModules  int      `json:"tidiedModules"`
	ChangedModules []string `json:"changedModules,omitzero"`
}

// DiffKind identifies whether a line was added or removed by go work sync.
type DiffKind string

const (
	// DiffAdded marks a line added by go work sync relative to go mod tidy.
	DiffAdded DiffKind = "+"
	// DiffRemoved marks a line removed by go work sync relative to go mod tidy.
	DiffRemoved DiffKind = "-"
)

// DiffLine represents a single added or removed line in an oscillation diff.
type DiffLine struct {
	Kind DiffKind `json:"kind"`
	Text string   `json:"text"`
}

// ModuleOscillation captures the exact go.mod/go.sum lines oscillating between
// go mod tidy and go work sync for one module.
type ModuleOscillation struct {
	RelDir    string     `json:"dir"`
	GoModDiff []DiffLine `json:"goModDiff,omitzero"`
	GoSumDiff []DiffLine `json:"goSumDiff,omitzero"`
}

// OscillationError is returned when go work sync and GOWORK=off go mod tidy
// enter a cycle rather than converging to a fixed point.
type OscillationError struct {
	CycleRounds int                 `json:"cycleRounds"`
	Round       int                 `json:"round"`
	Modules     []ModuleOscillation `json:"modules"`
}

// Error implements the error interface.
func (e *OscillationError) Error() string {
	dirs := make([]string, len(e.Modules))
	for i, m := range e.Modules {
		dirs[i] = m.RelDir
	}
	return fmt.Sprintf(
		"go work sync and go mod tidy oscillated (cycle of %d round(s) detected at round %d) on: %s",
		e.CycleRounds, e.Round, strings.Join(dirs, ", "),
	)
}

// NoConvergenceError is returned when MaxRounds is exhausted without reaching
// a fixed point or detecting a repeated state.
type NoConvergenceError struct {
	MaxRounds      int      `json:"maxRounds"`
	ChangedModules []string `json:"changedModules,omitzero"`
}

// Error implements the error interface.
func (e *NoConvergenceError) Error() string {
	return fmt.Sprintf(
		"go work sync and go mod tidy did not converge after %d rounds (still changing: %s)",
		e.MaxRounds, strings.Join(e.ChangedModules, ", "),
	)
}

// Converge runs GOWORK=off go mod tidy and (in workspace mode) go work sync
// until both operations produce zero changes, or returns an OscillationError /
// NoConvergenceError.
func Converge(
	ctx context.Context,
	ws *workspace.Workspace,
	runner toolchain.Runner,
	opts Options,
) (*Result, error) {
	maxRounds := opts.MaxRounds
	if maxRounds <= 0 {
		maxRounds = defaultMaxRounds
	}
	concurrency := opts.Concurrency
	if concurrency <= 0 {
		concurrency = min(max(runtime.GOMAXPROCS(0), 1), 4)
	}
	log := func(msg string) {
		if opts.Progress != nil {
			opts.Progress(msg)
		}
	}

	initialSnap, err := workspace.TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
	if err != nil {
		return nil, err
	}

	log("tidying workspace modules")
	tidied, err := tidySubset(ctx, ws, nil, runner, concurrency)
	if err != nil {
		return nil, err
	}

	afterTidy, err := workspace.TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
	if err != nil {
		return nil, err
	}

	// Single-module or non-go.work mode needs no go work sync loop.
	if ws.WorkFile == "" {
		return &Result{
			Rounds:         1,
			TidiedModules:  tidied,
			ChangedModules: workspace.ChangedModules(initialSnap, afterTidy),
		}, nil
	}

	seen := map[[32]byte]int{
		afterTidy.Digest: 0,
	}

	var lastChanged []string
	for round := 1; round <= maxRounds; round++ {
		log(fmt.Sprintf("syncing workspace (round %d)", round))
		if err := runner.WorkSync(ctx, ws.Root, ws.WorkFile); err != nil {
			return nil, err
		}

		afterSync, err := workspace.TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
		if err != nil {
			return nil, err
		}

		if afterSync.Digest == afterTidy.Digest {
			return &Result{
				Rounds:         round,
				TidiedModules:  tidied,
				ChangedModules: workspace.ChangedModules(initialSnap, afterSync),
			}, nil
		}

		syncChanged := workspace.ChangedModules(afterTidy, afterSync)
		lastChanged = syncChanged
		dirty := ws.LocalReplaceDependents(syncChanged)

		log(fmt.Sprintf("tidying %d changed module(s) after sync (round %d)", len(dirty), round))
		n, err := tidySubset(ctx, ws, dirty, runner, concurrency)
		if err != nil {
			return nil, err
		}
		tidied += n

		nextTidy, err := workspace.TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
		if err != nil {
			return nil, err
		}

		if prevRound, ok := seen[nextTidy.Digest]; ok {
			mods := computeOscillations(nextTidy, afterSync)
			if len(mods) == 0 {
				mods = computeOscillations(afterTidy, afterSync)
			}
			return nil, &OscillationError{
				CycleRounds: round - prevRound,
				Round:       round,
				Modules:     mods,
			}
		}

		seen[nextTidy.Digest] = round
		afterTidy = nextTidy
	}

	return nil, &NoConvergenceError{
		MaxRounds:      maxRounds,
		ChangedModules: lastChanged,
	}
}

func tidySubset(
	ctx context.Context,
	ws *workspace.Workspace,
	subset map[string]bool,
	runner toolchain.Runner,
	concurrency int,
) (int, error) {
	layers := ws.LocalReplaceLayers(subset)
	total := 0
	for _, layer := range layers {
		if len(layer) == 1 || concurrency <= 1 {
			for _, m := range layer {
				if err := runner.ModTidy(ctx, m.AbsDir); err != nil {
					return total, err
				}
				total++
			}
			continue
		}

		layerCtx, cancel := context.WithCancel(ctx)
		sem := make(chan struct{}, min(concurrency, len(layer)))
		var (
			firstErrMu sync.Mutex
			firstErr   error
			wg         sync.WaitGroup
		)
		recordErr := func(err error) {
			firstErrMu.Lock()
			if firstErr == nil || (ctx.Err() == nil && errors.Is(firstErr, context.Canceled) && !errors.Is(err, context.Canceled)) {
				firstErr = err
			}
			firstErrMu.Unlock()
			cancel()
		}
		for _, m := range layer {
			wg.Go(func() {
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-layerCtx.Done():
					return
				}
				if err := runner.ModTidy(layerCtx, m.AbsDir); err != nil {
					recordErr(err)
				}
			})
		}
		wg.Wait()
		cancel()

		if firstErr != nil {
			return total, firstErr
		}
		if err := ctx.Err(); err != nil {
			return total, err
		}
		total += len(layer)
	}
	return total, nil
}

func computeOscillations(tidySnap, syncSnap *workspace.Snapshot) []ModuleOscillation {
	changed := workspace.ChangedModules(tidySnap, syncSnap)
	out := make([]ModuleOscillation, 0, len(changed))
	for _, relDir := range changed {
		tFiles := tidySnap.Modules[relDir]
		sFiles := syncSnap.Modules[relDir]
		var modOsc ModuleOscillation
		modOsc.RelDir = relDir
		if !bytes.Equal(tFiles.GoMod, sFiles.GoMod) {
			modOsc.GoModDiff = diffLines(tFiles.GoMod, sFiles.GoMod)
		}
		if tFiles.HasGoSum != sFiles.HasGoSum || !bytes.Equal(tFiles.GoSum, sFiles.GoSum) {
			modOsc.GoSumDiff = diffLines(tFiles.GoSum, sFiles.GoSum)
		}
		out = append(out, modOsc)
	}
	return out
}
