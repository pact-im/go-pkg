package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"go.pact.im/x/goship/internal/config"
	"go.pact.im/x/goship/internal/ui"
	"go.pact.im/x/goship/internal/vcs"
	"go.pact.im/x/goship/internal/vcs/fossilvcs"
	"go.pact.im/x/goship/internal/vcs/gitvcs"
	"go.pact.im/x/goship/internal/vcs/hgvcs"
	"go.pact.im/x/goship/internal/vcs/jjvcs"
	"go.pact.im/x/goship/internal/workspace"
)

const rootUsage = `goship — layered multi-module Go release tool

Usage:
  goship <command> [flags] [args...]

Commands:
  plan   Preview a layered release plan without mutating the repository
  run    Execute a layered release locally (use -push to publish to remote)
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
	dir             string
	configPath      string
	vcsName         string
	discovery       string
	workFile        string
	rev             string
	include         stringListFlag
	exclude         stringListFlag
	excludeVersions stringListFlag
	format          string
	color           string
}

func (c *commonFlags) register(fs *flag.FlagSet) {
	fs.StringVar(&c.dir, "dir", ".", "Repository directory")
	fs.StringVar(&c.configPath, "config", "", "JSON config file (default: goship.json)")
	fs.StringVar(&c.vcsName, "vcs", "", "VCS backend (auto, git, hg, fossil, jj)")
	fs.StringVar(&c.discovery, "discovery", "", "Workspace mode (auto, work, walk)")
	fs.StringVar(&c.workFile, "work", "", "Repo-relative go.work file (e.g. go.work.example)")
	fs.StringVar(&c.rev, "rev", "", "Target VCS revision (default: current working revision)")
	fs.Var(&c.include, "include", "Include glob pattern for module path or dir")
	fs.Var(&c.exclude, "exclude", "Exclude glob pattern for module path or dir")
	fs.Var(&c.excludeVersions, "exclude-version", "Skip modules requiring this version")
	fs.StringVar(&c.format, "format", string(ui.FormatText), "Output format")
	fs.StringVar(&c.color, "color", string(ui.ColorAuto), "Color mode (auto, always, never)")
}

type runtimeEnv struct {
	cfg       config.Config
	vcs       vcs.VCS
	workspace workspace.Loader
	renderer  *ui.Renderer
	setFlags  map[string]bool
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

	absDir, err := filepath.Abs(cf.dir)
	if err != nil {
		return nil, fmt.Errorf("resolve directory %q: %w", cf.dir, err)
	}

	var cfg config.Config
	if cf.configPath != "" {
		cfg, err = readConfigFile(cf.configPath)
		if err != nil {
			return nil, err
		}
	} else if path, ok := findConfigFile(absDir, config.DefaultFileName); ok {
		cfg, err = readConfigFile(path)
		if err != nil {
			return nil, err
		}
	}

	vcsName := cfg.VCS.Name()
	if setFlags["vcs"] {
		vcsName = cf.vcsName
	}
	v, err := registryFor(cfg.VCS).Open(ctx, vcsName, absDir)
	if err != nil {
		return nil, err
	}

	wsMode := cfg.Workspace.Mode()
	workFile := cfg.Workspace.WorkFile()
	if setFlags["discovery"] {
		wsMode = workspace.Mode(cf.discovery)
	}
	if setFlags["work"] {
		workFile = cf.workFile
	}
	if setFlags["include"] {
		cfg.Include = append(cfg.Include, cf.include...)
	}
	if setFlags["exclude"] {
		cfg.Exclude = append(cfg.Exclude, cf.exclude...)
	}
	if setFlags["exclude-version"] {
		cfg.ExcludeVersions = append(cfg.ExcludeVersions, cf.excludeVersions...)
	}

	ws, err := workspace.New(wsMode, workFile)
	if err != nil {
		return nil, err
	}

	colorMode, err := ui.ParseColorMode(cf.color)
	if err != nil {
		return nil, err
	}

	return &runtimeEnv{
		cfg:       cfg,
		vcs:       v,
		workspace: ws,
		renderer:  ui.New(stdout, colorMode, os.Environ()),
		setFlags:  setFlags,
	}, nil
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
