package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/ui"
)

const planUsage = `Usage: goupdate plan [flags] [module-globs...]

Preview dependency upgrades in an isolated shadow workspace without modifying
any files in the real workspace. Optional positional arguments restrict upgrades
to matching module path globs (equivalent to repeatable -include).

Flags:
`

func runPlan(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	injectedRunner toolchain.Runner,
	injectedEnv []string,
) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	var cf commonFlags
	var uf upgradeFlags
	cf.register(fs)
	uf.register(fs, false)
	fs.Usage = func() {
		_, _ = io.WriteString(fs.Output(), planUsage)
		fs.PrintDefaults()
	}

	helped, err := parseFlags(fs, args, stdout, stderr)
	if helped || err != nil {
		return err
	}

	format, err := resolveFormat(uf.format, uf.outPath, ui.FormatText, ui.FormatJSON, ui.FormatHTML)
	if err != nil {
		return ExitError{Code: ExitUsage, Err: err}
	}
	pol, err := uf.toPolicy(fs.Args())
	if err != nil {
		return ExitError{Code: ExitUsage, Err: err}
	}

	ws, runner, colorMode, env, err := loadEnv(&cf, injectedRunner, injectedEnv)
	if err != nil {
		return err
	}

	plan, err := planner.Build(ctx, ws, runner, planner.Options{
		All:        uf.all,
		GoVersion:  uf.goVersion,
		Policy:     pol,
		RunAPIDiff: uf.apidiff,
		Env:        env,
		Progress:   progressLogger(cf.verbose, stderr),
	})
	if berr, ok := errors.AsType[*planner.BreakingError](err); ok {
		rep := &ui.Report{Command: ui.CommandPlan, Applied: false, Plan: berr.Plan}
		if werr := writeReportOutput(rep, format, uf.outPath, cf.dir, colorMode, env, stdout); werr != nil {
			return fmt.Errorf("render report: %w", werr)
		}
		return ExitError{Code: ExitFailed, Err: berr}
	}
	if err != nil {
		return handlePlannerError(err, colorMode, env, stderr)
	}

	rep := &ui.Report{Command: ui.CommandPlan, Applied: false, Plan: plan}
	return writeReportOutput(rep, format, uf.outPath, cf.dir, colorMode, env, stdout)
}
