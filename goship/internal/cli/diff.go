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

func runDiff(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	cf.register(fs)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: goship diff [flags] [targets...]")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return ExitError{Code: 2}
	}

	env, err := loadRuntime(ctx, fs, &cf, stdout)
	if err != nil {
		return err
	}
	ins, err := release.Inspect(ctx, release.InspectOptions{
		Repos:   env.repos,
		Targets: fs.Args(),
		APIDiff: true,
	})
	if err != nil {
		return err
	}
	return env.renderer.RenderDiff(ins, ui.Format(cf.format))
}
