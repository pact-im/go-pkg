package workspace

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseSpec(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		want     Spec
		wantCode SpecErrorCode
	}{
		{name: "empty defaults auto", raw: "", want: Spec{Mode: ModeAuto}},
		{name: "explicit auto", raw: "auto", want: Spec{Mode: ModeAuto}},
		{name: "walk", raw: "walk", want: Spec{Mode: ModeWalk}},
		{name: "work default", raw: "work", want: Spec{Mode: ModeWork}},
		{name: "work custom file", raw: "work:go.work.example", want: Spec{Mode: ModeWork, File: "go.work.example"}},
		{name: "modules trimmed", raw: "modules:a, b", want: Spec{Mode: ModeModules, Dirs: []string{"a", "b"}}},
		{name: "auto rejects arg", raw: "auto:foo", wantCode: SpecUnexpectedArg},
		{name: "walk rejects arg", raw: "walk:foo", wantCode: SpecUnexpectedArg},
		{name: "work empty file", raw: "work:", wantCode: SpecEmptyWorkFile},
		{name: "modules empty", raw: "modules:", wantCode: SpecMissingModules},
		{name: "modules empty element", raw: "modules:a,,b", wantCode: SpecEmptyModuleDir},
		{name: "unknown mode", raw: "bogus", wantCode: SpecInvalidMode},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSpec(tc.raw)
			if tc.wantCode != "" {
				se, ok := errors.AsType[*SpecError](err)
				if !ok || se.Code != tc.wantCode || se.Raw != tc.raw {
					t.Fatalf("ParseSpec(%q) err = %v, want *SpecError{Code:%q}", tc.raw, err, tc.wantCode)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseSpec(%q) error = %v", tc.raw, err)
			}
			if got.Mode != tc.want.Mode || got.File != tc.want.File || !slices.Equal(got.Dirs, tc.want.Dirs) {
				t.Fatalf("ParseSpec(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}

func TestParseModuleAndWorkBytes(t *testing.T) {
	modData, err := os.ReadFile(filepath.Join("testdata", "sample.mod"))
	if err != nil {
		t.Fatal(err)
	}
	absDir := filepath.Join(string(filepath.Separator), "repo", "app")
	mod, err := parseModuleBytes(absDir, "app", "sample.mod", modData)
	if err != nil {
		t.Fatalf("parseModuleBytes error = %v", err)
	}
	if mod.Path != "example.com/app" || mod.GoVersion != "1.27.0" {
		t.Fatalf("unexpected module header: %+v", mod)
	}
	if len(mod.LocalReplaces) != 1 || mod.LocalReplaces[0].OldPath != "example.com/local" {
		t.Fatalf("LocalReplaces = %+v", mod.LocalReplaces)
	}

	byPath := make(map[string]Require, len(mod.Requires))
	for _, r := range mod.Requires {
		byPath[r.Path] = r
	}
	if byPath["example.com/dep"].Replaced || byPath["example.com/dep"].LocalReplaced {
		t.Fatalf("example.com/dep unexpectedly marked replaced: %+v", byPath["example.com/dep"])
	}
	if !byPath["example.com/local"].Replaced || !byPath["example.com/local"].LocalReplaced {
		t.Fatalf("example.com/local missing replace flags: %+v", byPath["example.com/local"])
	}
	if !byPath["example.com/remote"].Replaced || byPath["example.com/remote"].LocalReplaced {
		t.Fatalf("example.com/remote replace flags = %+v, want Replaced=true LocalReplaced=false", byPath["example.com/remote"])
	}
	if !byPath["example.com/indirect"].Indirect {
		t.Fatalf("example.com/indirect missing Indirect=true")
	}

	workData, err := os.ReadFile(filepath.Join("testdata", "sample.work"))
	if err != nil {
		t.Fatal(err)
	}
	localReps, rules, err := parseWorkReplacesBytes(filepath.Join(string(filepath.Separator), "repo", "go.work"), workData)
	if err != nil {
		t.Fatalf("parseWorkReplacesBytes error = %v", err)
	}
	if len(localReps) != 1 || localReps[0].OldPath != "example.com/localwork" {
		t.Fatalf("work LocalReplaces = %+v", localReps)
	}
	ws := &Workspace{workReplaces: rules}
	if !ws.IsWorkReplaced("example.com/localwork", "v0.0.0") ||
		!ws.IsWorkReplaced("example.com/pinned", "v1.0.0") ||
		ws.IsWorkReplaced("example.com/pinned", "v1.1.0") ||
		ws.IsWorkReplaced("example.com/other", "v1.0.0") {
		t.Fatalf("IsWorkReplaced checks failed for rules %+v", rules)
	}

	_, err = parseModuleBytes(absDir, "app", "empty.mod", []byte("go 1.27.0\n"))
	if me, ok := errors.AsType[*MissingModuleDirectiveError](err); !ok || me.Path != "empty.mod" {
		t.Fatalf("parseModuleBytes(missing module) err = %v, want *MissingModuleDirectiveError", err)
	}
	if _, err := Load(t.TempDir(), Spec{Mode: ModeWalk}, nil); func() bool { _, ok := errors.AsType[*NoModulesError](err); return !ok }() {
		t.Fatalf("Load(empty walk) err = %v, want *NoModulesError", err)
	}
}

func TestPureModFileEdits(t *testing.T) {
	modData, err := os.ReadFile(filepath.Join("testdata", "sample.mod"))
	if err != nil {
		t.Fatal(err)
	}
	workData, err := os.ReadFile(filepath.Join("testdata", "sample.work"))
	if err != nil {
		t.Fatal(err)
	}

	t.Run("rewriteRequiresBytes skips local and remote replaces", func(t *testing.T) {
		out, changed, err := rewriteRequiresBytes("sample.mod", modData, map[string]string{
			"example.com/dep":    "v1.2.0",
			"example.com/local":  "v9.9.9",
			"example.com/remote": "v9.9.9",
			"example.com/newdep": "v1.0.0", // not present -> not added
		})
		if err != nil || !changed {
			t.Fatalf("rewriteRequiresBytes = (changed=%v, err=%v)", changed, err)
		}
		got := string(out)
		for _, want := range []string{"example.com/dep v1.2.0", "example.com/local v0.0.0", "example.com/remote v1.0.0"} {
			if !strings.Contains(got, want) {
				t.Errorf("missing %q in:\n%s", want, got)
			}
		}
		if strings.Contains(got, "example.com/newdep") {
			t.Errorf("rewriteRequiresBytes unexpectedly added absent module:\n%s", got)
		}
	})

	t.Run("rewriteRequiresBytes no-op when versions match", func(t *testing.T) {
		_, changed, err := rewriteRequiresBytes("sample.mod", modData, map[string]string{"example.com/dep": "v1.0.0"})
		if err != nil || changed {
			t.Fatalf("rewriteRequiresBytes(no-op) = (changed=%v, err=%v)", changed, err)
		}
	})

	t.Run("addRequiresBytes adds new sorted requires and skips replaces", func(t *testing.T) {
		out, changed, err := addRequiresBytes("sample.mod", modData, map[string]string{
			"example.com/z":      "v1.0.0",
			"example.com/a":      "v1.0.0",
			"example.com/local":  "v9.9.9",
			"example.com/remote": "v9.9.9",
		})
		if err != nil || !changed {
			t.Fatalf("addRequiresBytes = (changed=%v, err=%v)", changed, err)
		}
		got := string(out)
		if !strings.Contains(got, "example.com/a v1.0.0") || !strings.Contains(got, "example.com/z v1.0.0") {
			t.Errorf("missing added requires:\n%s", got)
		}
		if strings.Contains(got, "v9.9.9") {
			t.Errorf("replaced modules must not be rewritten:\n%s", got)
		}
	})

	t.Run("setGoVersionBytes and setWorkGoVersionBytes", func(t *testing.T) {
		oldVer, out, changed, err := setGoVersionBytes("sample.mod", modData, "1.27.1")
		if err != nil || !changed || oldVer != "1.27.0" || !strings.Contains(string(out), "go 1.27.1") {
			t.Fatalf("setGoVersionBytes = (%q, changed=%v, err=%v)", oldVer, changed, err)
		}
		if _, _, changed, err := setGoVersionBytes("sample.mod", modData, "1.27.0"); err != nil || changed {
			t.Fatalf("setGoVersionBytes(same) = (changed=%v, err=%v)", changed, err)
		}

		wOut, wChanged, err := setWorkGoVersionBytes("sample.work", workData, "1.27.1")
		if err != nil || !wChanged || !strings.Contains(string(wOut), "go 1.27.1") {
			t.Fatalf("setWorkGoVersionBytes = (changed=%v, err=%v)", wChanged, err)
		}
		if _, wChanged, err := setWorkGoVersionBytes("sample.work", workData, "1.27.0"); err != nil || wChanged {
			t.Fatalf("setWorkGoVersionBytes(same) = (changed=%v, err=%v)", wChanged, err)
		}
	})
}

func TestLocalReplaceLayersAndDependentsPure(t *testing.T) {
	aDir := filepath.Join(string(filepath.Separator), "repo", "a")
	subDir := filepath.Join(aDir, "sub")
	bDir := filepath.Join(string(filepath.Separator), "repo", "b")

	t.Run("topological layering and reverse dependents", func(t *testing.T) {
		ws := &Workspace{
			Modules: []*Module{
				{RelDir: "a", AbsDir: aDir},
				{RelDir: "a/sub", AbsDir: subDir, LocalReplaces: []LocalReplace{{AbsTarget: aDir}}},
				{RelDir: "b", AbsDir: bDir},
			},
		}

		layers := ws.LocalReplaceLayers(nil)
		if len(layers) != 2 || !slices.Equal(moduleRelDirs(layers[0]), []string{"a", "b"}) || !slices.Equal(moduleRelDirs(layers[1]), []string{"a/sub"}) {
			t.Fatalf("unexpected layers: %+v", layers)
		}

		dirty := ws.LocalReplaceDependents([]string{"a"})
		if !dirty["a"] || !dirty["a/sub"] || dirty["b"] {
			t.Fatalf("LocalReplaceDependents([a]) = %v", dirty)
		}
	})

	t.Run("cyclic local replaces emit sequential single-module layers", func(t *testing.T) {
		ws := &Workspace{
			Modules: []*Module{
				{RelDir: "a", AbsDir: aDir, LocalReplaces: []LocalReplace{{AbsTarget: bDir}}},
				{RelDir: "b", AbsDir: bDir, LocalReplaces: []LocalReplace{{AbsTarget: aDir}}},
			},
		}
		layers := ws.LocalReplaceLayers(nil)
		if len(layers) != 2 || len(layers[0]) != 1 || len(layers[1]) != 1 {
			t.Fatalf("expected 2 sequential single-module layers, got %+v", layers)
		}
	})
}

func TestIsMirroredPathPure(t *testing.T) {
	repo := filepath.Join(string(filepath.Separator), "repo")
	mods := []*Module{
		{RelDir: "a", AbsDir: filepath.Join(repo, "a")},
		{RelDir: "b", AbsDir: filepath.Join(repo, "b")},
	}
	tests := []struct {
		name   string
		target string
		want   bool
	}{
		{name: "exact module dir", target: filepath.Join(repo, "a"), want: true},
		{name: "subdir inside module", target: filepath.Join(repo, "a", "pkg"), want: true},
		{name: "unmirrored sibling inside repo", target: filepath.Join(repo, "helper"), want: false},
		{name: "outside repo", target: filepath.Join(string(filepath.Separator), "extlib"), want: false},
		{name: "inside skipped .git dir", target: filepath.Join(repo, "a", ".git", "sub"), want: false},
		{name: "inside skipped node_modules", target: filepath.Join(repo, "b", "node_modules", "pkg"), want: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMirroredPath(tc.target, mods); got != tc.want {
				t.Fatalf("isMirroredPath(%q) = %v, want %v", tc.target, got, tc.want)
			}
		})
	}
}

func TestLoadModes(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "go.work.example"), "go 1.27.0\n\nuse (\n\t./a\n\t./a/sub\n\t./b\n)\n")
	writeTestFile(t, filepath.Join(root, "a", "go.mod"), "module example.com/a\n\ngo 1.27.0\n")
	writeTestFile(t, filepath.Join(root, "a", "sub", "go.mod"), "module example.com/a/sub\n\ngo 1.27.0\n")
	writeTestFile(t, filepath.Join(root, "b", "go.mod"), "module example.com/b\n\ngo 1.27.0\n")

	tests := []struct {
		name     string
		dir      string
		spec     Spec
		env      []string
		wantWork string
		wantDirs []string
	}{
		{
			name:     "auto uses GOWORK",
			dir:      root,
			spec:     Spec{Mode: ModeAuto},
			env:      []string{"GOWORK=" + filepath.Join(root, "go.work.example")},
			wantWork: "go.work.example",
			wantDirs: []string{"a", "a/sub", "b"},
		},
		{
			name:     "auto GOWORK=off discovers single module",
			dir:      filepath.Join(root, "a"),
			spec:     Spec{Mode: ModeAuto},
			env:      []string{"GOWORK=off"},
			wantDirs: []string{"."},
		},
		{
			name:     "walk discovers all modules without go.work",
			dir:      root,
			spec:     Spec{Mode: ModeWalk},
			wantDirs: []string{"a", "a/sub", "b"},
		},
		{
			name:     "modules deduplicates equivalent paths",
			dir:      root,
			spec:     Spec{Mode: ModeModules, Dirs: []string{"a", "./a", "b"}},
			wantDirs: []string{"a", "b"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ws, err := Load(tc.dir, tc.spec, tc.env)
			if err != nil {
				t.Fatalf("Load error = %v", err)
			}
			if ws.WorkRel != tc.wantWork || !slices.Equal(ws.RelDirs(), tc.wantDirs) {
				t.Fatalf("Load = (WorkRel=%q, RelDirs=%v), want (%q, %v)", ws.WorkRel, ws.RelDirs(), tc.wantWork, tc.wantDirs)
			}
		})
	}
}

func TestShadowIsolationAndApply(t *testing.T) {
	t.Run("external replace rewrite, reset, restore, and apply", func(t *testing.T) {
		outer := t.TempDir()
		writeTestFile(t, filepath.Join(outer, "extlib", "go.mod"), "module example.com/extlib\n\ngo 1.27.0\n")

		repo := filepath.Join(outer, "repo")
		writeTestFile(t, filepath.Join(repo, "go.work"), "go 1.27.0\n\nuse ./app\n")
		origMod := "module example.com/app\n\ngo 1.27.0\n\nrequire (\n\texample.com/dep v1.0.0\n\texample.com/extlib v0.0.0\n)\n\nreplace example.com/extlib => ../../extlib\n"
		writeTestFile(t, filepath.Join(repo, "app", "go.mod"), origMod)
		writeTestFile(t, filepath.Join(repo, "app", "main.go"), "package app\n")

		ws, err := Load(repo, Spec{Mode: ModeWork}, nil)
		if err != nil {
			t.Fatal(err)
		}
		realSnap, err := TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
		if err != nil {
			t.Fatal(err)
		}
		shadow, err := NewShadow(ws)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = shadow.Close() }()

		shadowModPath := filepath.Join(shadow.Workspace.Root, "app", "go.mod")
		shadowModBytes, _ := os.ReadFile(shadowModPath)
		if strings.Contains(string(shadowModBytes), "../../extlib") {
			t.Fatalf("shadow go.mod kept relative external replace:\n%s", shadowModBytes)
		}

		baseShadowSnap, err := shadow.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := RewriteRequires(shadowModPath, map[string]string{"example.com/dep": "v1.2.0"}); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(shadow.Workspace.Root, "app", "go.sum"), "example.com/dep v1.2.0 h1:abc=\n")
		if err := shadow.Reset(baseShadowSnap); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(shadow.Workspace.Root, "app", "go.sum")); !os.IsNotExist(err) {
			t.Fatalf("shadow go.sum survived Reset: %v", err)
		}

		if _, err := RewriteRequires(shadowModPath, map[string]string{"example.com/dep": "v1.3.0"}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := SetGoVersion(shadowModPath, "1.27.1"); err != nil {
			t.Fatal(err)
		}
		if _, err := SetWorkGoVersion(shadow.Workspace.WorkFile, "1.27.1"); err != nil {
			t.Fatal(err)
		}

		finalSnap, err := shadow.FinalSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		diffs := DiffFiles(realSnap, finalSnap)
		if len(diffs) != 2 {
			t.Fatalf("expected 2 diffs, got %d: %+v", len(diffs), diffs)
		}
		if err := Apply(ws.Root, diffs); err != nil {
			t.Fatal(err)
		}
		appliedMod, _ := os.ReadFile(filepath.Join(repo, "app", "go.mod"))
		got := string(appliedMod)
		for _, want := range []string{"example.com/dep v1.3.0", "replace example.com/extlib => ../../extlib", "go 1.27.1"} {
			if !strings.Contains(got, want) {
				t.Errorf("applied go.mod missing %q:\n%s", want, got)
			}
		}
	})

	t.Run("custom go.work.example in root module is never hard-linked or truncated and CRLF stays zero-diff", func(t *testing.T) {
		outer := t.TempDir()
		repo := filepath.Join(outer, "repo")
		workContent := "go 1.27.0\n\nuse (\n\t.\n\t./a\n)\n\nreplace example.com/extwork => ../extwork\n"
		workSumContent := "example.com/dummy v1.0.0 h1:abc=\n"
		writeTestFile(t, filepath.Join(outer, "extwork", "go.mod"), "module example.com/extwork\n\ngo 1.27.0\n")
		writeTestFile(t, filepath.Join(repo, "go.work.example"), workContent)
		writeTestFile(t, filepath.Join(repo, "go.work.example.sum"), workSumContent)
		writeTestFile(t, filepath.Join(repo, "go.mod"), "module example.com/root\r\n\r\ngo 1.27.0\r\n\r\nreplace example.com/extwork => ../extwork\r\n")
		writeTestFile(t, filepath.Join(repo, "a", "go.mod"), "module example.com/a\n\ngo 1.27.0\n")

		ws, err := Load(repo, Spec{Mode: ModeWork, File: "go.work.example"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		realSnap, err := TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
		if err != nil {
			t.Fatal(err)
		}
		shadow, err := NewShadow(ws)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = shadow.Close() }()

		if got, _ := os.ReadFile(filepath.Join(repo, "go.work.example")); string(got) != workContent {
			t.Fatalf("real go.work.example corrupted: %q", got)
		}
		writeTestFile(t, shadow.Workspace.WorkFile+".sum", "mutated\n")
		if got, _ := os.ReadFile(filepath.Join(repo, "go.work.example.sum")); string(got) != workSumContent {
			t.Fatalf("real go.work.example.sum was hard-linked: %q", got)
		}
		if got, _ := os.ReadFile(shadow.Workspace.WorkFile); bytes.Contains(got, []byte("../extwork")) {
			t.Fatalf("shadow go.work.example kept relative external replace:\n%s", got)
		}
		finalSnap, err := shadow.FinalSnapshot()
		if err != nil {
			t.Fatal(err)
		}
		if diffs := DiffFiles(realSnap, finalSnap); len(diffs) != 0 {
			t.Fatalf("expected 0 diffs on untouched CRLF shadow, got %+v", diffs)
		}
	})

	t.Run("in-root unmirrored local replace is rewritten to absolute path", func(t *testing.T) {
		repo := t.TempDir()
		writeTestFile(t, filepath.Join(repo, "go.work"), "go 1.27.0\n\nuse ./a\n")
		writeTestFile(t, filepath.Join(repo, "helper", "go.mod"), "module example.com/helper\n\ngo 1.27.0\n")
		writeTestFile(t, filepath.Join(repo, "a", "go.mod"), "module example.com/a\n\ngo 1.27.0\n\nreplace example.com/helper => ../helper\n")

		ws, err := Load(repo, Spec{Mode: ModeWork}, nil)
		if err != nil {
			t.Fatal(err)
		}
		shadow, err := NewShadow(ws)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = shadow.Close() }()

		got, _ := os.ReadFile(filepath.Join(shadow.Workspace.Root, "a", "go.mod"))
		if bytes.Contains(got, []byte("../helper")) {
			t.Fatalf("unmirrored in-root replace ../helper not rewritten:\n%s", got)
		}
	})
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

func moduleRelDirs(mods []*Module) []string {
	out := make([]string, len(mods))
	for i, m := range mods {
		out[i] = m.RelDir
	}
	return out
}
