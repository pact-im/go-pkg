package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/ui"
)

func runList(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	cf.register(fs)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: goship list [flags] [targets...]")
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
		VCS:       env.vcs,
		Workspace: env.workspace,
		Rev:       cf.rev,
		Filter: modgraph.FilterOptions{
			Include:         env.cfg.Include,
			Exclude:         env.cfg.Exclude,
			ExcludeVersions: env.cfg.ExcludeVersions,
			Targets:         fs.Args(),
		},
	})
	if err != nil {
		return err
	}
	return env.renderer.RenderList(ins, ui.Format(cf.format))
}
