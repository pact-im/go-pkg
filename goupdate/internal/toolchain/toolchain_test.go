package toolchain

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSetEnv(t *testing.T) {
	tests := []struct {
		name string
		base []string
		key  string
		val  string
		want []string
	}{
		{
			name: "replaces case-insensitive duplicates",
			base: []string{"PATH=/usr/bin", "GOWORK=/old/go.work", "gowork=/dup/go.work", "HOME=/home/user"},
			key:  "GOWORK",
			val:  "off",
			want: []string{"PATH=/usr/bin", "GOWORK=off", "HOME=/home/user"},
		},
		{
			name: "appends missing key",
			base: []string{"PATH=/usr/bin"},
			key:  "GOWORK",
			val:  "/tmp/go.work",
			want: []string{"PATH=/usr/bin", "GOWORK=/tmp/go.work"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := SetEnv(tc.base, tc.key, tc.val); !slices.Equal(got, tc.want) {
				t.Fatalf("SetEnv = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDecodeStream(t *testing.T) {
	t.Run("valid multi-object stream", func(t *testing.T) {
		raw := []byte(`{"Path":"a","Version":"v1.0.0"}{"Path":"b","Version":"v2.0.0","Error":{"Err":"boom"}}`)
		got, err := decodeStream[ModuleInfo](raw)
		if err != nil {
			t.Fatalf("decodeStream error = %v", err)
		}
		if len(got) != 2 || got[0].Path != "a" || got[1].Error == nil || got[1].Error.Err != "boom" {
			t.Fatalf("unexpected decoded stream: %+v", got)
		}
	})

	t.Run("truncated JSON fails", func(t *testing.T) {
		if _, err := decodeStream[ModuleInfo]([]byte(`{"Path":`)); err == nil {
			t.Fatal("expected error on truncated JSON stream")
		}
	})
}

func TestParseReachablePackages(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  []PackageRef
	}{
		{
			name:  "deduplicates and skips test mains and malformed lines",
			input: "example.com/a\texample.com/a\nexample.com/a\texample.com/a\nexample.com/a\texample.com/a.test\n\nbadline\nexample.com/b\texample.com/b/sub\n",
			want: []PackageRef{
				{ModulePath: "example.com/a", ImportPath: "example.com/a"},
				{ModulePath: "example.com/b", ImportPath: "example.com/b/sub"},
			},
		},
		{name: "empty output", input: "", want: nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseReachablePackages([]byte(tc.input)); !slices.Equal(got, tc.want) {
				t.Fatalf("parseReachablePackages = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestDecodeTestEvents(t *testing.T) {
	t.Run("valid JSON event stream", func(t *testing.T) {
		raw := []byte(`{"Action":"pass","Package":"example.com/a","Elapsed":0.1}` + "\n" +
			`{"Action":"build-fail","ImportPath":"example.com/b","FailedBuild":"example.com/b"}` + "\n")
		events, tail, err := decodeTestEvents(raw)
		if err != nil || len(tail) != 0 || len(events) != 2 {
			t.Fatalf("decodeTestEvents = (len=%d, err=%v, tail=%q)", len(events), err, tail)
		}
		if events[0].Action != TestActionPass || events[1].Action != TestActionBuildFail || events[1].FailedBuild != "example.com/b" {
			t.Fatalf("unexpected events: %+v", events)
		}
	})

	t.Run("malformed tail preserved", func(t *testing.T) {
		raw := []byte(`{"Action":"pass","Package":"example.com/a"}` + "\nnot-json\n")
		events, tail, err := decodeTestEvents(raw)
		if err == nil || len(events) != 1 || len(tail) == 0 {
			t.Fatalf("decodeTestEvents = (len=%d, err=%v, tail=%q)", len(events), err, tail)
		}
	})
}

func TestGoRunnerLocalModule(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/sample\n\ngo 1.27.0\n")
	writeFile(t, filepath.Join(dir, "sample.go"), "package sample\n\nfunc Value() int { return 42 }\n")
	writeFile(t, filepath.Join(dir, "sample_test.go"), "package sample\n\nimport \"testing\"\n\nfunc TestValue(t *testing.T) { if Value() != 42 { t.Fatal(\"wrong\") } }\n")

	runner := NewGoRunner()
	mods, err := runner.ListModules(t.Context(), dir, "")
	if err != nil || len(mods) != 1 || mods[0].Path != "example.com/sample" || !mods[0].Main {
		t.Fatalf("ListModules = (%+v, %v)", mods, err)
	}
	if err := runner.ModTidy(t.Context(), dir); err != nil {
		t.Fatalf("ModTidy error = %v", err)
	}
	refs, err := runner.ListReachablePackages(t.Context(), dir, "", []string{"./..."})
	if err != nil || len(refs) != 1 || refs[0].ImportPath != "example.com/sample" {
		t.Fatalf("ListReachablePackages = (%+v, %v)", refs, err)
	}
	out, err := runner.RunTests(t.Context(), dir, "", TestOptions{Patterns: []string{"./..."}, Short: true})
	if err != nil || out.Failed || out.DecodeErr != nil || len(out.Events) == 0 {
		t.Fatalf("RunTests(pass) = (%+v, %v)", out, err)
	}

	writeFile(t, filepath.Join(dir, "sample_test.go"), "package sample\n\nimport \"testing\"\n\nfunc TestFail(t *testing.T) { t.Fatal(\"boom\") }\n")
	failedOut, err := runner.RunTests(t.Context(), dir, "", TestOptions{Patterns: []string{"./..."}})
	if err != nil || !failedOut.Failed {
		t.Fatalf("RunTests(fail) = (%+v, %v)", failedOut, err)
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = runner.RunTests(canceledCtx, dir, "", TestOptions{Patterns: []string{"./..."}})
	cmdErr, ok := errors.AsType[*CommandError](err)
	if !ok || !errors.Is(err, context.Canceled) || cmdErr.Dir != dir {
		t.Fatalf("RunTests(canceled) error = %v, want *CommandError wrapping context.Canceled", err)
	}
}

func writeFile(t *testing.T, p, content string) {
	t.Helper()
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
}
