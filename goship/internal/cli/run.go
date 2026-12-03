package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/ui"
)

func runExecute(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var rf releaseFlags
	var push bool
	var remotes stringListFlag
	cf.register(fs)
	rf.register(fs)
	fs.BoolVar(&push, "push", false, "Push updated ref and tags to remote after release")
	fs.Var(&remotes, "remote", "VCS remote override for -push (remote or repo=remote, repeatable)")
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: goship run [flags] <version|auto|patch|minor|major|pre|release>[-pre] [targets|mod=spec...]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return ExitError{Code: 2}
	}
	if fs.NArg() < 1 {
		fs.Usage()
		return ExitError{Code: 2}
	}

	env, err := loadRuntime(ctx, fs, &cf, stdout)
	if err != nil {
		return err
	}
	plan, execBase, err := buildPlan(ctx, env, &cf, &rf, fs.Args())
	if err != nil {
		return err
	}

	format := ui.Format(cf.format)
	if format != ui.FormatJSON {
		if err := env.renderer.RenderPlan(plan, ui.FormatText); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(stdout)
	}

	execBase.Push = push
	if env.setFlags["remote"] {
		execBase.Remotes = parseKeyValFlags(remotes)
	}
	if format != ui.FormatJSON {
		execBase.OnStep = env.renderer.RenderStep
	}

	res, err := release.Execute(ctx, plan, execBase)
	if err != nil {
		return err
	}
	return env.renderer.RenderResult(plan, res, format)
}
