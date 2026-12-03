package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"go.pact.im/x/goship/internal/config"
	"go.pact.im/x/goship/internal/modgraph"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/ui"
	"go.pact.im/x/goship/internal/version"
)

type releaseFlags struct {
	pre            string
	changed        bool
	withDependents bool
	skipExisting   bool
	check          string
	commitTemplate string
	tagTemplate    string
}

func (r *releaseFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&r.pre, "pre", "", "Prerelease suffix for bumps (e.g. rc.1)")
	fs.BoolVar(&r.changed, "changed", false, "Only release modules changed since latest tag")
	fs.BoolVar(&r.withDependents, "with-dependents", true, "Include dependents for -changed")
	fs.BoolVar(&r.skipExisting, "skip-existing", false, "Skip modules whose tag exists")
	fs.StringVar(&r.check, "check", "", "API compatibility check mode (off, warn, error)")
	fs.StringVar(&r.commitTemplate, "commit-template", "", "Template for layer commit messages")
	fs.StringVar(&r.tagTemplate, "tag-template", "", "Template for tag messages")
}

func runPlan(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var cf commonFlags
	var rf releaseFlags
	cf.register(fs)
	rf.register(fs)
	fs.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "Usage: goship plan [flags] <version|auto|patch|minor|major> [targets|mod=ver...]")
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
	plan, _, err := buildPlan(ctx, env, &cf, &rf, fs.Args())
	if err != nil {
		return err
	}
	return env.renderer.RenderPlan(plan, ui.Format(cf.format))
}

func buildPlan(
	ctx context.Context,
	env *runtimeEnv,
	cf *commonFlags,
	rf *releaseFlags,
	posArgs []string,
) (*release.Plan, release.ExecuteOptions, error) {
	spec, err := version.ParseSpec(posArgs[0], rf.pre)
	if err != nil {
		return nil, release.ExecuteOptions{}, err
	}
	overrides, targets, err := version.ParseOverrides(posArgs[1:])
	if err != nil {
		return nil, release.ExecuteOptions{}, err
	}

	commitTmpl := env.cfg.CommitTemplate
	if env.setFlags["commit-template"] {
		commitTmpl = rf.commitTemplate
	}
	tagTmpl := env.cfg.TagTemplate
	if env.setFlags["tag-template"] {
		tagTmpl = rf.tagTemplate
	}

	checkMode := env.cfg.Check
	if env.setFlags["check"] {
		var err error
		checkMode, err = config.ParseCheckMode(rf.check)
		if err != nil {
			return nil, release.ExecuteOptions{}, err
		}
	}

	plan, err := release.BuildPlan(ctx, release.PlanOptions{
		VCS:       env.vcs,
		Workspace: env.workspace,
		Rev:       cf.rev,
		Spec:      spec,
		Overrides: overrides,
		Filter: modgraph.FilterOptions{
			Include:         env.cfg.Include,
			Exclude:         env.cfg.Exclude,
			ExcludeVersions: env.cfg.ExcludeVersions,
			Targets:         targets,
		},
		ChangedOnly:    rf.changed,
		WithDependents: rf.withDependents,
		SkipExisting:   rf.skipExisting,
		Check:          checkMode,
		CommitTemplate: commitTmpl,
		TagTemplate:    tagTmpl,
	})
	if err != nil {
		return nil, release.ExecuteOptions{}, err
	}

	return plan, release.ExecuteOptions{VCS: env.vcs}, nil
}
