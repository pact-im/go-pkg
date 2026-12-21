package testrun

import (
	"context"
	"fmt"
	"slices"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

// Mode controls which packages go test runs after applying updates.
type Mode string

const (
	// ModeNone skips running tests.
	ModeNone Mode = "none"
	// ModeWork tests all packages in the active workspace or module.
	ModeWork Mode = "work"
	// ModeAll tests all packages in the build graph (go test all).
	ModeAll Mode = "all"
)

// ParseMode parses a -test flag value.
func ParseMode(raw string) (Mode, error) {
	switch m := Mode(raw); m {
	case "", ModeNone:
		return ModeNone, nil
	case ModeWork, ModeAll:
		return m, nil
	default:
		return "", fmt.Errorf("invalid test mode %q (expected none, work, or all)", raw)
	}
}

// Report is the structured test execution summary included in reports.
type Report struct {
	Mode           Mode                  `json:"mode"`
	Failed         bool                  `json:"failed"`
	PassedPackages int                   `json:"passedPackages"`
	FailedPackages []string              `json:"failedPackages,omitzero"`
	SkippedCount   int                   `json:"skippedPackages,omitzero"`
	Events         []toolchain.TestEvent `json:"events,omitzero"`
	Stderr         string                `json:"stderr,omitzero"`
	DecodeError    string                `json:"decodeError,omitzero"`
	RawTail        string                `json:"rawTail,omitzero"`
}

// Run executes go test -json for ws according to mode, short, and race.
// It returns (nil, nil) when mode is ModeNone.
func Run(
	ctx context.Context,
	ws *workspace.Workspace,
	runner toolchain.Runner,
	mode Mode,
	short, race bool,
) (*Report, error) {
	if mode == "" || mode == ModeNone {
		return nil, nil
	}

	patterns := testPatterns(ws, mode)
	out, err := runner.RunTests(ctx, ws.Root, ws.WorkFile, toolchain.TestOptions{
		Patterns: patterns,
		Short:    short,
		Race:     race,
	})
	if err != nil {
		return nil, err
	}

	rep := &Report{
		Mode:   mode,
		Failed: out.Failed,
		Events: out.Events,
		Stderr: string(out.Stderr),
	}
	if out.DecodeErr != nil {
		rep.DecodeError = out.DecodeErr.Error()
		rep.RawTail = string(out.RawTail)
	}

	summarizePackages(rep)
	return rep, nil
}

func testPatterns(ws *workspace.Workspace, mode Mode) []string {
	if mode == ModeAll {
		return []string{"all"}
	}
	if ws.WorkFile != "" {
		return []string{"work"}
	}
	relDirs := ws.RelDirs()
	if len(relDirs) == 0 || (len(relDirs) == 1 && relDirs[0] == ".") {
		return []string{"./..."}
	}
	out := make([]string, 0, len(relDirs))
	for _, d := range relDirs {
		if d == "." {
			out = append(out, "./...")
		} else {
			out = append(out, "./"+d+"/...")
		}
	}
	return out
}

func summarizePackages(rep *Report) {
	var failed []string
	seenFail := make(map[string]bool)
	for _, ev := range rep.Events {
		if ev.Test != "" || ev.Package == "" {
			continue
		}
		switch ev.Action {
		case "pass":
			rep.PassedPackages++
		case "skip":
			rep.SkippedCount++
		case "fail":
			if !seenFail[ev.Package] {
				seenFail[ev.Package] = true
				failed = append(failed, ev.Package)
			}
		}
	}
	slices.Sort(failed)
	rep.FailedPackages = failed
}
