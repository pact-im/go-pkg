package toolchain

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSetEnv(t *testing.T) {
	base := []string{"PATH=/usr/bin", "GOWORK=/old/go.work", "gowork=/dup/go.work", "HOME=/home/user"}
	got := setEnv(base, "GOWORK", "off")
	want := []string{"PATH=/usr/bin", "GOWORK=off", "HOME=/home/user"}
	if !slices.Equal(got, want) {
		t.Fatalf("setEnv = %v, want %v", got, want)
	}

	appended := setEnv([]string{"PATH=/usr/bin"}, "GOWORK", "/tmp/go.work")
	if !slices.Equal(appended, []string{"PATH=/usr/bin", "GOWORK=/tmp/go.work"}) {
		t.Fatalf("setEnv append = %v", appended)
	}
}

func TestDecodeStream(t *testing.T) {
	raw := []byte(`{"Path":"a","Version":"v1.0.0"}{"Path":"b","Version":"v2.0.0","Error":{"Err":"boom"}}`)
	got, err := decodeStream[ModuleInfo](raw)
	if err != nil {
		t.Fatalf("decodeStream error = %v", err)
	}
	if len(got) != 2 || got[0].Path != "a" || got[1].Error == nil || got[1].Error.Err != "boom" {
		t.Fatalf("unexpected decoded stream: %+v", got)
	}

	if _, err := decodeStream[ModuleInfo]([]byte(`{"Path":`)); err == nil {
		t.Fatal("expected error on truncated JSON stream")
	}
}

func TestGoRunnerLocalModule(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/sample\n\ngo 1.27.0\n")
	writeFile(t, filepath.Join(dir, "sample.go"), "package sample\n\nfunc Value() int { return 42 }\n")
	writeFile(t, filepath.Join(dir, "sample_test.go"), `package sample

import "testing"

func TestValue(t *testing.T) {
	if Value() != 42 {
		t.Fatal("wrong")
	}
}
`)

	runner := NewGoRunner()
	mods, err := runner.ListModules(t.Context(), dir, "")
	if err != nil {
		t.Fatalf("ListModules error = %v", err)
	}
	if len(mods) != 1 || mods[0].Path != "example.com/sample" || !mods[0].Main {
		t.Fatalf("ListModules = %+v", mods)
	}

	if err := runner.ModTidy(t.Context(), dir); err != nil {
		t.Fatalf("ModTidy error = %v", err)
	}

	refs, err := runner.ListReachablePackages(t.Context(), dir, "", []string{"./..."})
	if err != nil {
		t.Fatalf("ListReachablePackages error = %v", err)
	}
	if len(refs) != 1 || refs[0].ImportPath != "example.com/sample" {
		t.Fatalf("ListReachablePackages = %+v", refs)
	}

	out, err := runner.RunTests(t.Context(), dir, "", TestOptions{Patterns: []string{"./..."}, Short: true})
	if err != nil {
		t.Fatalf("RunTests error = %v", err)
	}
	if out.Failed || out.DecodeErr != nil || len(out.Events) == 0 {
		t.Fatalf("unexpected passing RunTests result: failed=%v decodeErr=%v events=%d", out.Failed, out.DecodeErr, len(out.Events))
	}

	// Failing test must set Failed=true without returning a Go error.
	writeFile(t, filepath.Join(dir, "sample_test.go"), `package sample

import "testing"

func TestFail(t *testing.T) {
	t.Fatal("intentional failure")
}
`)
	failedOut, err := runner.RunTests(t.Context(), dir, "", TestOptions{Patterns: []string{"./..."}})
	if err != nil {
		t.Fatalf("RunTests(failing) unexpected error = %v", err)
	}
	if !failedOut.Failed {
		t.Fatal("expected Failed=true for failing test")
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}
