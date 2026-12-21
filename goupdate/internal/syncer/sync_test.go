package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

type fakeRunner struct {
	mu       sync.Mutex
	onTidy   func(moduleDir string) error
	onSync   func(dir, workFile string) error
	tidyLog  []string
	syncRuns int
}

func (f *fakeRunner) QueryUpgrades(context.Context, string, string, []string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (f *fakeRunner) ListModules(context.Context, string, string) ([]toolchain.ModuleInfo, error) {
	return nil, nil
}

func (f *fakeRunner) ListReachablePackages(context.Context, string, string, []string) ([]toolchain.PackageRef, error) {
	return nil, nil
}

func (f *fakeRunner) ModTidy(_ context.Context, moduleDir string) error {
	f.mu.Lock()
	f.tidyLog = append(f.tidyLog, filepath.Clean(moduleDir))
	fn := f.onTidy
	f.mu.Unlock()
	if fn != nil {
		return fn(moduleDir)
	}
	return nil
}

func (f *fakeRunner) WorkSync(_ context.Context, dir, workFile string) error {
	f.mu.Lock()
	f.syncRuns++
	fn := f.onSync
	f.mu.Unlock()
	if fn != nil {
		return fn(dir, workFile)
	}
	return nil
}

func (f *fakeRunner) RunTests(context.Context, string, string, toolchain.TestOptions) (*toolchain.TestOutput, error) {
	return nil, nil
}

func setupSyncWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.work"), "go 1.27.0\n\nuse (\n\t./a\n\t./a/sub\n\t./b\n)\n")
	writeFile(t, filepath.Join(root, "a", "go.mod"), "module example.com/a\n\ngo 1.27.0\n")
	writeFile(t, filepath.Join(root, "a", "sub", "go.mod"), "module example.com/a/sub\n\ngo 1.27.0\n\nrequire example.com/a v0.0.0\n\nreplace example.com/a => ../\n")
	writeFile(t, filepath.Join(root, "b", "go.mod"), "module example.com/b\n\ngo 1.27.0\n")

	ws, err := workspace.Load(root, workspace.Spec{Mode: workspace.ModeWork}, nil)
	if err != nil {
		t.Fatalf("workspace.Load: %v", err)
	}
	return ws
}

func TestConvergeIncrementalAndLayered(t *testing.T) {
	ws := setupSyncWorkspace(t)
	aDir := ws.ByRelDir["a"].AbsDir
	subDir := ws.ByRelDir["a/sub"].AbsDir
	bDir := ws.ByRelDir["b"].AbsDir

	syncCount := 0
	runner := &fakeRunner{
		onSync: func(_, _ string) error {
			syncCount++
			if syncCount == 1 {
				// Simulate go work sync modifying only module "a".
				return os.WriteFile(filepath.Join(aDir, "go.mod"), []byte("module example.com/a\n\ngo 1.27.0\n\nrequire example.com/x v1.1.0\n"), 0o644)
			}
			return nil
		},
		onTidy: func(moduleDir string) error {
			if filepath.Clean(moduleDir) == aDir && syncCount == 1 {
				return os.WriteFile(filepath.Join(aDir, "go.sum"), []byte("example.com/x v1.1.0 h1:abc=\n"), 0o644)
			}
			return nil
		},
	}

	// Concurrency=1 guarantees deterministic tidy execution order for exact layer checks.
	res, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
	if err != nil {
		t.Fatalf("Converge error = %v", err)
	}
	if res.Rounds != 2 {
		t.Fatalf("Rounds = %d, want 2", res.Rounds)
	}
	if !slices.Equal(res.ChangedModules, []string{"a"}) {
		t.Fatalf("ChangedModules = %v, want [a]", res.ChangedModules)
	}

	// Initial tidy runs a, b (layer 0), then a/sub (layer 1).
	// Post-sync round 1 must tidy ONLY a and its local-replace dependent a/sub (NOT b!).
	wantTidy := []string{aDir, bDir, subDir, aDir, subDir}
	if !slices.Equal(runner.tidyLog, wantTidy) {
		t.Fatalf("tidyLog = %v, want %v", runner.tidyLog, wantTidy)
	}
}

func TestConvergeDetectsDirectOscillation(t *testing.T) {
	ws := setupSyncWorkspace(t)
	subDir := ws.ByRelDir["a/sub"].AbsDir

	tidyContent := "module example.com/a/sub\n\ngo 1.27.0\n\nrequire example.com/a v0.0.0\n\nreplace example.com/a => ../\n"
	syncContent := "module example.com/a/sub\n\ngo 1.27.0\n\nrequire (\n\texample.com/a v0.0.0\n\tgithub.com/stretchr/testify v1.12.1 // indirect\n)\n\nreplace example.com/a => ../\n"

	runner := &fakeRunner{
		onSync: func(_, _ string) error {
			return os.WriteFile(filepath.Join(subDir, "go.mod"), []byte(syncContent), 0o644)
		},
		onTidy: func(moduleDir string) error {
			if filepath.Clean(moduleDir) == subDir {
				return os.WriteFile(filepath.Join(subDir, "go.mod"), []byte(tidyContent), 0o644)
			}
			return nil
		},
	}

	_, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
	osc, ok := errors.AsType[*OscillationError](err)
	if !ok {
		t.Fatalf("expected *OscillationError, got %T: %v", err, err)
	}
	if osc.CycleRounds != 1 || osc.Round != 1 {
		t.Fatalf("unexpected oscillation cycle metadata: %+v", osc)
	}
	if len(osc.Modules) != 1 || osc.Modules[0].RelDir != "a/sub" {
		t.Fatalf("unexpected oscillating modules: %+v", osc.Modules)
	}
	foundTestify := false
	for _, dl := range osc.Modules[0].GoModDiff {
		if dl.Kind == "+" && strings.Contains(dl.Text, "stretchr/testify") {
			foundTestify = true
		}
	}
	if !foundTestify {
		t.Fatalf("oscillation diff missing testify line: %+v", osc.Modules[0].GoModDiff)
	}
}

func TestConvergeSingleModuleSkipsWorkSync(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "go.mod"), "module example.com/solo\n\ngo 1.27.0\n")
	ws, err := workspace.Load(root, workspace.Spec{Mode: workspace.ModeAuto}, []string{"GOWORK=off"})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	runner := &fakeRunner{}
	res, err := Converge(t.Context(), ws, runner, Options{Concurrency: 1})
	if err != nil {
		t.Fatalf("Converge error = %v", err)
	}
	if res.Rounds != 1 || res.TidiedModules != 1 || runner.syncRuns != 0 {
		t.Fatalf("unexpected single-module result: res=%+v syncRuns=%d", res, runner.syncRuns)
	}
}

func TestConvergeNoConvergenceError(t *testing.T) {
	ws := setupSyncWorkspace(t)
	bDir := ws.ByRelDir["b"].AbsDir

	step := 0
	runner := &fakeRunner{
		onSync: func(_, _ string) error {
			step++
			content := "module example.com/b\n\ngo 1.27.0\n// step " + string(rune('0'+step)) + "\n"
			return os.WriteFile(filepath.Join(bDir, "go.mod"), []byte(content), 0o644)
		},
	}

	_, err := Converge(t.Context(), ws, runner, Options{MaxRounds: 2, Concurrency: 1})
	nc, ok := errors.AsType[*NoConvergenceError](err)
	if !ok {
		t.Fatalf("expected *NoConvergenceError, got %T: %v", err, err)
	}
	if nc.MaxRounds != 2 || !slices.Equal(nc.ChangedModules, []string{"b"}) {
		t.Fatalf("unexpected NoConvergenceError: %+v", nc)
	}
}

func TestDiffLines(t *testing.T) {
	before := []byte("line1\nline2\nline3\n")
	after := []byte("line1\nline2b\nline3\nline4\n")
	got := diffLines(before, after)
	want := []DiffLine{
		{Kind: "-", Text: "line2"},
		{Kind: "+", Text: "line2b"},
		{Kind: "+", Text: "line4"},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("diffLines = %+v, want %+v", got, want)
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}
