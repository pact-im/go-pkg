package modsum

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"

	"go.pact.im/x/goship/internal/vcs"
)

// licenseFile is the repository-root license filename that Go’s module zip
// builder copies into submodules that do not contain one of their own.
// See https://go.googlesource.com/go/+/refs/tags/go1.20.4/src/cmd/go/internal/modfetch/coderepo.go#1118
// and https://cs.opensource.google/go/x/mod/+/refs/tags/v0.42.0:zip/zip.go;l=712.
const licenseFile = "LICENSE"

// Checksums holds the canonical Go module zip and go.mod h1 checksums for a
// single module version.
type Checksums struct {
	Module  string
	Version string
	ZipHash string
	ModHash string
}

type fsZipFile struct {
	zipPath string
	fsys    fs.FS
	fsPath  string
}

func (f fsZipFile) Path() string                 { return f.zipPath }
func (f fsZipFile) Lstat() (fs.FileInfo, error)  { return fs.Stat(f.fsys, f.fsPath) }
func (f fsZipFile) Open() (io.ReadCloser, error) { return f.fsys.Open(f.fsPath) }

// ComputeFS builds the canonical Go module zip for (modPath, ver) entirely in
// memory from fsys and computes both h1: checksums without touching disk or
// contacting any Go module proxy.
func ComputeFS(fsys fs.FS, modDir, modPath, ver string, tracked []vcs.FileEntry) (Checksums, error) {
	modDir = path.Clean(strings.TrimPrefix(filepath.ToSlash(modDir), "./"))
	prefix := ""
	if modDir != "." {
		prefix = modDir + "/"
	}

	nestedSubmods := make(map[string]bool)
	for _, entry := range tracked {
		rel, ok := trimModulePrefix(entry.Path, prefix)
		if ok && path.Base(rel) == "go.mod" && rel != "go.mod" {
			nestedSubmods[path.Dir(rel)] = true
		}
	}

	var files []modzip.File
	haveLicense := false
	hasRootLicense := false
	for _, entry := range tracked {
		cleanPath := path.Clean(strings.TrimPrefix(entry.Path, "./"))
		if cleanPath == licenseFile {
			hasRootLicense = true
		}
		rel, ok := trimModulePrefix(cleanPath, prefix)
		if !ok || isInsideNestedSubmod(rel, nestedSubmods) {
			continue
		}
		// Skip non-regular files (e.g. symlinks), matching x/mod/zip.CreateFromVCS.
		if info, err := fs.Stat(fsys, cleanPath); err == nil && !info.Mode().IsRegular() {
			continue
		}
		if entry.Mode&fs.ModeSymlink != 0 {
			continue
		}
		if rel == licenseFile {
			haveLicense = true
		}
		files = append(files, fsZipFile{
			zipPath: rel,
			fsys:    fsys,
			fsPath:  cleanPath,
		})
	}
	// When a submodule has no LICENSE of its own, copy the repository root’s
	// LICENSE into the module zip so checksums match cmd/go and x/mod/zip.
	if modDir != "." && !haveLicense && hasRootLicense {
		files = append(files, fsZipFile{
			zipPath: licenseFile,
			fsys:    fsys,
			fsPath:  licenseFile,
		})
	}
	if len(files) == 0 {
		return Checksums{}, fmt.Errorf("no tracked files found for module %s in %q", modPath, modDir)
	}

	var zipBuf bytes.Buffer
	mv := module.Version{Path: modPath, Version: ver}
	if err := modzip.Create(&zipBuf, mv, files); err != nil {
		return Checksums{}, fmt.Errorf("create module zip for %s@%s: %w", modPath, ver, err)
	}

	zipHash, err := hashZipBytes(zipBuf.Bytes())
	if err != nil {
		return Checksums{}, fmt.Errorf("hash module zip for %s@%s: %w", modPath, ver, err)
	}

	goModFSPath := path.Join(modDir, "go.mod")
	modHash, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		return fsys.Open(goModFSPath)
	})
	if err != nil {
		return Checksums{}, fmt.Errorf("hash go.mod for %s@%s: %w", modPath, ver, err)
	}

	return Checksums{
		Module:  modPath,
		Version: ver,
		ZipHash: zipHash,
		ModHash: modHash,
	}, nil
}

// Compute is a convenience wrapper around ComputeFS backed by os.DirFS(rootDir).
func Compute(rootDir, modDir, modPath, ver string, tracked []vcs.FileEntry) (Checksums, error) {
	return ComputeFS(os.DirFS(rootDir), modDir, modPath, ver, tracked)
}

func hashZipBytes(data []byte) (string, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(r.File))
	byName := make(map[string]*zip.File, len(r.File))
	for _, f := range r.File {
		names = append(names, f.Name)
		byName[f.Name] = f
	}
	return dirhash.Hash1(names, func(name string) (io.ReadCloser, error) {
		f, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("zip entry %q not found", name)
		}
		return f.Open()
	})
}

func trimModulePrefix(entryPath, prefix string) (string, bool) {
	if prefix == "" {
		return entryPath, true
	}
	if !strings.HasPrefix(entryPath, prefix) {
		return "", false
	}
	return strings.TrimPrefix(entryPath, prefix), true
}

func isInsideNestedSubmod(rel string, nested map[string]bool) bool {
	if len(nested) == 0 {
		return false
	}
	for dir := path.Dir(rel); dir != "." && dir != ""; dir = path.Dir(dir) {
		if nested[dir] {
			return true
		}
	}
	return false
}
