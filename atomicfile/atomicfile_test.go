package atomicfile

import (
	"bytes"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"
)

var (
	_ io.Reader          = (*File)(nil)
	_ io.ReaderAt        = (*File)(nil)
	_ io.WriterTo        = (*File)(nil)
	_ io.Writer          = (*File)(nil)
	_ io.WriterAt        = (*File)(nil)
	_ io.StringWriter    = (*File)(nil)
	_ io.ReaderFrom      = (*File)(nil)
	_ io.Seeker          = (*File)(nil)
	_ io.ReadWriteSeeker = (*File)(nil)
)

func TestFileDoesNotImplementCloser(t *testing.T) {
	var f any = (*File)(nil)
	if _, ok := f.(io.Closer); ok {
		t.Fatal("*File must not implement io.Closer")
	}
}

func TestSplitName(t *testing.T) {
	sep := string(filepath.Separator)
	tests := []struct {
		name        string
		input       string
		wantDir     string
		wantBase    string
		wantInvalid bool
	}{
		{name: "bare filename", input: "out.txt", wantDir: "", wantBase: "out.txt"},
		{name: "nested relative", input: filepath.Join("a", "b", "out.txt"), wantDir: filepath.Join("a", "b") + sep, wantBase: "out.txt"},
		{name: "empty", input: "", wantInvalid: true},
		{name: "dot", input: ".", wantInvalid: true},
		{name: "dotdot", input: "..", wantInvalid: true},
		{name: "trailing separator", input: "dir" + sep, wantInvalid: true},
		{name: "nested dot", input: "dir" + sep + ".", wantInvalid: true},
		{name: "nested dotdot", input: "dir" + sep + "..", wantInvalid: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir, base, err := splitName("create", tc.input)
			if tc.wantInvalid {
				assertPathError(t, err, "create", tc.input, fs.ErrInvalid)
				return
			}
			if err != nil {
				t.Fatalf("splitName(%q) unexpected err = %v", tc.input, err)
			}
			if dir != tc.wantDir || base != tc.wantBase {
				t.Fatalf("splitName(%q) = (%q, %q), want (%q, %q)", tc.input, dir, base, tc.wantDir, tc.wantBase)
			}
		})
	}
}

func TestTruncateUTF8(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		maxBytes int
		want     string
	}{
		{name: "short ascii", input: "hello", maxBytes: 10, want: "hello"},
		{name: "exact fit", input: "hello", maxBytes: 5, want: "hello"},
		{name: "ascii cut", input: "abcdef", maxBytes: 3, want: "abc"},
		{name: "multibyte boundary preserved", input: "aжb", maxBytes: 2, want: "a"},
		{name: "multibyte fits", input: "aжb", maxBytes: 3, want: "aж"},
		{name: "4-byte rune excluded", input: "😀x", maxBytes: 3, want: ""},
		{name: "zero cap", input: "abc", maxBytes: 0, want: ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := truncateUTF8(tc.input, tc.maxBytes)
			if got != tc.want {
				t.Fatalf("truncateUTF8(%q, %d) = %q, want %q", tc.input, tc.maxBytes, got, tc.want)
			}
			if len(got) > tc.maxBytes || !utf8.ValidString(got) {
				t.Fatalf("truncateUTF8(%q, %d) produced invalid/oversized result %q", tc.input, tc.maxBytes, got)
			}
		})
	}
}

func FuzzTruncateUTF8(f *testing.F) {
	f.Add("config.json", 64)
	f.Add(strings.Repeat("ж", 40), 64)
	f.Add("😀😀😀", 5)
	f.Add("", 0)
	f.Fuzz(func(t *testing.T, s string, maxBytes int) {
		if maxBytes < 0 || !utf8.ValidString(s) {
			return
		}
		got := truncateUTF8(s, maxBytes)
		if len(got) > maxBytes {
			t.Fatalf("len(%q) = %d > maxBytes %d", got, len(got), maxBytes)
		}
		if !utf8.ValidString(got) {
			t.Fatalf("result is not valid UTF-8: %q", got)
		}
		if !strings.HasPrefix(s, got) {
			t.Fatalf("result %q is not a prefix of %q", got, s)
		}
	})
}

func TestFormatTempName(t *testing.T) {
	suffix := [8]byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xab, 0xcd, 0xef}
	longBase := strings.Repeat("a", 63) + "ж" + strings.Repeat("b", 136)
	got := formatTempName(longBase, suffix)
	if len(got) > maxTempBasePrefix+22 {
		t.Fatalf("formatTempName exceeded bounded length: len=%d (%q)", len(got), got)
	}
	if !strings.HasPrefix(got, "."+strings.Repeat("a", 63)+".") || !strings.HasSuffix(got, ".0123456789abcdef.tmp") {
		t.Fatalf("unexpected temp name %q", got)
	}
}

func TestWriteFile(t *testing.T) {
	longName := strings.Repeat("a", 62) + "ж" + strings.Repeat("b", 136)

	tests := []struct {
		name    string
		relName string
		seed    []byte
		data    []byte
		perm    fs.FileMode
		useCWD  bool
	}{
		{name: "create new", relName: "config.json", data: []byte("v1\n"), perm: 0o644},
		{name: "overwrite existing", relName: "config.json", seed: []byte("old"), data: []byte("v2\n"), perm: 0o600},
		{name: "empty nil data", relName: "empty.txt", seed: []byte("nonempty"), data: nil, perm: 0o644},
		{name: "relative cwd path", relName: "relative.txt", data: []byte("cwd"), perm: 0o644, useCWD: true},
		{name: "long utf8 name near NAME_MAX", relName: longName, data: []byte("long"), perm: 0o644},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, tc.relName)
			if tc.seed != nil {
				if err := os.WriteFile(target, tc.seed, 0o644); err != nil {
					t.Fatal(err)
				}
			}

			arg := target
			if tc.useCWD {
				t.Chdir(dir)
				arg = tc.relName
			}
			if err := WriteFile(arg, tc.data, tc.perm); err != nil {
				t.Fatalf("WriteFile(%q) error = %v", arg, err)
			}
			assertFileContent(t, target, string(tc.data))
			assertNoTempFiles(t, dir)
		})
	}
}

func TestPermissionsAndChmod(t *testing.T) {
	t.Run("create and overwrite read-only file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "readonly.txt")
		t.Cleanup(func() { _ = os.Chmod(target, 0o600) })

		if err := WriteFile(target, []byte("first"), 0o444); err != nil {
			t.Fatalf("WriteFile(0444) error = %v", err)
		}
		fi, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o200 != 0 {
			t.Fatalf("expected read-only mode, got %o", fi.Mode().Perm())
		}

		if err := WriteFile(target, []byte("second"), 0o644); err != nil {
			t.Fatalf("WriteFile(overwrite read-only) error = %v", err)
		}
		assertFileContent(t, target, "second")
		fi, err = os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o200 != 0 {
			t.Fatalf("expected preserved read-only mode, got %o", fi.Mode().Perm())
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("explicit Chmod overrides preserved mode on Commit", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "chmod.txt")
		t.Cleanup(func() { _ = os.Chmod(target, 0o600) })

		if err := os.WriteFile(target, []byte("writable"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Tighten writable file to read-only via File.Chmod.
		f, err := Open(target)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Abort() }()
		if err := f.Chmod(0o444); err != nil {
			t.Fatalf("Chmod(0444) error = %v", err)
		}
		if _, err := f.WriteAt([]byte("LOCKED"), 0); err != nil {
			t.Fatalf("WriteAt after Chmod(0444) error = %v", err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		assertFileContent(t, target, "LOCKEDle")
		fi, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o200 != 0 {
			t.Fatalf("expected read-only mode after Chmod(0444), got %o", fi.Mode().Perm())
		}

		// Loosen read-only file back to writable via File.Chmod.
		f2, err := Open(target)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f2.Abort() }()
		if err := f2.Chmod(0o644); err != nil {
			t.Fatalf("Chmod(0644) error = %v", err)
		}
		if err := f2.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		fi, err = os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o200 == 0 {
			t.Fatalf("expected writable mode after Chmod(0644), got %o", fi.Mode().Perm())
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("Abort removes read-only staged file cleanly", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "aborted-ro.txt")
		f, err := Create(target, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("temp"); err != nil {
			t.Fatal(err)
		}
		if err := f.Chmod(0o444); err != nil {
			t.Fatalf("Chmod(0444) error = %v", err)
		}
		if err := f.Abort(); err != nil {
			t.Fatalf("Abort after Chmod(0444) error = %v", err)
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("concurrent read-only target appearing before Commit", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "race-ro.txt")
		t.Cleanup(func() { _ = os.Chmod(target, 0o600) })

		f, err := Create(target, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = f.Abort() }()
		if _, err := f.WriteString("winner"); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte("other"), 0o444); err != nil {
			t.Fatal(err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit over concurrent read-only target error = %v", err)
		}
		assertFileContent(t, target, "winner")
		assertNoTempFiles(t, dir)
	})

	t.Run("unix preserves non-default executable mode", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("POSIX executable bits are not enforced on Windows")
		}
		dir := t.TempDir()
		execPath := filepath.Join(dir, "script.sh")
		if err := os.WriteFile(execPath, []byte("#!/bin/sh\n"), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := WriteFile(execPath, []byte("#!/bin/sh\necho ok\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(execPath)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0o750 {
			t.Fatalf("Unix perm = %o, want 0750", fi.Mode().Perm())
		}
	})
}

func TestWriteFileErrors(t *testing.T) {
	dir := t.TempDir()
	sub := filepath.Join(dir, "subdir")
	if err := os.Mkdir(sub, 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("directory target", func(t *testing.T) {
		err := WriteFile(sub, []byte("x"), 0o644)
		nr, ok := errors.AsType[*NotRegularError](err)
		if !ok || nr.Path != sub || !nr.Mode.IsDir() {
			t.Fatalf("WriteFile(dir) = %v, want *NotRegularError{Path:%q, Mode:dir}", err, sub)
		}
	})

	invalidPaths := []struct {
		name string
		path string
	}{
		{name: "empty path", path: ""},
		{name: "dot path", path: "."},
		{name: "dotdot path", path: ".."},
		{name: "trailing separator", path: dir + string(filepath.Separator)},
	}
	for _, tc := range invalidPaths {
		t.Run(tc.name, func(t *testing.T) {
			err := WriteFile(tc.path, []byte("x"), 0o644)
			assertPathError(t, err, "create", tc.path, fs.ErrInvalid)
		})
	}

	t.Run("missing parent", func(t *testing.T) {
		missing := filepath.Join(dir, "nope", "file.txt")
		if err := WriteFile(missing, []byte("x"), 0o644); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("WriteFile(missing parent) = %v, want fs.ErrNotExist", err)
		}
	})
}

func TestRootErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()
	af := InRoot(root)

	t.Run("nil root panics like os.Root", func(t *testing.T) {
		defer func() {
			if recover() == nil {
				t.Fatal("expected panic on nil *os.Root")
			}
		}()
		_, _ = InRoot(nil).Create("a.txt", 0o644)
	})

	invalidCases := []struct {
		name string
		path string
	}{
		{name: "empty", path: ""},
		{name: "dot", path: "."},
		{name: "dotdot", path: ".."},
		{name: "trailing slash", path: "subdir/"},
		{name: "nested dot", path: "subdir/."},
		{name: "nested dotdot", path: "subdir/.."},
	}
	for _, tc := range invalidCases {
		t.Run("create/"+tc.name, func(t *testing.T) {
			_, err := af.Create(tc.path, 0o644)
			assertPathError(t, err, "create", tc.path, fs.ErrInvalid)
		})
		t.Run("open/"+tc.name, func(t *testing.T) {
			_, err := af.Open(tc.path)
			assertPathError(t, err, "open", tc.path, fs.ErrInvalid)
		})
	}

	pathCases := []struct {
		name     string
		path     string
		wantErr  error
		unixOnly bool
	}{
		{name: "missing intermediate", path: "missing/out.txt", wantErr: fs.ErrNotExist},
		{name: "unix missing intermediate with dotdot", path: "missing/../out.txt", wantErr: fs.ErrNotExist, unixOnly: true},
		{name: "escape outside root", path: "../escape.txt"},
	}
	for _, tc := range pathCases {
		t.Run("create/"+tc.name, func(t *testing.T) {
			if tc.unixOnly && runtime.GOOS == "windows" {
				t.Skip("Windows os.Root lexically cleans missing/.. before opening")
			}
			_, err := af.Create(tc.path, 0o644)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Root.Create(%q) = %v, want %v", tc.path, err, tc.wantErr)
				}
				return
			}
			if err == nil {
				t.Fatalf("Root.Create(%q) succeeded, want error", tc.path)
			}
		})
		t.Run("open/"+tc.name, func(t *testing.T) {
			if tc.unixOnly && runtime.GOOS == "windows" {
				t.Skip("Windows os.Root lexically cleans missing/.. before opening")
			}
			_, err := af.Open(tc.path)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("Root.Open(%q) = %v, want %v", tc.path, err, tc.wantErr)
				}
				return
			}
			if err == nil {
				t.Fatalf("Root.Open(%q) succeeded, want error", tc.path)
			}
		})
	}
}

func TestRejectsSymlinks(t *testing.T) {
	dir := t.TempDir()
	realTarget := filepath.Join(dir, "real.txt")
	if err := os.WriteFile(realTarget, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(dir, "link.txt")
	if err := os.Symlink(realTarget, linkPath); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	dangling := filepath.Join(dir, "dangling.txt")
	if err := os.Symlink(filepath.Join(dir, "does-not-exist"), dangling); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		path string
	}{
		{name: "regular symlink", path: linkPath},
		{name: "dangling symlink", path: dangling},
	}
	for _, tc := range tests {
		t.Run("WriteFile/"+tc.name, func(t *testing.T) {
			err := WriteFile(tc.path, []byte("clobber"), 0o644)
			nr, ok := errors.AsType[*NotRegularError](err)
			if !ok || nr.Path != tc.path || nr.Mode.Type() != fs.ModeSymlink {
				t.Fatalf("WriteFile(%s) = %v, want *NotRegularError{Mode:symlink}", tc.name, err)
			}
			assertFileContent(t, realTarget, "keep")
		})
		t.Run("Open/"+tc.name, func(t *testing.T) {
			_, err := Open(tc.path)
			nr, ok := errors.AsType[*NotRegularError](err)
			if !ok || nr.Path != tc.path || nr.Mode.Type() != fs.ModeSymlink {
				t.Fatalf("Open(%s) = %v, want *NotRegularError{Mode:symlink}", tc.name, err)
			}
			assertFileContent(t, realTarget, "keep")
		})
	}
}

func TestOpenAndEdit(t *testing.T) {
	t.Run("edit in place, seek, truncate, stat, sync, commit", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "state.bin")
		if err := os.WriteFile(target, []byte("0123456789"), 0o644); err != nil {
			t.Fatal(err)
		}

		f, err := Open(target)
		if err != nil {
			t.Fatalf("Open error = %v", err)
		}
		defer func() { _ = f.Abort() }()

		// Cursor must start at offset 0 regardless of CoW vs io.Copy.
		pos, err := f.Seek(0, io.SeekCurrent)
		if err != nil || pos != 0 {
			t.Fatalf("initial Seek(0, SeekCurrent) = (%d, %v), want (0, nil)", pos, err)
		}

		head := make([]byte, 4)
		if _, err := io.ReadFull(f, head); err != nil {
			t.Fatalf("ReadFull error = %v", err)
		}
		if string(head) != "0123" {
			t.Fatalf("initial head = %q, want %q", head, "0123")
		}

		mid := make([]byte, 3)
		if _, err := f.ReadAt(mid, 5); err != nil {
			t.Fatalf("ReadAt error = %v", err)
		}
		if string(mid) != "567" {
			t.Fatalf("ReadAt(5) = %q, want %q", mid, "567")
		}

		if _, err := f.WriteAt([]byte("ABCD"), 2); err != nil {
			t.Fatalf("WriteAt error = %v", err)
		}
		if err := f.Truncate(8); err != nil {
			t.Fatalf("Truncate error = %v", err)
		}
		fi, err := f.Stat()
		if err != nil {
			t.Fatalf("Stat error = %v", err)
		}
		if fi.Size() != 8 {
			t.Fatalf("Stat().Size() = %d, want 8", fi.Size())
		}

		// Original file must remain unmodified until Commit.
		assertFileContent(t, target, "0123456789")

		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		var staged bytes.Buffer
		if _, err := f.WriteTo(&staged); err != nil {
			t.Fatalf("WriteTo error = %v", err)
		}
		if staged.String() != "01ABCD67" {
			t.Fatalf("WriteTo = %q, want %q", staged.String(), "01ABCD67")
		}

		if err := f.Sync(); err != nil {
			t.Fatalf("Sync error = %v", err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		assertFileContent(t, target, "01ABCD67")
		assertNoTempFiles(t, dir)
	})

	t.Run("open empty file and populate", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "empty.txt")
		if err := os.WriteFile(target, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := Open(target)
		if err != nil {
			t.Fatalf("Open(empty) error = %v", err)
		}
		defer func() { _ = f.Abort() }()

		if _, err := f.WriteString("filled"); err != nil {
			t.Fatal(err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		assertFileContent(t, target, "filled")
		assertNoTempFiles(t, dir)
	})

	t.Run("open read-only file, edit, and preserve read-only mode", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "ro-edit.txt")
		t.Cleanup(func() { _ = os.Chmod(target, 0o600) })

		if err := WriteFile(target, []byte("hello"), 0o444); err != nil {
			t.Fatal(err)
		}
		f, err := Open(target)
		if err != nil {
			t.Fatalf("Open(read-only) error = %v", err)
		}
		defer func() { _ = f.Abort() }()

		if _, err := f.Seek(0, io.SeekEnd); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString(" world"); err != nil {
			t.Fatal(err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		assertFileContent(t, target, "hello world")
		fi, err := os.Stat(target)
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm()&0o200 != 0 {
			t.Fatalf("expected preserved read-only mode, got %o", fi.Mode().Perm())
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("open abort leaves original untouched", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "untouched.txt")
		if err := os.WriteFile(target, []byte("original"), 0o644); err != nil {
			t.Fatal(err)
		}
		f, err := Open(target)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteAt([]byte("CORRUPT!"), 0); err != nil {
			t.Fatal(err)
		}
		if err := f.Abort(); err != nil {
			t.Fatalf("Abort error = %v", err)
		}
		assertFileContent(t, target, "original")
		assertNoTempFiles(t, dir)
	})

	t.Run("open in root nested file", func(t *testing.T) {
		dir := t.TempDir()
		nested := filepath.Join(dir, "sub")
		if err := os.Mkdir(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nested, "data.txt"), []byte("abc"), 0o644); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()

		f, err := InRoot(root).Open("sub/data.txt")
		if err != nil {
			t.Fatalf("Root.Open error = %v", err)
		}
		defer func() { _ = f.Abort() }()

		if _, err := f.WriteAt([]byte("Z"), 1); err != nil {
			t.Fatal(err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		assertFileContent(t, filepath.Join(nested, "data.txt"), "aZc")
		assertNoTempFiles(t, nested)
	})

	t.Run("open errors on missing file and directory", func(t *testing.T) {
		dir := t.TempDir()
		missing := filepath.Join(dir, "nope.txt")
		if _, err := Open(missing); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("Open(missing) = %v, want fs.ErrNotExist", err)
		}

		sub := filepath.Join(dir, "subdir")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := Open(sub)
		nr, ok := errors.AsType[*NotRegularError](err)
		if !ok || nr.Path != sub || !nr.Mode.IsDir() {
			t.Fatalf("Open(dir) = %v, want *NotRegularError{Path:%q, Mode:dir}", err, sub)
		}

		if _, err := Open(""); !errors.Is(err, fs.ErrInvalid) {
			t.Fatalf("Open(\"\") = %v, want fs.ErrInvalid", err)
		}
	})
}

func TestFileCopyBetweenAtomicFilesAndChown(t *testing.T) {
	dir := t.TempDir()

	src, err := Create(filepath.Join(dir, "src.txt"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = src.Abort() }()
	if _, err := src.WriteString("copied-between-files"); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}

	dst, err := Create(filepath.Join(dir, "dst.txt"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dst.Abort() }()

	if _, err := dst.ReadFrom(src); err != nil {
		t.Fatalf("dst.ReadFrom(src) error = %v", err)
	}
	if err := dst.Commit(); err != nil {
		t.Fatalf("dst.Commit error = %v", err)
	}
	assertFileContent(t, filepath.Join(dir, "dst.txt"), "copied-between-files")

	// Verify Chown delegates to *os.File (no-op -1,-1 on Unix; EWINDOWS on Windows).
	f, err := Create(filepath.Join(dir, "chown.txt"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Abort() }()
	err = f.Chown(-1, -1)
	if runtime.GOOS == "windows" {
		if err == nil {
			t.Fatal("Chown on Windows unexpectedly succeeded")
		}
	} else if err != nil {
		t.Fatalf("Chown(-1, -1) error = %v", err)
	}
}

func TestFileLifecycle(t *testing.T) {
	t.Run("root subdir commit and post-commit closed errors", func(t *testing.T) {
		dir := t.TempDir()
		nested := filepath.Join(dir, "nested")
		if err := os.Mkdir(nested, 0o755); err != nil {
			t.Fatal(err)
		}
		root, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = root.Close() }()
		af := InRoot(root)

		if err := af.WriteFile("nested/a.txt", []byte("alpha"), 0o644); err != nil {
			t.Fatalf("Root.WriteFile error = %v", err)
		}
		assertFileContent(t, filepath.Join(nested, "a.txt"), "alpha")

		f, err := af.Create("nested/b.txt", 0o644)
		if err != nil {
			t.Fatalf("Root.Create error = %v", err)
		}
		if n := countTempFiles(t, nested); n != 1 {
			t.Fatalf("temp file count before Commit = %d, want 1", n)
		}
		one := []byte("one-")
		if _, err := f.Write(one); err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("two-"); err != nil {
			t.Fatal(err)
		}
		if _, err := f.ReadFrom(bytes.NewReader([]byte("three"))); err != nil {
			t.Fatal(err)
		}
		if err := f.Commit(); err != nil {
			t.Fatalf("Commit error = %v", err)
		}
		if err := f.Abort(); err != nil {
			t.Fatalf("Abort after Commit error = %v", err)
		}

		assertClosedMethods(t, f, "nested/b.txt")
		assertFileContent(t, filepath.Join(nested, "b.txt"), "one-two-three")
		assertNoTempFiles(t, nested)
	})

	t.Run("commit failure cleans up temp file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "conflict")
		f, err := Create(target, 0o644)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.WriteString("data"); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(target, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := f.Commit(); err == nil {
			t.Fatal("Commit over newly created directory succeeded, want error")
		}
		if err := f.Abort(); err != nil {
			t.Fatalf("Abort after failed Commit = %v, want nil", err)
		}
		assertNoTempFiles(t, dir)
	})

	t.Run("explicit abort is idempotent and discards temp file", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "never.txt")
		f, err := Create(target, 0o444)
		if err != nil {
			t.Fatal(err)
		}
		if fi, err := f.Stat(); err != nil || fi.Mode().Perm()&0o200 != 0 {
			t.Fatalf("Stat() immediately after Create(0444) = (%v, %v), want read-only mode", fi, err)
		}
		if _, err := f.WriteString("discard"); err != nil {
			t.Fatal(err)
		}
		if err := f.Abort(); err != nil {
			t.Fatalf("Abort error = %v", err)
		}
		if err := f.Abort(); err != nil {
			t.Fatalf("second Abort error = %v", err)
		}
		assertClosedMethods(t, f, target)
		if _, err := os.Stat(target); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("aborted file exists: %v", err)
		}
		assertNoTempFiles(t, dir)
	})
}

func assertClosedMethods(t *testing.T, f *File, wantPath string) {
	t.Helper()
	buf := make([]byte, 4)

	cases := []struct {
		name string
		op   string
		call func() error
	}{
		{name: "Read", op: "read", call: func() error { _, err := f.Read(buf); return err }},
		{name: "ReadAt", op: "read", call: func() error { _, err := f.ReadAt(buf, 0); return err }},
		{name: "WriteTo", op: "read", call: func() error { _, err := f.WriteTo(io.Discard); return err }},
		{name: "Write", op: "write", call: func() error { _, err := f.Write(buf); return err }},
		{name: "WriteAt", op: "write", call: func() error { _, err := f.WriteAt(buf, 0); return err }},
		{name: "WriteString", op: "write", call: func() error { _, err := f.WriteString("x"); return err }},
		{name: "ReadFrom", op: "write", call: func() error { _, err := f.ReadFrom(strings.NewReader("x")); return err }},
		{name: "Seek", op: "seek", call: func() error { _, err := f.Seek(0, io.SeekStart); return err }},
		{name: "Truncate", op: "truncate", call: func() error { return f.Truncate(0) }},
		{name: "Stat", op: "stat", call: func() error { _, err := f.Stat(); return err }},
		{name: "Sync", op: "sync", call: f.Sync},
		{name: "Chmod", op: "chmod", call: func() error { return f.Chmod(0o644) }},
		{name: "Chown", op: "chown", call: func() error { return f.Chown(-1, -1) }},
		{name: "Commit", op: "commit", call: f.Commit},
	}

	for _, tc := range cases {
		t.Run("closed/"+tc.name, func(t *testing.T) {
			assertPathError(t, tc.call(), tc.op, wantPath, fs.ErrClosed)
		})
	}
}

func assertPathError(t *testing.T, err error, wantOp, wantPath string, wantTarget error) {
	t.Helper()
	pe, ok := errors.AsType[*os.PathError](err)
	if !ok {
		t.Fatalf("err = %T (%v), want *os.PathError", err, err)
	}
	if pe.Op != wantOp || pe.Path != wantPath {
		t.Fatalf("PathError = {Op:%q, Path:%q}, want {Op:%q, Path:%q}", pe.Op, pe.Path, wantOp, wantPath)
	}
	if !errors.Is(err, wantTarget) {
		t.Fatalf("errors.Is(%v, %v) = false, want true", err, wantTarget)
	}
}

func assertFileContent(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("content of %s = %q, want %q", path, got, want)
	}
}

func countTempFiles(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", dir, err)
	}
	count := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			count++
		}
	}
	return count
}

func assertNoTempFiles(t *testing.T, dir string) {
	t.Helper()
	if n := countTempFiles(t, dir); n != 0 {
		t.Fatalf("found %d leftover temp file(s) in %s", n, dir)
	}
}
