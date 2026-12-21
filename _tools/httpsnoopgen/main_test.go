package main

import (
	"bytes"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerate(t *testing.T) {
	src, err := generate("httpsnoop")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	code := string(src)
	if _, err := parser.ParseFile(token.NewFileSet(), "wrap.go", code, parser.ParseComments); err != nil {
		t.Fatalf("generated code is not valid Go: %v", err)
	}

	// Verify generated bitmask constants match optionalIfaces.
	for _, iface := range optionalIfaces {
		if !strings.Contains(code, iface.BitConst) {
			t.Fatalf("generated code missing bit constant %s", iface.BitConst)
		}
	}

	// Verify all 511 non-zero combo type names are unique and present, and
	// dispatchWrap routes combo == 0 through default to *rwCore.
	seen := make(map[string]bool, 511)
	for c := 1; c < 512; c++ {
		name := comboTypeName(c)
		if seen[name] {
			t.Fatalf("duplicate combo type name %q at combo %d", name, c)
		}
		seen[name] = true
		if !strings.Contains(code, "type "+name+" struct{ *rwCore }") {
			t.Fatalf("generated code missing type %s", name)
		}
		if !strings.Contains(code, "return "+name+"{c}") {
			t.Fatalf("dispatchWrap missing return for %s", name)
		}
	}

	if got := comboTypeName(1<<8 | 1<<5 | 1<<0); got != "rwFlushHijackWriteStr" {
		t.Fatalf("comboTypeName(Flush|Hijack|WriteStr) = %q", got)
	}
}

func TestGenerate_InvalidPackage(t *testing.T) {
	for _, pkg := range []string{"", "_", "123bad", "func", "a-b"} {
		if _, err := generate(pkg); err == nil {
			t.Errorf("generate(%q) succeeded, want error", pkg)
		}
	}
}

func TestRun(t *testing.T) {
	out := filepath.Join(t.TempDir(), "wrap.go")
	if err := run("httpsnoop", out); err != nil {
		t.Fatalf("run: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	want, err := generate("httpsnoop")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("run output differs from generate")
	}

	if err := run("bad pkg", out); err == nil {
		t.Fatal("run with invalid package succeeded, want error")
	}
}

func TestWrapGoUpToDate(t *testing.T) {
	want, err := generate("httpsnoop")
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	target := filepath.Join("..", "..", "httpsnoop", "wrap.go")
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("read %s: %v", target, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is out of date; run `go generate ./httpsnoop`", target)
	}
}
