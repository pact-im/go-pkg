package cli

import (
	"context"
	"flag"
	"io"
	"slices"
	"strconv"

	"go.pact.im/x/goupdate/internal/syncer"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/ui"
	"go.pact.im/x/goupdate/internal/workspace"
)

const syncUsage = `Usage: goupdate sync [flags]

Converge GOWORK=off go mod tidy and go work sync to a fixed point inside an
isolated shadow workspace, then apply changes atomically (or verify with -check
without modifying any files).

Flags:
`

func runSync(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	injectedRunner toolchain.Runner,
	injectedEnv []string,
) (retErr error) {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	var cf commonFlags
	var (
		check     bool
		formatStr string
		maxRounds int
	)
	cf.register(fs)
	fs.BoolVar(&check, "check", false, "Verify convergence without modifying files (exits 1 if out of sync)")
	fs.StringVar(&formatStr, "format", string(ui.FormatText), "Output format (text, json)")
	fs.IntVar(&maxRounds, "max-rounds", 0, "Maximum tidy <-> work sync rounds (default 8)")
	fs.Usage = func() {
		_, _ = io.WriteString(fs.Output(), syncUsage)
		fs.PrintDefaults()
	}

	helped, err := parseFlags(fs, args, stdout, stderr)
	if helped || err != nil {
		return err
	}
	if fs.NArg() > 0 {
		return ExitError{Code: ExitUsage, Err: &UnexpectedArgsError{Command: "sync", Args: slices.Clone(fs.Args())}}
	}
	if maxRounds < 0 {
		return ExitError{
			Code: ExitUsage,
			Err: &InvalidFlagError{
				Flag:   "-max-rounds",
				Value:  strconv.Itoa(maxRounds),
				Reason: "must be non-negative",
			},
		}
	}

	format, err := ui.ParseFormat(formatStr, ui.FormatText, ui.FormatJSON)
	if err != nil {
		return ExitError{Code: ExitUsage, Err: err}
	}

	ws, runner, colorMode, env, err := loadEnv(&cf, injectedRunner, injectedEnv)
	if err != nil {
		return err
	}

	realSnap, err := workspace.TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
	if err != nil {
		return err
	}

	shadow, err := workspace.NewShadow(ws)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := shadow.Close(); cerr != nil && retErr == nil {
			retErr = cerr
		}
	}()

	res, err := syncer.Converge(ctx, shadow.Workspace, runner, syncer.Options{
		MaxRounds: maxRounds,
		Progress:  progressLogger(cf.verbose, stderr),
	})
	if err != nil {
		return handlePlannerError(err, colorMode, env, stderr)
	}

	finalSnap, err := shadow.FinalSnapshot()
	if err != nil {
		return err
	}
	changes := workspace.DiffFiles(realSnap, finalSnap)
	filePaths := make([]string, len(changes))
	for i, ch := range changes {
		filePaths[i] = ch.RelPath
	}

	if !check && len(changes) > 0 {
		if err := workspace.Apply(ws.Root, changes); err != nil {
			return err
		}
	}

	rep := &ui.SyncReport{
		Workspace:     ws.Info,
		Check:         check,
		Clean:         len(changes) == 0,
		Rounds:        res.Rounds,
		TidiedModules: res.TidiedModules,
		Files:         filePaths,
	}
	if err := ui.New(stdout, colorMode, env).RenderSync(rep, format); err != nil {
		return err
	}
	if check && len(changes) > 0 {
		return ExitError{Code: ExitFailed}
	}
	return nil
}
