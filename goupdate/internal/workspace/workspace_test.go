package workspace

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestParseSpec(t *testing.T) {
	tests := []struct {
		raw     string
		want    Spec
		wantErr bool
	}{
		{raw: "", want: Spec{Mode: ModeAuto}},
		{raw: "auto", want: Spec{Mode: ModeAuto}},
		{raw: "walk", want: Spec{Mode: ModeWalk}},
		{raw: "work", want: Spec{Mode: ModeWork}},
		{raw: "work:go.work.example", want: Spec{Mode: ModeWork, File: "go.work.example"}},
		{raw: "modules:a, b", want: Spec{Mode: ModeModules, Dirs: []string{"a", "b"}}},
		{raw: "auto:foo", wantErr: true},
		{raw: "walk:foo", wantErr: true},
		{raw: "work:", wantErr: true},
		{raw: "modules:", wantErr: true},
		{raw: "modules:a,,b", wantErr: true},
		{raw: "bogus", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			got, err := ParseSpec(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ParseSpec(%q) succeeded (%+v), want error", tc.raw, got)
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

func TestLoadModesAndLayers(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, filepath.Join(root, "go.work.example"), `go 1.27.0

use (
	./a
	./a/sub
	./b
)
`)
	writeTestFile(t, filepath.Join(root, "a", "go.mod"), `module example.com/a

go 1.27.0

require example.com/ext v1.0.0
`)
	writeTestFile(t, filepath.Join(root, "a", "sub", "go.mod"), `module example.com/a/sub

go 1.27.0

require example.com/a v0.0.0-00010101000000-000000000000

replace example.com/a => ../
`)
	writeTestFile(t, filepath.Join(root, "b", "go.mod"), `module example.com/b

go 1.27.0
`)

	// Auto mode with GOWORK pointing to go.work.example.
	ws, err := Load(root, Spec{Mode: ModeAuto}, []string{"GOWORK=" + filepath.Join(root, "go.work.example")})
	if err != nil {
		t.Fatalf("Load(auto+GOWORK) error = %v", err)
	}
	if ws.Info.Mode != ModeWork || ws.WorkRel != "go.work.example" {
		t.Fatalf("unexpected workspace info: %+v, WorkRel=%q", ws.Info, ws.WorkRel)
	}
	if !slices.Equal(ws.RelDirs(), []string{"a", "a/sub", "b"}) {
		t.Fatalf("RelDirs = %v", ws.RelDirs())
	}

	// Topological layering must put "a" strictly before "a/sub".
	layers := ws.LocalReplaceLayers(nil)
	if len(layers) != 2 {
		t.Fatalf("expected 2 layers, got %d", len(layers))
	}
	layer0 := moduleRelDirs(layers[0])
	layer1 := moduleRelDirs(layers[1])
	if !slices.Equal(layer0, []string{"a", "b"}) || !slices.Equal(layer1, []string{"a/sub"}) {
		t.Fatalf("layers = %v, %v", layer0, layer1)
	}

	// LocalReplaceDependents propagates from "a" to "a/sub".
	dirty := ws.LocalReplaceDependents([]string{"a"})
	if !dirty["a"] || !dirty["a/sub"] || dirty["b"] {
		t.Fatalf("LocalReplaceDependents([a]) = %v", dirty)
	}

	// Auto mode with GOWORK=off from inside ./a discovers single module ./a.
	single, err := Load(filepath.Join(root, "a"), Spec{Mode: ModeAuto}, []string{"GOWORK=off"})
	if err != nil {
		t.Fatalf("Load(GOWORK=off) error = %v", err)
	}
	if single.WorkFile != "" || len(single.Modules) != 1 || single.Modules[0].Path != "example.com/a" {
		t.Fatalf("unexpected single-module load: %+v", single)
	}

	// Walk mode discovers all 3 modules without go.work.
	walked, err := Load(root, Spec{Mode: ModeWalk}, nil)
	if err != nil {
		t.Fatalf("Load(walk) error = %v", err)
	}
	if walked.WorkFile != "" || !slices.Equal(walked.RelDirs(), []string{"a", "a/sub", "b"}) {
		t.Fatalf("walked = %+v", walked.RelDirs())
	}

	// Explicit modules mode.
	explicit, err := Load(root, Spec{Mode: ModeModules, Dirs: []string{"b"}}, nil)
	if err != nil {
		t.Fatalf("Load(modules) error = %v", err)
	}
	if len(explicit.Modules) != 1 || explicit.Modules[0].Path != "example.com/b" {
		t.Fatalf("explicit = %+v", explicit.Modules)
	}
}

func TestShadowIsolationResetExternalReplaceAndApply(t *testing.T) {
	outer := t.TempDir()
	extDir := filepath.Join(outer, "extlib")
	writeTestFile(t, filepath.Join(extDir, "go.mod"), "module example.com/extlib\n\ngo 1.27.0\n")

	repo := filepath.Join(outer, "repo")
	writeTestFile(t, filepath.Join(repo, "go.work"), "go 1.27.0\n\nuse ./app\n")
	origMod := `module example.com/app

go 1.27.0

require (
	example.com/dep v1.0.0
	example.com/extlib v0.0.0
)

replace example.com/extlib => ../../extlib
`
	writeTestFile(t, filepath.Join(repo, "app", "go.mod"), origMod)
	writeTestFile(t, filepath.Join(repo, "app", "main.go"), "package app\n")

	ws, err := Load(repo, Spec{Mode: ModeWork}, nil)
	if err != nil {
		t.Fatalf("Load error = %v", err)
	}
	realSnap, err := TakeSnapshot(ws.Root, ws.RelDirs(), ws.WorkRel)
	if err != nil {
		t.Fatalf("TakeSnapshot error = %v", err)
	}

	shadow, err := NewShadow(ws)
	if err != nil {
		t.Fatalf("NewShadow error = %v", err)
	}
	defer func() {
		if cerr := shadow.Close(); cerr != nil {
			t.Errorf("shadow.Close() = %v", cerr)
		}
	}()

	// External replace inside shadow must be rewritten to an absolute path.
	shadowModPath := filepath.Join(shadow.Workspace.Root, "app", "go.mod")
	shadowModBytes, err := os.ReadFile(shadowModPath)
	if err != nil {
		t.Fatalf("read shadow go.mod: %v", err)
	}
	if strings.Contains(string(shadowModBytes), "../../extlib") {
		t.Fatalf("shadow go.mod kept relative external replace:\n%s", shadowModBytes)
	}

	baseShadowSnap, err := shadow.Snapshot()
	if err != nil {
		t.Fatalf("shadow.Snapshot error = %v", err)
	}

	// Mutate shadow go.mod and add a go.sum.
	changed, err := RewriteRequires(shadowModPath, map[string]string{
		"example.com/dep":    "v1.2.0",
		"example.com/extlib": "v9.9.9", // locally replaced: must NOT change
	})
	if err != nil || !changed {
		t.Fatalf("RewriteRequires = (%v, %v), want (true, nil)", changed, err)
	}
	writeTestFile(t, filepath.Join(shadow.Workspace.Root, "app", "go.sum"), "example.com/dep v1.2.0 h1:abc=\n")

	// Real go.mod must still be untouched.
	realNow, err := os.ReadFile(filepath.Join(repo, "app", "go.mod"))
	if err != nil {
		t.Fatalf("read real go.mod: %v", err)
	}
	if string(realNow) != origMod {
		t.Fatalf("real go.mod was mutated during shadow edit:\n%s", realNow)
	}

	// Reset restores shadow back to baseShadowSnap and removes the newly created go.sum.
	if err := shadow.Reset(baseShadowSnap); err != nil {
		t.Fatalf("shadow.Reset error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(shadow.Workspace.Root, "app", "go.sum")); !os.IsNotExist(err) {
		t.Fatalf("shadow go.sum survived Reset: %v", err)
	}

	// Apply a new change, verify FinalSnapshot restores relative external replace.
	if _, err := RewriteRequires(shadowModPath, map[string]string{"example.com/dep": "v1.3.0"}); err != nil {
		t.Fatalf("RewriteRequires error = %v", err)
	}
	if oldVer, changed, err := SetGoVersion(shadowModPath, "1.27.1"); err != nil || !changed || oldVer != "1.27.0" {
		t.Fatalf("SetGoVersion = (%q, %v, %v)", oldVer, changed, err)
	}
	if changed, err := SetWorkGoVersion(shadow.Workspace.WorkFile, "1.27.1"); err != nil || !changed {
		t.Fatalf("SetWorkGoVersion = (%v, %v)", changed, err)
	}

	finalSnap, err := shadow.FinalSnapshot()
	if err != nil {
		t.Fatalf("FinalSnapshot error = %v", err)
	}
	diffs := DiffFiles(realSnap, finalSnap)
	if len(diffs) != 2 {
		t.Fatalf("expected 2 changed files (go.work, app/go.mod), got %d: %+v", len(diffs), diffs)
	}
	if err := Apply(ws.Root, diffs); err != nil {
		t.Fatalf("Apply error = %v", err)
	}

	appliedMod, err := os.ReadFile(filepath.Join(repo, "app", "go.mod"))
	if err != nil {
		t.Fatalf("read applied go.mod: %v", err)
	}
	got := string(appliedMod)
	if !strings.Contains(got, "example.com/dep v1.3.0") {
		t.Fatalf("applied go.mod missing upgraded dep:\n%s", got)
	}
	if !strings.Contains(got, "example.com/extlib v0.0.0") {
		t.Fatalf("applied go.mod modified locally replaced dep:\n%s", got)
	}
	if !strings.Contains(got, "replace example.com/extlib => ../../extlib") {
		t.Fatalf("applied go.mod did not restore relative external replace:\n%s", got)
	}
	if !strings.Contains(got, "go 1.27.1") {
		t.Fatalf("applied go.mod missing updated go directive:\n%s", got)
	}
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
