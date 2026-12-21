package testrun

import (
	"context"
	"fmt"
	"slices"
	"strings"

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

// InvalidModeError is returned when a -test mode string is not recognized.
type InvalidModeError struct {
	Value string
}

// Error implements the [error] interface.
func (e *InvalidModeError) Error() string {
	if e == nil {
		return "invalid test mode"
	}
	return fmt.Sprintf("invalid test mode %q (expected none, work, or all)", e.Value)
}

// ParseMode parses a -test flag value.
func ParseMode(raw string) (Mode, error) {
	switch m := Mode(raw); m {
	case "", ModeNone:
		return ModeNone, nil
	case ModeWork, ModeAll:
		return m, nil
	default:
		return "", &InvalidModeError{Value: raw}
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

	rep := &Report{Mode: mode}
	targets := buildTestTargets(ws, mode)

	var stderrParts, decodeErrs, rawTails []string
	for _, t := range targets {
		out, err := runner.RunTests(ctx, t.dir, t.workFile, toolchain.TestOptions{
			Patterns: t.patterns,
			Short:    short,
			Race:     race,
		})
		if err != nil {
			return nil, err
		}
		if out.Failed {
			rep.Failed = true
		}
		rep.Events = append(rep.Events, out.Events...)
		if len(out.Stderr) > 0 {
			stderrParts = append(stderrParts, string(out.Stderr))
		}
		if out.DecodeErr != nil {
			decodeErrs = append(decodeErrs, out.DecodeErr.Error())
		}
		if len(out.RawTail) > 0 {
			rawTails = append(rawTails, string(out.RawTail))
		}
	}
	rep.Stderr = strings.Join(stderrParts, "\n")
	rep.DecodeError = strings.Join(decodeErrs, "; ")
	rep.RawTail = strings.Join(rawTails, "\n")

	summarizePackages(rep)
	return rep, nil
}

type testTarget struct {
	dir      string
	workFile string
	patterns []string
}

func buildTestTargets(ws *workspace.Workspace, mode Mode) []testTarget {
	if ws.WorkFile != "" {
		pat := "work"
		if mode == ModeAll {
			pat = "all"
		}
		return []testTarget{{
			dir:      ws.Root,
			workFile: ws.WorkFile,
			patterns: []string{pat},
		}}
	}
	pat := "./..."
	if mode == ModeAll {
		pat = "all"
	}
	if len(ws.Modules) == 0 {
		return []testTarget{{dir: ws.Root, patterns: []string{pat}}}
	}
	targets := make([]testTarget, 0, len(ws.Modules))
	for _, m := range ws.Modules {
		targets = append(targets, testTarget{
			dir:      m.AbsDir,
			patterns: []string{pat},
		})
	}
	return targets
}

func summarizePackages(rep *Report) {
	var failed []string
	seenFail := make(map[string]bool)
	for _, ev := range rep.Events {
		if ev.Test != "" || ev.Package == "" {
			continue
		}
		switch ev.Action {
		case toolchain.TestActionPass:
			rep.PassedPackages++
		case toolchain.TestActionSkip:
			rep.SkippedCount++
		case toolchain.TestActionFail:
			if !seenFail[ev.Package] {
				seenFail[ev.Package] = true
				failed = append(failed, ev.Package)
			}
		}
	}
	slices.Sort(failed)
	rep.FailedPackages = failed
}
