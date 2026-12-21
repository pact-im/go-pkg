package atomicfile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"
)

const (
	maxTempCreateAttempts = 100
	maxTempBasePrefix     = 64
)

// WriteFile atomically writes data to name. The parent directory must already
// exist.
func WriteFile(name string, data []byte, perm fs.FileMode) error {
	f, err := Create(name, perm)
	if err != nil {
		return err
	}
	return writeAndCommit(f, data)
}

// Create creates a pending empty [File] targeting name. The parent directory of
// name must already exist.
func Create(name string, perm fs.FileMode) (*File, error) {
	root, base, err := pinPath("create", name)
	if err != nil {
		return nil, err
	}
	return createInPinnedRoot(root, base, name, perm, true)
}

// Open opens an existing regular file into a pending [File] initialized with
// its current contents and positioned at offset 0.
func Open(name string) (*File, error) {
	root, base, err := pinPath("open", name)
	if err != nil {
		return nil, err
	}
	return openInPinnedRoot(root, base, name, true)
}

// Root confines atomic file operations to an [*os.Root]. It mirrors the
// top-level [WriteFile], [Create], and [Open] functions without taking
// ownership of the underlying [*os.Root]; callers remain responsible for
// closing the [*os.Root].
type Root struct {
	root *os.Root
}

// InRoot returns a [Root] backed by root. Passing a nil root is invalid and
// causes subsequent operations to panic like methods on a nil [*os.Root].
func InRoot(root *os.Root) Root {
	return Root{root: root}
}

// WriteFile atomically writes data to name within r. Parent directories of name
// within r must already exist.
func (r Root) WriteFile(name string, data []byte, perm fs.FileMode) error {
	f, err := r.Create(name, perm)
	if err != nil {
		return err
	}
	return writeAndCommit(f, data)
}

// Create creates a pending empty [File] targeting name within r. Parent
// directories of name within r must already exist.
func (r Root) Create(name string, perm fs.FileMode) (*File, error) {
	parentRoot, base, ownsRoot, err := pinInRoot(r.root, "create", name)
	if err != nil {
		return nil, err
	}
	return createInPinnedRoot(parentRoot, base, name, perm, ownsRoot)
}

// Open opens an existing regular file within r into a pending [File]
// initialized with its current contents and positioned at offset 0.
func (r Root) Open(name string) (*File, error) {
	parentRoot, base, ownsRoot, err := pinInRoot(r.root, "open", name)
	if err != nil {
		return nil, err
	}
	return openInPinnedRoot(parentRoot, base, name, ownsRoot)
}

func writeAndCommit(f *File, data []byte) (retErr error) {
	defer func() {
		retErr = errors.Join(retErr, f.Abort())
	}()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Commit()
}

// File represents a pending atomic file change that replaces its destination
// path when [File.Commit] succeeds.
//
// File intentionally does not implement [io.Closer] so closing it cannot
// implicitly commit partial writes. Callers should defer [File.Abort]
// immediately after creation and call [File.Commit] once all changes succeed.
// After [File.Commit] or [File.Abort], subsequent I/O, metadata, and commit
// calls return an [*os.PathError] wrapping [fs.ErrClosed] (which also matches
// [os.ErrClosed]).
//
// File is not safe for concurrent use by multiple goroutines. Callers that
// perform parallel positional I/O (such as [File.ReadAt] or [File.WriteAt])
// must synchronize goroutines before calling [File.Commit] or [File.Abort].
type File struct {
	root     *os.Root // pinned parent directory of base
	ownsRoot bool
	file     *os.File
	origName string
	base     string
	tmpName  string
	done     bool
}

func splitName(op, name string) (dir, base string, err error) {
	if name == "" {
		return "", "", invalidPathError(op, name)
	}
	dir, base = filepath.Split(name)
	if base == "" || base == "." || base == ".." {
		return "", "", invalidPathError(op, name)
	}
	return dir, base, nil
}

func pinPath(op, name string) (*os.Root, string, error) {
	dir, base, err := splitName(op, name)
	if err != nil {
		return nil, "", err
	}
	if dir == "" {
		dir = "."
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", err
	}
	return root, base, nil
}

func pinInRoot(root *os.Root, op, name string) (parentRoot *os.Root, base string, ownsRoot bool, err error) {
	dir, base, err := splitName(op, name)
	if err != nil {
		return nil, "", false, err
	}
	if dir == "" {
		return root, base, false, nil
	}
	// Pin the target's parent directory via root.OpenRoot so os.Root handles
	// symlinks and ".." consistently and subsequent operations stay anchored to
	// the resolved directory descriptor.
	parentRoot, err = root.OpenRoot(dir)
	if err != nil {
		return nil, "", false, err
	}
	return parentRoot, base, true, nil
}

func createInPinnedRoot(root *os.Root, base, origName string, perm fs.FileMode, ownsRoot bool) (_ *File, retErr error) {
	defer func() {
		if retErr != nil && ownsRoot {
			retErr = errors.Join(retErr, root.Close())
		}
	}()

	targetPerm := perm.Perm()
	existed := false
	if fi, err := root.Lstat(base); err == nil {
		if !fi.Mode().IsRegular() {
			return nil, &NotRegularError{Path: origName, Mode: fi.Mode()}
		}
		targetPerm = fi.Mode().Perm()
		existed = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	file, tmpName, err := createSiblingTemp(root, "create", base, origName, targetPerm)
	if err != nil {
		return nil, err
	}
	if existed {
		if err := preservePerm(file, targetPerm); err != nil {
			return nil, errors.Join(err, file.Close(), removeTemp(root, tmpName))
		}
	}

	return &File{
		root:     root,
		ownsRoot: ownsRoot,
		file:     file,
		origName: origName,
		base:     base,
		tmpName:  tmpName,
	}, nil
}

func openInPinnedRoot(root *os.Root, base, origName string, ownsRoot bool) (_ *File, retErr error) {
	defer func() {
		if retErr != nil && ownsRoot {
			retErr = errors.Join(retErr, root.Close())
		}
	}()

	// Lstat before Open so symlinks inside root are rejected rather than
	// followed and special files such as FIFOs cannot block Open.
	fi, err := root.Lstat(base)
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, &NotRegularError{Path: origName, Mode: fi.Mode()}
	}
	src, err := root.Open(base)
	if err != nil {
		return nil, err
	}
	defer func() { _ = src.Close() }()

	file, tmpName, err := cloneSiblingTemp(root, src, base, origName, fi.Mode().Perm())
	if err != nil {
		return nil, err
	}

	return &File{
		root:     root,
		ownsRoot: ownsRoot,
		file:     file,
		origName: origName,
		base:     base,
		tmpName:  tmpName,
	}, nil
}

// Methods on File intentionally mirror the regular-file I/O and metadata
// methods of *os.File (Read, ReadAt, WriteTo, Write, WriteAt, WriteString,
// ReadFrom, Seek, Truncate, Stat, Sync, Chmod, Chown).
//
// Other *os.File methods are deliberately omitted:
//   - Close: replaced by explicit Commit and Abort so deferring Close cannot
//     implicitly publish partial writes.
//   - Name: the staging file path is an internal implementation detail owned by
//     File and must not be manipulated directly.
//   - Fd and SyscallConn: exposing the raw descriptor would let callers bypass
//     File lifecycle ownership and Windows close-before-rename.
//   - Chdir, Readdir, Readdirnames, ReadDir: directory-only operations;
//     atomicfile operates exclusively on regular files.
//   - SetDeadline, SetReadDeadline, SetWriteDeadline: regular files do not use
//     Go's runtime netpoller (POSIX O_NONBLOCK/epoll do not apply to regular
//     files, and Go does not use io_uring or overlapped I/O for regular
//     *os.File), so those methods always return os.ErrNoDeadline on every
//     platform.

// Read reads up to len(p) bytes from the pending file.
func (f *File) Read(p []byte) (int, error) {
	if f.done {
		return 0, closedError("read", f.origName)
	}
	return f.file.Read(p)
}

// ReadAt reads len(p) bytes from the pending file starting at byte offset off.
func (f *File) ReadAt(p []byte, off int64) (int, error) {
	if f.done {
		return 0, closedError("read", f.origName)
	}
	return f.file.ReadAt(p, off)
}

// WriteTo implements [io.WriterTo].
func (f *File) WriteTo(w io.Writer) (int64, error) {
	if f.done {
		return 0, closedError("read", f.origName)
	}
	return f.file.WriteTo(w)
}

// Write writes len(p) bytes to the pending file.
func (f *File) Write(p []byte) (int, error) {
	if f.done {
		return 0, closedError("write", f.origName)
	}
	return f.file.Write(p)
}

// WriteAt writes len(p) bytes to the pending file starting at byte offset off.
func (f *File) WriteAt(p []byte, off int64) (int, error) {
	if f.done {
		return 0, closedError("write", f.origName)
	}
	return f.file.WriteAt(p, off)
}

// WriteString writes string s to the pending file.
func (f *File) WriteString(s string) (int, error) {
	if f.done {
		return 0, closedError("write", f.origName)
	}
	return f.file.WriteString(s)
}

// ReadFrom implements [io.ReaderFrom].
func (f *File) ReadFrom(r io.Reader) (int64, error) {
	if f.done {
		return 0, closedError("write", f.origName)
	}
	if sf, ok := r.(*File); ok && sf != nil && !sf.done {
		r = sf.file
	}
	return f.file.ReadFrom(r)
}

// Seek sets the offset for the next Read or Write on the pending file.
func (f *File) Seek(offset int64, whence int) (int64, error) {
	if f.done {
		return 0, closedError("seek", f.origName)
	}
	return f.file.Seek(offset, whence)
}

// Truncate changes the size of the pending file. It does not change the I/O
// offset.
func (f *File) Truncate(size int64) error {
	if f.done {
		return closedError("truncate", f.origName)
	}
	return f.file.Truncate(size)
}

// Stat returns the [fs.FileInfo] structure describing the pending file.
func (f *File) Stat() (fs.FileInfo, error) {
	if f.done {
		return nil, closedError("stat", f.origName)
	}
	return f.file.Stat()
}

// Sync flushes the current contents of the pending file to stable storage,
// like [os.File.Sync].
func (f *File) Sync() error {
	if f.done {
		return closedError("sync", f.origName)
	}
	return f.file.Sync()
}

// Chmod changes the mode of the pending file.
func (f *File) Chmod(mode fs.FileMode) error {
	if f.done {
		return closedError("chmod", f.origName)
	}
	return f.file.Chmod(mode)
}

// Chown changes the numeric uid and gid of the pending file.
func (f *File) Chown(uid, gid int) error {
	if f.done {
		return closedError("chown", f.origName)
	}
	return f.file.Chown(uid, gid)
}

// Commit closes the pending file and atomically replaces the target path
// without syncing the file or its parent directory.
//
// If Commit fails, the staged file is removed and the target path is left
// unchanged. After Commit returns, subsequent calls to [File.Abort] are
// no-ops.
func (f *File) Commit() (retErr error) {
	if f.done {
		return closedError("commit", f.origName)
	}
	f.done = true

	renamed := false
	defer func() {
		if !renamed {
			retErr = errors.Join(retErr, removeTemp(f.root, f.tmpName))
		}
		if f.ownsRoot {
			retErr = errors.Join(retErr, f.root.Close())
		}
	}()

	// Close before Rename so open handles do not block replacing the
	// destination on Windows.
	if err := f.file.Close(); err != nil {
		return err
	}
	if err := renameInRoot(f.root, f.tmpName, f.base); err != nil {
		return err
	}
	renamed = true
	return nil
}

// Abort discards an uncommitted change, removing any staged temporary file.
// Abort is idempotent and safe to defer even when [File.Commit] succeeds.
func (f *File) Abort() error {
	if f.done {
		return nil
	}
	f.done = true

	closeErr := f.file.Close()
	rmErr := removeTemp(f.root, f.tmpName)
	var rootErr error
	if f.ownsRoot {
		rootErr = f.root.Close()
	}
	return errors.Join(closeErr, rmErr, rootErr)
}

func removeTemp(root *os.Root, tmpName string) error {
	err := root.Remove(tmpName)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// createSiblingTemp creates an exclusive hidden temporary file in root so it
// resides on the same filesystem as base (required for atomic rename) and
// avoids clobbering existing files or following symlinks via O_CREATE|O_EXCL.
func createSiblingTemp(root *os.Root, op, base, origName string, perm fs.FileMode) (*os.File, string, error) {
	var suffix [8]byte
	for range maxTempCreateAttempts {
		_, _ = rand.Read(suffix[:])
		name := formatTempName(base, suffix)
		f, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR, perm)
		if err == nil {
			return f, name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, "", err
		}
	}
	return nil, "", &os.PathError{Op: op, Path: origName, Err: fs.ErrExist}
}

// copyAndRewind copies all data from src into dst (leveraging os.File.ReadFrom
// zero-copy paths such as copy_file_range on Linux and FreeBSD) and resets dst's
// offset to 0 so Open always starts at the beginning of the file regardless of
// whether CoW cloning or copying was used.
func copyAndRewind(dst, src *os.File) error {
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	_, err := dst.Seek(0, io.SeekStart)
	return err
}

// formatTempName caps the base prefix to maxTempBasePrefix UTF-8 bytes so the
// generated filename stays well under NAME_MAX (255 bytes) even for long names.
func formatTempName(base string, suffix [8]byte) string {
	return "." + truncateUTF8(base, maxTempBasePrefix) + "." + hex.EncodeToString(suffix[:]) + ".tmp"
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := 0
	for n < len(s) {
		_, size := utf8.DecodeRuneInString(s[n:])
		if n+size > maxBytes {
			break
		}
		n += size
	}
	return s[:n]
}
