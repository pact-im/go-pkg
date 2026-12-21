package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/syncer"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/ui"
	"go.pact.im/x/goupdate/internal/workspace"
)

const rootUsage = `goupdate — workspace-aware Go dependency updater

Usage:
  goupdate <command> [flags] [args...]

Commands:
  plan   Preview dependency upgrades in a shadow workspace without modifying disk
  run    Apply upgrades atomically, run optional tests, and generate a report
  sync   Converge GOWORK=off go mod tidy and go work sync to a fixed point
  help   Show help for goupdate or a specific subcommand

Run "goupdate <command> -h" for command-specific flags.
`

// ExitError wraps an optional error with a specific process exit code.
type ExitError struct {
	Code int
	Err  error
}

// Error implements the error interface.
func (e ExitError) Error() string {
	if e.Err == nil {
		return ""
	}
	return e.Err.Error()
}

// Unwrap returns the underlying error, if any.
func (e ExitError) Unwrap() error { return e.Err }

// Run dispatches goupdate CLI arguments and writes output to stdout and stderr.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	return runWith(ctx, args, stdout, stderr, nil, nil)
}

// runWith allows tests to inject a custom toolchain.Runner and environment.
func runWith(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	runner toolchain.Runner,
	env []string,
) error {
	if len(args) == 0 {
		_, _ = io.WriteString(stderr, rootUsage)
		return ExitError{Code: 2}
	}

	sub := args[0]
	rest := args[1:]

	switch sub {
	case "-h", "-help", "--help", "help":
		if len(rest) == 0 {
			_, _ = io.WriteString(stdout, rootUsage)
			return nil
		}
		switch rest[0] {
		case "-h", "-help", "--help", "help":
			_, _ = io.WriteString(stdout, rootUsage)
			return nil
		}
		return runWith(ctx, []string{rest[0], "-h"}, stdout, stderr, runner, env)
	case "plan":
		return runPlan(ctx, rest, stdout, stderr, runner, env)
	case "run":
		return runUpdate(ctx, rest, stdout, stderr, runner, env)
	case "sync":
		return runSync(ctx, rest, stdout, stderr, runner, env)
	default:
		_, _ = fmt.Fprintf(stderr, "unknown command %q\n\n%s", sub, rootUsage)
		return ExitError{Code: 2}
	}
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }

func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

type commonFlags struct {
	dir       string
	workspace string
	color     string
	verbose   bool
}

func (c *commonFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.dir, "C", "", "Working directory (default: current directory)")
	fs.StringVar(&c.workspace, "workspace", "", "Workspace source (auto, work[:file], walk, modules:dir,...)")
	fs.StringVar(&c.color, "color", string(ui.ColorAuto), "Color output mode (auto, always, never)")
	fs.BoolVar(&c.verbose, "v", false, "Print progress logs to stderr")
}

type upgradeFlags struct {
	all            bool
	goVersion      string
	include        stringListFlag
	exclude        stringListFlag
	bump           string
	cooldown       time.Duration
	allowGoUpgrade bool
	breaking       string
	breakOn        string
	apidiff        bool
	outPath        string
	format         string
}

func (u *upgradeFlags) register(fs *flag.FlagSet, defaultAPIDiff bool) {
	fs.BoolVar(&u.all, "all", false, "Upgrade entire go list -m all graph instead of only go.mod requires")
	fs.StringVar(&u.goVersion, "go", "", "Update go directive in all workspace go.mod files")
	fs.Var(&u.include, "include", "Include dependency glob pattern (repeatable)")
	fs.Var(&u.exclude, "exclude", "Exclude dependency glob pattern (repeatable)")
	fs.StringVar(&u.bump, "bump", string(policy.BumpAll), "Maximum semver bump (all, minor, patch)")
	fs.DurationVar(&u.cooldown, "cooldown", 0, "Minimum release age before upgrading (e.g. 72h)")
	fs.BoolVar(&u.allowGoUpgrade, "allow-go-upgrade", false, "Allow upgrades requiring a Go version newer than workspace go directive")
	fs.StringVar(&u.breaking, "breaking", string(policy.BreakingAllow), "Breaking upgrade policy (allow, skip, fail)")
	fs.StringVar(&u.breakOn, "break-on", string(policy.BreakCompile), "Breaking criterion for skip/fail (compile, apidiff)")
	fs.BoolVar(&u.apidiff, "apidiff", defaultAPIDiff, "Compute targeted exported API diffs for updated modules")
	fs.StringVar(&u.outPath, "o", "", "Write report to file atomically (defaults -format to html)")
	fs.StringVar(&u.format, "format", "", "Output format (text, json, html)")
}

func (u *upgradeFlags) toPolicy(posArgs []string) (policy.Config, error) {
	bump, err := policy.ParseBumpLevel(u.bump)
	if err != nil {
		return policy.Config{}, err
	}
	breaking, err := policy.ParseBreakingAction(u.breaking)
	if err != nil {
		return policy.Config{}, err
	}
	breakOn, err := policy.ParseBreakCriterion(u.breakOn)
	if err != nil {
		return policy.Config{}, err
	}
	if u.cooldown < 0 {
		return policy.Config{}, fmt.Errorf("invalid cooldown %s (must be non-negative)", u.cooldown)
	}
	include := make([]string, 0, len(u.include)+len(posArgs))
	include = append(include, u.include...)
	include = append(include, posArgs...)

	return policy.Config{
		Include:        include,
		Exclude:        []string(u.exclude),
		Bump:           bump,
		Cooldown:       u.cooldown,
		AllowGoUpgrade: u.allowGoUpgrade,
		Breaking:       breaking,
		BreakOn:        breakOn,
	}, nil
}

func resolveFormat(rawFormat, outPath string, allowed ...ui.Format) (ui.Format, error) {
	if rawFormat == "" && outPath != "" {
		return ui.FormatHTML, nil
	}
	return ui.ParseFormat(rawFormat, allowed...)
}

func loadEnv(cf *commonFlags, injectedRunner toolchain.Runner, injectedEnv []string) (*workspace.Workspace, toolchain.Runner, ui.ColorMode, []string, error) {
	env := injectedEnv
	if env == nil {
		env = os.Environ()
	}
	colorMode, err := ui.ParseColorMode(cf.color)
	if err != nil {
		return nil, nil, "", nil, err
	}
	spec, err := workspace.ParseSpec(cf.workspace)
	if err != nil {
		return nil, nil, "", nil, err
	}
	dir := cmp.Or(cf.dir, ".")
	ws, err := workspace.Load(dir, spec, env)
	if err != nil {
		return nil, nil, "", nil, err
	}
	r := injectedRunner
	if r == nil {
		goRunner := toolchain.NewGoRunner()
		goRunner.Env = env
		r = goRunner
	}
	return ws, r, colorMode, env, nil
}

func progressLogger(verbose bool, stderr io.Writer) func(string) {
	if !verbose {
		return nil
	}
	return func(msg string) {
		_, _ = fmt.Fprintf(stderr, "goupdate: %s\n", msg)
	}
}

func writeReportOutput(
	rep *ui.Report,
	format ui.Format,
	outPath string,
	dir string,
	colorMode ui.ColorMode,
	env []string,
	stdout io.Writer,
) error {
	if outPath == "" {
		return ui.New(stdout, colorMode, env).RenderReport(rep, format)
	}
	target := outPath
	if dir != "" && !filepath.IsAbs(target) {
		target = filepath.Join(dir, target)
	}
	var buf bytes.Buffer
	if err := ui.New(&buf, ui.ColorNever, env).RenderReport(rep, format); err != nil {
		return err
	}
	return workspace.WriteFileAtomic(target, bytes.TrimSpace(buf.Bytes()), 0o644)
}

func handlePlannerError(err error, colorMode ui.ColorMode, env []string, stderr io.Writer) error {
	if osc, ok := errors.AsType[*syncer.OscillationError](err); ok {
		_ = ui.New(stderr, colorMode, env).RenderOscillation(osc)
		return ExitError{Code: 1}
	}
	return err
}

func parseFlags(fs *flag.FlagSet, args []string, stdout, stderr io.Writer) (helped bool, err error) {
	var buf bytes.Buffer
	fs.SetOutput(&buf)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			_, _ = io.Copy(stdout, &buf)
			return true, nil
		}
		_, _ = io.Copy(stderr, &buf)
		return false, ExitError{Code: 2}
	}
	return false, nil
}
