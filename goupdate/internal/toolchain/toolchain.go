package toolchain

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

const upgradeQueryBatchSize = 64

// ModuleError holds an error reported by go list -m -e -json.
type ModuleError struct {
	Err string `json:"Err"`
}

// ModuleReplace describes a replace directive reported by go list -m -json.
type ModuleReplace struct {
	Path    string `json:"Path"`
	Version string `json:"Version"`
	Dir     string `json:"Dir"`
}

// ModuleInfo holds module metadata returned by go list -m -json.
type ModuleInfo struct {
	Path       string         `json:"Path"`
	Version    string         `json:"Version"`
	Query      string         `json:"Query"`
	Time       *time.Time     `json:"Time"`
	Dir        string         `json:"Dir"`
	GoMod      string         `json:"GoMod"`
	GoVersion  string         `json:"GoVersion"`
	Main       bool           `json:"Main"`
	Indirect   bool           `json:"Indirect"`
	Deprecated string         `json:"Deprecated"`
	Retracted  []string       `json:"Retracted"`
	Replace    *ModuleReplace `json:"Replace"`
	Error      *ModuleError   `json:"Error"`
}

// PackageRef associates an imported package path with its owning module path.
type PackageRef struct {
	ModulePath string
	ImportPath string
}

// TestAction identifies the event kind emitted by go test -json.
type TestAction string

// Standard go test -json event actions.
const (
	TestActionStart     TestAction = "start"
	TestActionRun       TestAction = "run"
	TestActionPause     TestAction = "pause"
	TestActionCont      TestAction = "cont"
	TestActionPass      TestAction = "pass"
	TestActionBench     TestAction = "bench"
	TestActionFail      TestAction = "fail"
	TestActionOutput    TestAction = "output"
	TestActionSkip      TestAction = "skip"
	TestActionBuildOut  TestAction = "build-output"
	TestActionBuildFail TestAction = "build-fail"
)

// TestEvent mirrors one JSON event emitted by go test -json.
type TestEvent struct {
	Time        time.Time  `json:"Time,omitzero"`
	Action      TestAction `json:"Action"`
	Package     string     `json:"Package,omitzero"`
	Test        string     `json:"Test,omitzero"`
	Elapsed     float64    `json:"Elapsed,omitzero"`
	Output      *string    `json:"Output,omitzero"`
	ImportPath  string     `json:"ImportPath,omitzero"`
	FailedBuild string     `json:"FailedBuild,omitzero"`
}

// TestOptions configures a go test -json invocation.
type TestOptions struct {
	Patterns []string
	Short    bool
	Race     bool
}

// TestOutput captures the parsed JSON stream and stderr from go test -json.
type TestOutput struct {
	Events    []TestEvent
	Stderr    []byte
	Failed    bool
	DecodeErr error
	RawTail   []byte
}

// Runner executes Go toolchain operations against a workspace or module.
type Runner interface {
	QueryUpgrades(ctx context.Context, dir, workFile string, modulePaths []string) ([]ModuleInfo, error)
	ListModules(ctx context.Context, dir, workFile string) ([]ModuleInfo, error)
	ListReachablePackages(ctx context.Context, dir, workFile string, patterns []string) ([]PackageRef, error)
	ModTidy(ctx context.Context, moduleDir string) error
	WorkSync(ctx context.Context, dir, workFile string) error
	RunTests(ctx context.Context, dir, workFile string, opts TestOptions) (*TestOutput, error)
}

// GoRunner is the production Runner backed by the local go binary.
type GoRunner struct {
	// GoBin is the path or name of the go executable (defaults to "go").
	GoBin string
	// Env overrides os.Environ() when non-nil.
	Env []string
}

// NewGoRunner returns a GoRunner using the go binary on PATH.
func NewGoRunner() *GoRunner {
	return &GoRunner{GoBin: "go"}
}

func (r *GoRunner) goBin() string {
	return cmp.Or(r.GoBin, "go")
}

func (r *GoRunner) envWithWork(workFile string) []string {
	base := r.Env
	if base == nil {
		base = os.Environ()
	}
	val := cmp.Or(workFile, "off")
	return SetEnv(base, "GOWORK", val)
}

// QueryUpgrades queries @upgrade metadata for modulePaths using go list -m -e -json
// without downloading module zip archives.
func (r *GoRunner) QueryUpgrades(ctx context.Context, dir, workFile string, modulePaths []string) ([]ModuleInfo, error) {
	if len(modulePaths) == 0 {
		return nil, nil
	}

	out := make([]ModuleInfo, 0, len(modulePaths))
	for batch := range slices.Chunk(modulePaths, upgradeQueryBatchSize) {
		args := make([]string, 0, 4+len(batch))
		args = append(args, "list", "-m", "-e", "-json")
		for _, p := range batch {
			args = append(args, p+"@upgrade")
		}

		stdout, err := r.runCapture(ctx, dir, workFile, args...)
		if err != nil {
			return nil, fmt.Errorf("query upgrades: %w", err)
		}
		items, err := decodeStream[ModuleInfo](stdout)
		if err != nil {
			return nil, fmt.Errorf("decode upgrade query: %w", err)
		}
		out = append(out, items...)
	}
	return out, nil
}

// ListModules returns all modules in the active build list via go list -m -json all.
func (r *GoRunner) ListModules(ctx context.Context, dir, workFile string) ([]ModuleInfo, error) {
	stdout, err := r.runCapture(ctx, dir, workFile, "list", "-m", "-json", "all")
	if err != nil {
		return nil, fmt.Errorf("list modules: %w", err)
	}
	items, err := decodeStream[ModuleInfo](stdout)
	if err != nil {
		return nil, fmt.Errorf("decode module list: %w", err)
	}
	return items, nil
}

// ListReachablePackages returns every non-synthetic package (with its module
// path) reachable from patterns, including workspace test dependencies.
func (r *GoRunner) ListReachablePackages(ctx context.Context, dir, workFile string, patterns []string) ([]PackageRef, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	args := make([]string, 0, 5+len(patterns))
	args = append(args,
		"list", "-e", "-deps", "-test",
		"-f", `{{if and .Module (not .ForTest)}}{{.Module.Path}}{{"\t"}}{{.ImportPath}}{{end}}`,
	)
	args = append(args, patterns...)

	stdout, err := r.runCapture(ctx, dir, workFile, args...)
	if err != nil {
		return nil, fmt.Errorf("list reachable packages: %w", err)
	}
	return parseReachablePackages(stdout), nil
}

func parseReachablePackages(stdout []byte) []PackageRef {
	seen := make(map[PackageRef]bool)
	var refs []PackageRef
	for line := range strings.Lines(string(stdout)) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		modPath, impPath, ok := strings.Cut(line, "\t")
		if !ok || modPath == "" || impPath == "" || strings.HasSuffix(impPath, ".test") {
			continue
		}
		ref := PackageRef{ModulePath: modPath, ImportPath: impPath}
		if seen[ref] {
			continue
		}
		seen[ref] = true
		refs = append(refs, ref)
	}
	return refs
}

// ModTidy runs go mod tidy inside moduleDir with GOWORK=off.
func (r *GoRunner) ModTidy(ctx context.Context, moduleDir string) error {
	if _, err := r.runCapture(ctx, moduleDir, "", "mod", "tidy"); err != nil {
		return fmt.Errorf("go mod tidy (%s): %w", moduleDir, err)
	}
	return nil
}

// WorkSync runs go work sync for workFile from dir.
func (r *GoRunner) WorkSync(ctx context.Context, dir, workFile string) error {
	if workFile == "" {
		return nil
	}
	if _, err := r.runCapture(ctx, dir, workFile, "work", "sync"); err != nil {
		return fmt.Errorf("go work sync: %w", err)
	}
	return nil
}

// RunTests executes go test -json for opts.Patterns and captures test events.
// A non-zero test exit sets Failed=true without returning a Go error.
func (r *GoRunner) RunTests(ctx context.Context, dir, workFile string, opts TestOptions) (*TestOutput, error) {
	args := make([]string, 0, 4+len(opts.Patterns))
	args = append(args, "test", "-json")
	if opts.Short {
		args = append(args, "-short")
	}
	if opts.Race {
		args = append(args, "-race")
	}
	args = append(args, opts.Patterns...)

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, r.goBin(), args...)
	cmd.Dir = dir
	cmd.Env = r.envWithWork(workFile)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	var out TestOutput
	if err := cmd.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, &CommandError{
				Dir:    dir,
				Args:   args,
				Stderr: strings.TrimSpace(stderr.String()),
				Err:    ctxErr,
			}
		}
		if _, ok := errors.AsType[*exec.ExitError](err); ok {
			out.Failed = true
		} else {
			return nil, &CommandError{
				Dir:    dir,
				Args:   args,
				Stderr: strings.TrimSpace(stderr.String()),
				Err:    err,
			}
		}
	}
	out.Stderr = stderr.Bytes()
	out.Events, out.RawTail, out.DecodeErr = decodeTestEvents(stdout.Bytes())
	return &out, nil
}

func decodeTestEvents(data []byte) (events []TestEvent, rawTail []byte, decodeErr error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	for {
		var ev TestEvent
		err := json.UnmarshalDecode(dec, &ev)
		if errors.Is(err, io.EOF) {
			return events, nil, nil
		}
		if err != nil {
			offset := int(dec.InputOffset())
			if offset >= 0 && offset < len(data) {
				rawTail = bytes.Clone(data[offset:])
			}
			return events, rawTail, err
		}
		events = append(events, ev)
	}
}

func (r *GoRunner) runCapture(ctx context.Context, dir, workFile string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, r.goBin(), args...)
	cmd.Dir = dir
	cmd.Env = r.envWithWork(workFile)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, &CommandError{
			Dir:    dir,
			Args:   slices.Clone(args),
			Stderr: strings.TrimSpace(stderr.String()),
			Err:    err,
		}
	}
	return stdout.Bytes(), nil
}

func decodeStream[T any](data []byte) ([]T, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data))
	var out []T
	for {
		var item T
		err := json.UnmarshalDecode(dec, &item)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
}

// SetEnv returns a copy of base with key set to val, replacing any existing
// case-insensitive match so variables like GOWORK are never duplicated on Windows.
func SetEnv(base []string, key, val string) []string {
	out := make([]string, 0, len(base)+1)
	replaced := false
	entry := key + "=" + val
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			if !replaced {
				out = append(out, entry)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, entry)
	}
	return out
}
