package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"go.pact.im/x/goupdate/internal/planner"
	"go.pact.im/x/goupdate/internal/testrun"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/ui"
)

const runUsage = `Usage: goupdate run [flags] [module-globs...]

Compute a verified upgrade plan in an isolated shadow workspace, atomically
apply planned go.mod/go.sum changes, optionally run tests, and emit a report.
Optional positional arguments restrict upgrades to matching module path globs
(equivalent to repeatable -include).

Flags:
`

func runUpdate(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	injectedRunner toolchain.Runner,
	injectedEnv []string,
) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	var cf commonFlags
	var uf upgradeFlags
	var (
		testModeStr string
		testShort   bool
		testRace    bool
		failOnTest  bool
	)
	cf.register(fs)
	uf.register(fs, true)
	fs.StringVar(&testModeStr, "test", "", "Run tests after applying updates (none, work, all)")
	fs.BoolVar(&testShort, "test-short", false, "Pass -short to go test (implies -test=work when -test is unset)")
	fs.BoolVar(&testRace, "test-race", false, "Pass -race to go test (implies -test=work when -test is unset)")
	fs.BoolVar(&failOnTest, "fail-on-test", false, "Exit non-zero if tests fail (still writes report)")
	fs.Usage = func() {
		_, _ = io.WriteString(fs.Output(), runUsage)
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
	if testModeStr == "" && (testShort || testRace) {
		testModeStr = string(testrun.ModeWork)
	}
	testMode, err := testrun.ParseMode(testModeStr)
	if err != nil {
		return ExitError{Code: ExitUsage, Err: err}
	}

	ws, runner, colorMode, env, err := loadEnv(&cf, injectedRunner, injectedEnv)
	if err != nil {
		return err
	}

	log := progressLogger(cf.verbose, stderr)
	plan, err := planner.Build(ctx, ws, runner, planner.Options{
		All:        uf.all,
		GoVersion:  uf.goVersion,
		Policy:     pol,
		RunAPIDiff: uf.apidiff,
		Env:        env,
		Progress:   log,
	})
	if berr, ok := errors.AsType[*planner.BreakingError](err); ok {
		rep := &ui.Report{Command: ui.CommandRun, Applied: false, Plan: berr.Plan}
		if werr := writeReportOutput(rep, format, uf.outPath, cf.dir, colorMode, env, stdout); werr != nil {
			return fmt.Errorf("render report: %w", werr)
		}
		return ExitError{Code: ExitFailed, Err: berr}
	}
	if err != nil {
		return handlePlannerError(err, colorMode, env, stderr)
	}

	if plan.HasChanges() {
		if log != nil {
			log(fmt.Sprintf("applying %d file change(s)", len(plan.Files)))
		}
		if err := plan.Apply(); err != nil {
			return err
		}
	}

	var testRep *testrun.Report
	if testMode != testrun.ModeNone {
		if log != nil {
			log("running tests (" + string(testMode) + ")")
		}
		testRep, err = testrun.Run(ctx, ws, runner, testMode, testShort, testRace)
		if err != nil {
			return err
		}
	}

	rep := &ui.Report{
		Command: ui.CommandRun,
		Applied: plan.HasChanges(),
		Plan:    plan,
		Tests:   testRep,
	}
	if err := writeReportOutput(rep, format, uf.outPath, cf.dir, colorMode, env, stdout); err != nil {
		return err
	}
	if testRep != nil && testRep.Failed && failOnTest {
		return ExitError{Code: ExitFailed, Err: errTestsFailed}
	}
	return nil
}
