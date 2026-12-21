package vcs

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"

	"go.pact.im/x/atomicfile"
)

const (
	// FilePerm is the default file permission for regular files.
	FilePerm fs.FileMode = 0o644
	// ExecPerm is the default file permission for executable files.
	ExecPerm fs.FileMode = 0o755
	// DirPerm is the default directory permission.
	DirPerm fs.FileMode = 0o755
)

// CleanRelPath normalizes a repo-relative path to a clean slash-separated form
// without a leading "./".
func CleanRelPath(p string) string {
	return path.Clean(strings.TrimPrefix(filepath.ToSlash(p), "./"))
}

// CleanRelDir normalizes a repo-relative directory path, returning "" for the
// repository root ("." or "").
func CleanRelDir(dir string) string {
	d := CleanRelPath(dir)
	if d == "" || d == "." {
		return ""
	}
	return d
}

// DirPrefix returns a trailing-slash prefix for dir, or "" for the repo root.
func DirPrefix(dir string) string {
	if d := CleanRelDir(dir); d != "" {
		return d + "/"
	}
	return ""
}

// WriteRootFile atomically writes data to slashPath within root, creating
// parent directories as needed and preventing path traversal outside root.
func WriteRootFile(root *os.Root, slashPath string, data []byte) error {
	rel := CleanRelPath(slashPath)
	if dir := path.Dir(rel); dir != "." {
		if err := root.MkdirAll(dir, DirPerm); err != nil {
			return err
		}
	}
	return atomicfile.InRoot(root).WriteFile(rel, data, FilePerm)
}

// ExtractTar extracts regular files from a tar stream into destDir using
// os.Root to prevent path traversal. If stripPrefix is non-empty, that leading
// slash-terminated prefix is stripped from each entry name. ExtractTar always
// drains trailing padding from r so streaming producers do not block on pipes.
func ExtractTar(r io.Reader, destDir, stripPrefix string) (retErr error) {
	root, err := os.OpenRoot(destDir)
	if err != nil {
		_, _ = io.Copy(io.Discard, r)
		return fmt.Errorf("open export root %q: %w", destDir, err)
	}
	defer func() {
		retErr = errors.Join(retErr, root.Close())
	}()

	tr := tar.NewReader(r)
	var extractErr error
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			extractErr = fmt.Errorf("read tar archive: %w", err)
			break
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		name := filepath.ToSlash(hdr.Name)
		if stripPrefix != "" {
			var ok bool
			name, ok = strings.CutPrefix(name, stripPrefix)
			if !ok {
				continue
			}
		}
		clean := CleanRelPath(name)
		if clean == "" || clean == "." {
			continue
		}
		if dir := path.Dir(clean); dir != "." {
			if err := root.MkdirAll(dir, DirPerm); err != nil {
				extractErr = fmt.Errorf("mkdir %s: %w", dir, err)
				break
			}
		}
		f, err := root.OpenFile(clean, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, FilePerm)
		if err != nil {
			extractErr = fmt.Errorf("create %s: %w", clean, err)
			break
		}
		_, copyErr := io.Copy(f, tr)
		closeErr := f.Close()
		if err := errors.Join(copyErr, closeErr); err != nil {
			extractErr = fmt.Errorf("write %s: %w", clean, err)
			break
		}
	}
	_, _ = io.Copy(io.Discard, r)
	return extractErr
}

// RunCmd executes an external VCS command in dir with optional stdin and extra
// environment variables, returning stdout bytes or a stderr-enriched error.
func RunCmd(ctx context.Context, dir string, stdin []byte, extraEnv []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}
