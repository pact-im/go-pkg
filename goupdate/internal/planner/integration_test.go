package planner

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/module"
	modzip "golang.org/x/mod/zip"

	"go.pact.im/x/goupdate/internal/policy"
	"go.pact.im/x/goupdate/internal/syncer"
	"go.pact.im/x/goupdate/internal/toolchain"
	"go.pact.im/x/goupdate/internal/workspace"
)

type proxyModule struct {
	path    string
	version string
	goMod   string
	files   map[string]string
	time    time.Time
}

func buildLocalProxy(t *testing.T, mods []proxyModule) (proxyURL, modCache string) {
	t.Helper()
	proxyDir := t.TempDir()
	modCache = t.TempDir()
	// Make cached module directories writable before t.TempDir's RemoveAll runs
	// on POSIX (cmd/go extracts module cache dirs read-only by default).
	t.Cleanup(func() {
		_ = filepath.WalkDir(modCache, func(p string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(p, 0o700)
			}
			return nil
		})
	})
	versionsByPath := make(map[string][]string)

	for _, pm := range mods {
		escPath, err := module.EscapePath(pm.path)
		if err != nil {
			t.Fatalf("escape path %s: %v", pm.path, err)
		}
		escVer, err := module.EscapeVersion(pm.version)
		if err != nil {
			t.Fatalf("escape version %s: %v", pm.version, err)
		}

		srcDir := t.TempDir()
		writeTestFile(t, filepath.Join(srcDir, "go.mod"), pm.goMod)
		for rel, body := range pm.files {
			writeTestFile(t, filepath.Join(srcDir, filepath.FromSlash(rel)), body)
		}

		vDir := filepath.Join(proxyDir, filepath.FromSlash(escPath), "@v")
		if err := os.MkdirAll(vDir, 0o755); err != nil {
			t.Fatalf("mkdir proxy dir: %v", err)
		}

		writeTestFile(t, filepath.Join(vDir, escVer+".mod"), pm.goMod)

		ts := pm.time
		if ts.IsZero() {
			ts = time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
		}
		infoJSON := fmt.Sprintf(`{"Version":%q,"Time":%q}`, pm.version, ts.Format(time.RFC3339))
		writeTestFile(t, filepath.Join(vDir, escVer+".info"), infoJSON)

		zipFile, err := os.Create(filepath.Join(vDir, escVer+".zip"))
		if err != nil {
			t.Fatalf("create zip: %v", err)
		}
		err = modzip.CreateFromDir(zipFile, module.Version{Path: pm.path, Version: pm.version}, srcDir)
		closeErr := zipFile.Close()
		if err != nil {
			t.Fatalf("modzip.CreateFromDir(%s@%s): %v", pm.path, pm.version, err)
		}
		if closeErr != nil {
			t.Fatalf("close zip: %v", closeErr)
		}

		versionsByPath[escPath] = append(versionsByPath[escPath], pm.version)
	}

	for escPath, vers := range versionsByPath {
		vDir := filepath.Join(proxyDir, filepath.FromSlash(escPath), "@v")
		writeTestFile(t, filepath.Join(vDir, "list"), strings.Join(vers, "\n")+"\n")
	}

	return fileProxyURL(proxyDir), modCache
}

func offlineEnv(proxyURL, modCache string) []string {
	env := os.Environ()
	env = replaceEnv(env, "GOPROXY", proxyURL)
	env = replaceEnv(env, "GOSUMDB", "off")
	env = replaceEnv(env, "GOMODCACHE", modCache)
	env = replaceEnv(env, "GOFLAGS", "-modcacherw")
	env = replaceEnv(env, "GOTOOLCHAIN", "local")
	return env
}

func TestIntegrationBreakingSkipWithMVSReverseClosure(t *testing.T) {
	proxyURL, modCache := buildLocalProxy(t, []proxyModule{
		// depgood: compatible addition v1.0.0 -> v1.1.0.
		{
			path:    "example.com/depgood",
			version: "v1.0.0",
			goMod:   "module example.com/depgood\n\ngo 1.27.0\n",
			files:   map[string]string{"good.go": "package depgood\n\nfunc Hello() string { return \"hi\" }\n"},
		},
		{
			path:    "example.com/depgood",
			version: "v1.1.0",
			goMod:   "module example.com/depgood\n\ngo 1.27.0\n",
			files:   map[string]string{"good.go": "package depgood\n\nfunc Hello() string { return \"hi\" }\nfunc Extra() int { return 1 }\n"},
		},
		// depbreak: v1.1.0 breaks signature of Run() called by our workspace!
		{
			path:    "example.com/depbreak",
			version: "v1.0.0",
			goMod:   "module example.com/depbreak\n\ngo 1.27.0\n",
			files:   map[string]string{"break.go": "package depbreak\n\nfunc Run() int { return 1 }\n"},
		},
		{
			path:    "example.com/depbreak",
			version: "v1.1.0",
			goMod:   "module example.com/depbreak\n\ngo 1.27.0\n",
			files:   map[string]string{"break.go": "package depbreak\n\nfunc Run(x int) int { return x }\n"},
		},
		// depparent: v1.1.0 requires depbreak v1.1.0 via MVS (must also be held!).
		{
			path:    "example.com/depparent",
			version: "v1.0.0",
			goMod:   "module example.com/depparent\n\ngo 1.27.0\n\nrequire example.com/depbreak v1.0.0\n",
			files:   map[string]string{"parent.go": "package depparent\n\nimport \"example.com/depbreak\"\n\nfunc Wrap() int { return depbreak.Run() }\n"},
		},
		{
			path:    "example.com/depparent",
			version: "v1.1.0",
			goMod:   "module example.com/depparent\n\ngo 1.27.0\n\nrequire example.com/depbreak v1.1.0\n",
			files:   map[string]string{"parent.go": "package depparent\n\nimport \"example.com/depbreak\"\n\nfunc Wrap() int { return depbreak.Run(2) }\n"},
		},
		// depunused: v1.1.0 removes Unused() which our workspace never calls.
		{
			path:    "example.com/depunused",
			version: "v1.0.0",
			goMod:   "module example.com/depunused\n\ngo 1.27.0\n",
			files:   map[string]string{"unused.go": "package depunused\n\nfunc Used() int { return 1 }\nfunc Unused() int { return 2 }\n"},
		},
		{
			path:    "example.com/depunused",
			version: "v1.1.0",
			goMod:   "module example.com/depunused\n\ngo 1.27.0\n",
			files:   map[string]string{"unused.go": "package depunused\n\nfunc Used() int { return 1 }\n"},
		},
		// depfuture: v1.1.0 requires go 1.99.0 (held by GoVersion ceiling!).
		{
			path:    "example.com/depfuture",
			version: "v1.0.0",
			goMod:   "module example.com/depfuture\n\ngo 1.27.0\n",
			files:   map[string]string{"future.go": "package depfuture\n\nfunc Val() int { return 1 }\n"},
		},
		{
			path:    "example.com/depfuture",
			version: "v1.1.0",
			goMod:   "module example.com/depfuture\n\ngo 1.99.0\n",
			files:   map[string]string{"future.go": "package depfuture\n\nfunc Val() int { return 2 }\n"},
		},
	})

	env := offlineEnv(proxyURL, modCache)
	runner := toolchain.NewGoRunner()
	runner.Env = env

	// Build a two-module workspace: ./app (uses all deps) and ./zero (0 deps).
	wsDir := t.TempDir()
	writeTestFile(t, filepath.Join(wsDir, "go.work"), "go 1.27.0\n\nuse (\n\t./app\n\t./zero\n)\n")
	writeTestFile(t, filepath.Join(wsDir, "app", "go.mod"), `module example.com/ws/app

go 1.27.0

require (
	example.com/depbreak v1.0.0
	example.com/depfuture v1.0.0
	example.com/depgood v1.0.0
	example.com/depparent v1.0.0
	example.com/depunused v1.0.0
)
`)
	writeTestFile(t, filepath.Join(wsDir, "app", "app.go"), `package app

import (
	"example.com/depbreak"
	"example.com/depfuture"
	"example.com/depgood"
	"example.com/depparent"
	"example.com/depunused"
)

func Summary() (string, int) {
	return depgood.Hello(), depbreak.Run() + depparent.Wrap() + depunused.Used() + depfuture.Val()
}
`)
	writeTestFile(t, filepath.Join(wsDir, "zero", "go.mod"), "module example.com/ws/zero\n\ngo 1.27.0\n")
	writeTestFile(t, filepath.Join(wsDir, "zero", "zero.go"), "package zero\n\nfunc Nop() {}\n")

	if err := runner.ModTidy(t.Context(), filepath.Join(wsDir, "app")); err != nil {
		t.Fatalf("initial tidy app: %v", err)
	}
	if err := runner.ModTidy(t.Context(), filepath.Join(wsDir, "zero")); err != nil {
		t.Fatalf("initial tidy zero: %v", err)
	}

	ws, err := workspace.Load(wsDir, workspace.Spec{Mode: workspace.ModeWork}, env)
	if err != nil {
		t.Fatalf("workspace.Load: %v", err)
	}

	// 1. Test BreakingFail: must abort with *BreakingError and leave disk untouched.
	origAppMod, err := os.ReadFile(filepath.Join(wsDir, "app", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	failPlan, err := Build(t.Context(), ws, runner, Options{
		Policy: policy.Config{
			Breaking: policy.BreakingFail,
			BreakOn:  policy.BreakCompile,
		},
		RunAPIDiff: true,
		Env:        env,
	})
	berr, ok := errors.AsType[*BreakingError](err)
	if !ok {
		t.Fatalf("BreakingFail expected *BreakingError, got (%+v, %v)", failPlan, err)
	}
	if !slices.Contains(berr.Modules, "example.com/depbreak") {
		t.Fatalf("BreakingError modules = %v, want example.com/depbreak", berr.Modules)
	}
	afterFailMod, _ := os.ReadFile(filepath.Join(wsDir, "app", "go.mod"))
	if !bytes.Equal(afterFailMod, origAppMod) {
		t.Fatal("real go.mod was modified during BreakingFail")
	}

	// 2. Test BreakingSkip + BreakAPIDiff: holds depbreak, depparent (MVS),
	// depunused (incompatible apidiff), and depfuture (GoVersion ceiling).
	// Only depgood survives!
	apiPlan, err := Build(t.Context(), ws, runner, Options{
		Policy: policy.Config{
			Breaking: policy.BreakingSkip,
			BreakOn:  policy.BreakAPIDiff,
		},
		RunAPIDiff: true,
		Env:        env,
	})
	if err != nil {
		t.Fatalf("Build(skip+apidiff) error = %v", err)
	}
	if len(apiPlan.Updated) != 1 || apiPlan.Updated[0].Path != "example.com/depgood" {
		t.Fatalf("skip+apidiff Updated = %+v, want only depgood", apiPlan.Updated)
	}

	// 3. Test BreakingSkip + BreakCompile (exact deps.yml policy!):
	// holds depbreak (compile), depparent (MVS -> depbreak), depfuture (GoVersion);
	// upgrades BOTH depgood and depunused (unused symbol removal didn't break compile!).
	compilePlan, err := Build(t.Context(), ws, runner, Options{
		Policy: policy.Config{
			Breaking: policy.BreakingSkip,
			BreakOn:  policy.BreakCompile,
		},
		RunAPIDiff: true,
		Env:        env,
	})
	if err != nil {
		t.Fatalf("Build(skip+compile) error = %v", err)
	}
	var updatedPaths []string
	for _, u := range compilePlan.Updated {
		updatedPaths = append(updatedPaths, u.Path)
	}
	if !slices.Equal(updatedPaths, []string{"example.com/depgood", "example.com/depunused"}) {
		t.Fatalf("skip+compile Updated = %v, want [example.com/depgood example.com/depunused]", updatedPaths)
	}

	// Verify held reasons include depbreak, depparent (MVS chain), and depfuture (GoVersion).
	heldByPath := make(map[string]policy.HoldRecord, len(compilePlan.Held))
	for _, h := range compilePlan.Held {
		heldByPath[h.Path] = h
	}
	if _, ok := heldByPath["example.com/depbreak"]; !ok {
		t.Fatalf("expected depbreak to be held: %+v", compilePlan.Held)
	}
	if parentHold, ok := heldByPath["example.com/depparent"]; !ok || parentHold.CausedBy != "example.com/depbreak" {
		t.Fatalf("expected depparent to be MVS-held by depbreak, got %+v", parentHold)
	}
	if futureHold, ok := heldByPath["example.com/depfuture"]; !ok || !strings.Contains(futureHold.Reason, "requires go 1.99.0") {
		t.Fatalf("expected depfuture to be held by GoVersion ceiling, got %+v", futureHold)
	}

	// Zero-dependency module ./zero must NOT appear in planned file changes.
	for _, f := range compilePlan.FilePaths {
		if strings.HasPrefix(f, "zero/") {
			t.Fatalf("zero-dependency module was unexpectedly modified: %v", compilePlan.FilePaths)
		}
	}

	// Verify real workspace is still untouched before Apply().
	beforeApplyMod, _ := os.ReadFile(filepath.Join(wsDir, "app", "go.mod"))
	if !bytes.Equal(beforeApplyMod, origAppMod) {
		t.Fatal("real go.mod was modified before Apply()")
	}

	// Apply plan atomically and confirm workspace converges with 0 further diff.
	if err := compilePlan.Apply(); err != nil {
		t.Fatalf("Apply error = %v", err)
	}
	if err := ws.Reload(); err != nil {
		t.Fatalf("ws.Reload: %v", err)
	}
	syncRes, err := syncer.Converge(t.Context(), ws, runner, syncer.Options{Concurrency: 1})
	if err != nil {
		t.Fatalf("post-Apply syncer.Converge error = %v", err)
	}
	if len(syncRes.ChangedModules) != 0 {
		t.Fatalf("post-Apply workspace not at fixed point, changed: %v", syncRes.ChangedModules)
	}
}

func fileProxyURL(dir string) string {
	s := filepath.ToSlash(dir)
	if !strings.HasPrefix(s, "/") {
		s = "/" + s
	}
	return "file://" + s
}

func replaceEnv(env []string, key, val string) []string {
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, key) {
			if !replaced {
				out = append(out, key+"="+val)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, key+"="+val)
	}
	return out
}

func writeTestFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(p), err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}
