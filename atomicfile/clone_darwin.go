//go:build darwin

package atomicfile

import (
	"crypto/rand"
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

func cloneSiblingTemp(root *os.Root, src *os.File, base, origName string, perm fs.FileMode) (*os.File, string, error) {
	dst, tmpName, ok, err := tryFclonefileat(root, src, base, origName, perm)
	if err != nil {
		return nil, "", err
	}
	if ok {
		return dst, tmpName, nil
	}
	return createAndCopySiblingTemp(root, src, base, origName, perm)
}

func tryFclonefileat(root *os.Root, src *os.File, base, origName string, perm fs.FileMode) (*os.File, string, bool, error) {
	df, err := root.Open(".")
	if err != nil {
		// Execute-only directories (-wx) cannot be opened for reading; fall back
		// to creating and copying a sibling temp file.
		return nil, "", false, nil
	}
	defer func() { _ = df.Close() }()

	tmpName, ok, err := fclonefileatTemp(df, src, base, origName)
	if err != nil || !ok {
		return nil, "", false, err
	}

	dst, err := openClonedTemp(root, tmpName, perm)
	if err != nil {
		_ = removeTemp(root, tmpName)
		return nil, "", false, nil
	}
	return dst, tmpName, true, nil
}

func fclonefileatTemp(df, src *os.File, base, origName string) (string, bool, error) {
	dirConn, err := df.SyscallConn()
	if err != nil {
		return "", false, nil
	}
	srcConn, err := src.SyscallConn()
	if err != nil {
		return "", false, nil
	}

	var suffix [8]byte
	for range maxTempCreateAttempts {
		_, _ = rand.Read(suffix[:])
		name := formatTempName(base, suffix)

		var cloneErr error
		var dirCtrlErr error
		srcCtrlErr := srcConn.Control(func(srcFd uintptr) {
			dirCtrlErr = dirConn.Control(func(dirFd uintptr) {
				for {
					cloneErr = unix.Fclonefileat(int(srcFd), int(dirFd), name, unix.CLONE_NOOWNERCOPY)
					if !errors.Is(cloneErr, unix.EINTR) {
						return
					}
				}
			})
		})
		if srcCtrlErr != nil || dirCtrlErr != nil {
			return "", false, nil
		}
		if cloneErr == nil {
			return name, true, nil
		}
		if errors.Is(cloneErr, unix.EEXIST) {
			continue
		}
		if isCloneFallbackError(cloneErr) {
			return "", false, nil
		}
		return "", false, &os.PathError{Op: "open", Path: origName, Err: cloneErr}
	}

	return "", false, &os.PathError{Op: "open", Path: origName, Err: fs.ErrExist}
}

func openClonedTemp(root *os.Root, tmpName string, targetPerm fs.FileMode) (*os.File, error) {
	dst, err := root.OpenFile(tmpName, os.O_RDWR, 0)
	if err == nil {
		return dst, nil
	}
	if !errors.Is(err, fs.ErrPermission) {
		return nil, err
	}
	// fclonefileat preserves the source file's mode without umask masking. If
	// the source lacked owner read/write bits (for example 0o444), add them
	// briefly to open O_RDWR and restore targetPerm on the open descriptor.
	if err := root.Chmod(tmpName, targetPerm|0o600); err != nil {
		return nil, err
	}
	dst, err = root.OpenFile(tmpName, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	if err := dst.Chmod(targetPerm); err != nil {
		return nil, errors.Join(err, dst.Close())
	}
	return dst, nil
}

// isCloneFallbackError reports whether err indicates that fclonefileat is not
// supported for the source/destination files or filesystem, so Open should fall
// back to copying the contents. Real storage failures such as EIO, ENOSPC, or
// EDQUOT are not masked.
func isCloneFallbackError(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) ||
		errors.Is(err, unix.ENOTSUP) ||
		errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.EINVAL) ||
		errors.Is(err, unix.EPERM) ||
		errors.Is(err, unix.EACCES) ||
		errors.Is(err, unix.ENOSYS) ||
		errors.Is(err, unix.ENOTTY)
}
