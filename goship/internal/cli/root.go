package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.pact.im/x/goship/internal/config"
	"go.pact.im/x/goship/internal/release"
	"go.pact.im/x/goship/internal/ui"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/fossilvcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/hgvcs"
	"go.pact.im/x/goship/internal/vcs/jjvcs"
	"go.pact.im/x/goship/internal/workspace"
)

const rootUsage = `goship — layered Go module release tool

Usage:
  goship <command> [flags] [args...]

Commands:
  plan   Preview layers, operations, commits, and tags without mutating repos
  run    Execute a layered release locally (use -push to publish to remotes)
  diff   Show exported Go API changes since each module's latest tag
  list   List loaded modules, latest tags, and change status
  graph  Render the layered module dependency graph (text, json, dot, mermaid)
  help   Show help for goship or a specific subcommand

Run "goship <command> -h" for command-specific flags.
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

// Run dispatches goship CLI arguments and writes output to stdout and stderr.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) error {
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
		return Run(ctx, []string{rest[0], "-h"}, stdout, stderr)
	case "diff":
		return runDiff(ctx, rest, stdout, stderr)
	case "list":
		return runList(ctx, rest, stdout, stderr)
	case "graph":
		return runGraph(ctx, rest, stdout, stderr)
	case "plan":
		return runPlan(ctx, rest, stdout, stderr)
	case "run":
		return runExecute(ctx, rest, stdout, stderr)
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
	dirs            stringListFlag
	configPath      string
	vcsName         string
	workspace       string
	revs            stringListFlag
	include         stringListFlag
	exclude         stringListFlag
	excludeVersions stringListFlag
	format          string
	color           string
}

func (c *commonFlags) register(fs *flag.FlagSet) {
	fs.Var(&c.dirs, "dir", "Repository directory (repeatable for multi-repo; default: .)")
	fs.StringVar(&c.configPath, "config", "", "JSON config file (default: goship.json)")
	fs.StringVar(&c.vcsName, "vcs", "", "VCS backend (auto, git, hg, fossil, jj)")
	fs.StringVar(&c.workspace, "workspace", "", "Workspace source (auto, walk, work[:file], modules:dir,...)")
	fs.Var(&c.revs, "rev", "Target VCS revision (rev or repo=rev, repeatable)")
	fs.Var(&c.include, "include", "Include glob pattern for module path or dir")
	fs.Var(&c.exclude, "exclude", "Exclude glob pattern for module path or dir")
	fs.Var(&c.excludeVersions, "exclude-version", "Skip modules requiring this version")
	fs.StringVar(&c.format, "format", string(ui.FormatText), "Output format")
	fs.StringVar(&c.color, "color", string(ui.ColorAuto), "Color mode (auto, always, never)")
}

type runtimeEnv struct {
	cfg      config.Config
	repos    []release.Repo
	renderer *ui.Renderer
	setFlags map[string]bool
}

func registryFor(vcsCfg config.VCSConfig) *vcs.Registry {
	// Jujutsu precedes Git so colocated jj+git repos auto-detect as jj.
	return vcs.NewRegistry(
		jjvcs.Opener(vcsCfg.JJ),
		gitvcs.Opener(vcsCfg.Git),
		hgvcs.Opener(vcsCfg.Hg),
		fossilvcs.Opener(vcsCfg.Fossil),
	)
}

func loadRuntime(ctx context.Context, fs *flag.FlagSet, cf *commonFlags, stdout io.Writer) (*runtimeEnv, error) {
	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})

	dirs := []string(cf.dirs)
	if len(dirs) == 0 {
		dirs = []string{"."}
	}

	revOverrides := parseKeyValFlags(cf.revs)

	var cfg config.Config
	var workFile config.WorkFile
	var workDir string

	if cf.configPath != "" {
		absCfg, err := filepath.Abs(cf.configPath)
		if err != nil {
			return nil, err
		}
		if isWorkConfigPath(absCfg) {
			workFile, err = readWorkConfigFile(absCfg)
			if err != nil {
				return nil, err
			}
			workDir = filepath.Dir(absCfg)
			cfg.Check = workFile.Check
			cfg.CommitTemplate = workFile.CommitTemplate
			cfg.TagTemplate = workFile.TagTemplate
		} else {
			cfg, err = readConfigFile(absCfg)
			if err != nil {
				return nil, err
			}
		}
	} else if len(dirs) == 1 {
		absDir, err := filepath.Abs(dirs[0])
		if err != nil {
			return nil, fmt.Errorf("resolve directory %q: %w", dirs[0], err)
		}
		workPath := filepath.Join(absDir, config.DefaultWorkFileName)
		if info, err := os.Stat(workPath); err == nil && !info.IsDir() {
			workFile, err = readWorkConfigFile(workPath)
			if err != nil {
				return nil, err
			}
			workDir = absDir
			cfg.Check = workFile.Check
			cfg.CommitTemplate = workFile.CommitTemplate
			cfg.TagTemplate = workFile.TagTemplate
		} else if p, ok := findConfigFile(absDir, config.DefaultFileName); ok {
			cfg, err = readConfigFile(p)
			if err != nil {
				return nil, err
			}
		}
	}

	var repos []release.Repo
	switch {
	case len(dirs) > 1:
		// Ad-hoc multi-repo mode via repeatable -dir flags.
		seenNames := make(map[string]bool, len(dirs))
		for _, d := range dirs {
			absDir, err := filepath.Abs(d)
			if err != nil {
				return nil, fmt.Errorf("resolve directory %q: %w", d, err)
			}
			name := filepath.Base(absDir)
			if seenNames[name] {
				return nil, fmt.Errorf(
					"duplicate repository basename %q from -dir flags (use %s with distinct names)",
					name, config.DefaultWorkFileName,
				)
			}
			seenNames[name] = true

			var repoCfg config.Config
			if p, ok := findConfigFile(absDir, config.DefaultFileName); ok {
				repoCfg, err = readConfigFile(p)
				if err != nil {
					return nil, err
				}
			}
			r, err := openRepo(ctx, name, absDir, repoCfg, cf, setFlags, revOverrides)
			if err != nil {
				return nil, err
			}
			repos = append(repos, r)
		}

	case len(workFile.Use) > 0:
		// Multi-repo mode via goship.work.json (flat, non-recursive).
		for _, name := range slices.Sorted(maps.Keys(workFile.Use)) {
			repoDir := workFile.Use[name]
			if !filepath.IsAbs(repoDir) {
				repoDir = filepath.Join(workDir, filepath.FromSlash(repoDir))
			}
			absDir, err := filepath.Abs(repoDir)
			if err != nil {
				return nil, fmt.Errorf("resolve directory for repo %q: %w", name, err)
			}
			var repoCfg config.Config
			if p, ok := findConfigFile(absDir, config.DefaultFileName); ok {
				repoCfg, err = readConfigFile(p)
				if err != nil {
					return nil, err
				}
			}
			r, err := openRepo(ctx, name, absDir, repoCfg, cf, setFlags, revOverrides)
			if err != nil {
				return nil, err
			}
			repos = append(repos, r)
		}

	default:
		// Standard single-repo mode (N = 1).
		absDir, err := filepath.Abs(dirs[0])
		if err != nil {
			return nil, fmt.Errorf("resolve directory %q: %w", dirs[0], err)
		}
		r, err := openRepo(ctx, "", absDir, cfg, cf, setFlags, revOverrides)
		if err != nil {
			return nil, err
		}
		repos = []release.Repo{r}
	}

	colorMode, err := ui.ParseColorMode(cf.color)
	if err != nil {
		return nil, err
	}

	return &runtimeEnv{
		cfg:      cfg,
		repos:    repos,
		renderer: ui.New(stdout, colorMode, os.Environ()),
		setFlags: setFlags,
	}, nil
}

func openRepo(
	ctx context.Context,
	name string,
	absDir string,
	rc config.Config,
	cf *commonFlags,
	setFlags map[string]bool,
	revOverrides map[string]string,
) (release.Repo, error) {
	vcsName := rc.VCS.Name()
	if setFlags["vcs"] {
		vcsName = cf.vcsName
	}
	v, err := registryFor(rc.VCS).Open(ctx, vcsName, absDir)
	if err != nil {
		return release.Repo{}, err
	}

	var ws workspace.Loader
	if setFlags["workspace"] {
		ws, err = workspace.Parse(cf.workspace)
	} else {
		ws, err = rc.Workspace.Loader()
	}
	if err != nil {
		return release.Repo{}, err
	}

	include := slices.Clone(rc.Include)
	exclude := slices.Clone(rc.Exclude)
	excludeVersions := slices.Clone(rc.ExcludeVersions)
	if setFlags["include"] {
		include = append(include, cf.include...)
	}
	if setFlags["exclude"] {
		exclude = append(exclude, cf.exclude...)
	}
	if setFlags["exclude-version"] {
		excludeVersions = append(excludeVersions, cf.excludeVersions...)
	}

	rev := revOverrides[""]
	if r, ok := revOverrides[name]; ok && name != "" {
		rev = r
	}

	return release.Repo{
		Name:      name,
		VCS:       v,
		Workspace: ws,
		Rev:       rev,
		Remote:    rc.Remote,
		Policy: release.RepoPolicy{
			Tag:             rc.ShouldTag(),
			Include:         include,
			Exclude:         exclude,
			ExcludeVersions: excludeVersions,
		},
	}, nil
}

// parseKeyValFlags parses repeatable flags that accept either a global value
// ("main") or a per-repo override ("repo=main").
func parseKeyValFlags(vals []string) map[string]string {
	out := make(map[string]string, len(vals))
	for _, v := range vals {
		if k, val, ok := strings.Cut(v, "="); ok {
			out[strings.TrimSpace(k)] = strings.TrimSpace(val)
		} else {
			out[""] = strings.TrimSpace(v)
		}
	}
	return out
}

func isWorkConfigPath(p string) bool {
	base := filepath.Base(p)
	return base == config.DefaultWorkFileName || strings.HasSuffix(base, ".work.json")
}

func readWorkConfigFile(path string) (config.WorkFile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config.WorkFile{}, fmt.Errorf("read work config %q: %w", path, err)
	}
	wf, err := config.ParseWorkFile(data)
	if err != nil {
		return config.WorkFile{}, fmt.Errorf("work config %q: %w", path, err)
	}
	return wf, nil
}

func readConfigFile(path string) (config.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return config.Config{}, fmt.Errorf("read config %q: %w", path, err)
	}
	cfg, err := config.Parse(data)
	if err != nil {
		return config.Config{}, fmt.Errorf("config %q: %w", path, err)
	}
	return cfg, nil
}

func findConfigFile(startDir, name string) (string, bool) {
	dir := filepath.Clean(startDir)
	for {
		candidate := filepath.Join(dir, name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate, true
		}
		if hasVCSMarker(dir) {
			return "", false
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func hasVCSMarker(dir string) bool {
	for _, marker := range []string{".git", ".hg", ".jj", ".fslckout", "_FOSSIL_"} {
		if _, err := os.Stat(filepath.Join(dir, marker)); err == nil {
			return true
		}
	}
	return false
}
