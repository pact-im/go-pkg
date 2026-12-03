package tests

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.pact.im/x/goship/internal/vcs"
)

func TestVCSContract(t *testing.T) {
	ctx := context.Background()

	for _, h := range allHarnesses() {
		t.Run(h.name, func(t *testing.T) {
			if _, err := exec.LookPath(h.binary); err != nil {
				t.Skipf("%s binary not found in PATH: %v", h.binary, err)
			}

			v, commitFile := h.setup(t, "workspace.txtar")

			if v.Name() != h.name {
				t.Fatalf("Name() = %q, want %q", v.Name(), h.name)
			}

			rev, err := v.ResolveRev(ctx, "")
			if err != nil {
				t.Fatalf("ResolveRev: %v", err)
			}
			if rev.ID == "" {
				t.Fatal("ResolveRev returned empty ID")
			}

			entries, err := v.ListFiles(ctx, rev.ID, "a")
			if err != nil {
				t.Fatalf("ListFiles: %v", err)
			}
			if !slices.ContainsFunc(entries, func(e vcs.FileEntry) bool { return e.Path == "a/go.mod" }) {
				t.Fatalf("ListFiles(a) missing a/go.mod: %+v", entries)
			}

			data, err := v.ReadFile(ctx, rev.ID, "a/go.mod")
			if err != nil {
				t.Fatalf("ReadFile: %v", err)
			}
			if !strings.Contains(string(data), "module example.com/a") {
				t.Fatalf("unexpected a/go.mod: %s", data)
			}

			// Verify Export extracts tracked files at rev.ID.
			if exp, ok := v.(vcs.Exporter); ok {
				exportDir := t.TempDir()
				if err := exp.Export(ctx, rev.ID, exportDir); err != nil {
					t.Fatalf("Export: %v", err)
				}
				exported, err := os.ReadFile(filepath.Join(exportDir, "a", "go.mod"))
				if err != nil {
					t.Fatalf("read exported a/go.mod: %v", err)
				}
				if string(exported) != string(data) {
					t.Fatalf("exported a/go.mod = %q, want %q", exported, data)
				}
			}

			// Verify Begin + Tag + Close (without Publish) leaves repository tags untouched.
			sess, err := v.Begin(ctx, rev)
			if err != nil {
				t.Fatalf("Begin: %v", err)
			}
			if err := sess.Tag(ctx, "aborted/v0.0.1", vcs.TagOptions{Message: "aborted"}); err != nil {
				t.Fatalf("Tag: %v", err)
			}
			if err := sess.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			tags, err := v.Tags(ctx)
			if err != nil {
				t.Fatalf("Tags: %v", err)
			}
			if slices.Contains(tags, "aborted/v0.0.1") {
				t.Fatalf("aborted tag leaked into repo: %v", tags)
			}

			// Verify ChangedFiles detects edits scoped to a subdirectory.
			commitFile(t, "b/b.go", "package b\n\nconst V = 2\n")
			rev2, err := v.ResolveRev(ctx, "")
			if err != nil {
				t.Fatalf("ResolveRev after edit: %v", err)
			}
			changedA, err := v.ChangedFiles(ctx, rev.ID, rev2.ID, "a")
			if err != nil {
				t.Fatalf("ChangedFiles(a): %v", err)
			}
			if len(changedA) != 0 {
				t.Fatalf("ChangedFiles(a) = %v, want empty", changedA)
			}
			changedB, err := v.ChangedFiles(ctx, rev.ID, rev2.ID, "b")
			if err != nil {
				t.Fatalf("ChangedFiles(b): %v", err)
			}
			if !slices.Contains(changedB, "b/b.go") {
				t.Fatalf("ChangedFiles(b) = %v, want b/b.go", changedB)
			}
		})
	}
}
