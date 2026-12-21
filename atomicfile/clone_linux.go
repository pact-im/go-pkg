//go:build linux

package atomicfile

import (
	"errors"
	"io/fs"
	"os"

	"golang.org/x/sys/unix"
)

func cloneSiblingTemp(root *os.Root, src *os.File, base, origName string, perm fs.FileMode) (*os.File, string, error) {
	dst, tmpName, err := createSiblingTemp(root, "open", base, origName, perm)
	if err != nil {
		return nil, "", err
	}

	if err := preservePerm(dst, perm); err != nil {
		return nil, "", errors.Join(err, dst.Close(), removeTemp(root, tmpName))
	}

	err = ioctlFileClone(dst, src)
	if err == nil {
		return dst, tmpName, nil
	}
	if !isCloneFallbackError(err) {
		return nil, "", errors.Join(err, dst.Close(), removeTemp(root, tmpName))
	}

	if err := copyAndRewind(dst, src); err != nil {
		return nil, "", errors.Join(err, dst.Close(), removeTemp(root, tmpName))
	}
	return dst, tmpName, nil
}

func ioctlFileClone(dst, src *os.File) error {
	dstConn, err := dst.SyscallConn()
	if err != nil {
		return err
	}
	srcConn, err := src.SyscallConn()
	if err != nil {
		return err
	}

	var cloneErr error
	var srcCtrlErr error
	dstCtrlErr := dstConn.Control(func(dstFd uintptr) {
		srcCtrlErr = srcConn.Control(func(srcFd uintptr) {
			for {
				cloneErr = unix.IoctlFileClone(int(dstFd), int(srcFd))
				if !errors.Is(cloneErr, unix.EINTR) {
					return
				}
			}
		})
	})
	if dstCtrlErr != nil {
		return dstCtrlErr
	}
	if srcCtrlErr != nil {
		return srcCtrlErr
	}
	return cloneErr
}

// isCloneFallbackError reports whether err indicates that FICLONE is not
// supported for the source/destination files or filesystem, so Open should fall
// back to copying the contents. Real storage failures such as EIO, ENOSPC, or
// EDQUOT are not masked.
func isCloneFallbackError(err error) bool {
	return errors.Is(err, errors.ErrUnsupported) ||
		errors.Is(err, unix.EOPNOTSUPP) ||
		errors.Is(err, unix.EXDEV) ||
		errors.Is(err, unix.EINVAL) ||
		errors.Is(err, unix.EPERM) ||
		errors.Is(err, unix.EACCES) ||
		errors.Is(err, unix.ENOSYS) ||
		errors.Is(err, unix.ENOTTY) ||
		errors.Is(err, unix.ETXTBSY)
}
