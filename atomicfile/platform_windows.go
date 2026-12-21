//go:build windows

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
)

func preservePerm(*os.File, fs.FileMode) error {
	return nil
}

func renameInRoot(root *os.Root, tmpName, base string) error {
	err := root.Rename(tmpName, base)
	if err == nil {
		return nil
	}
	// Go's os.Root.Rename sets FILE_RENAME_REPLACE_IF_EXISTS |
	// FILE_RENAME_POSIX_SEMANTICS without FILE_RENAME_IGNORE_READONLY_ATTRIBUTE,
	// so replacing an existing read-only regular file fails with permission denied.
	// Clear the read-only attribute only for regular files (never symlinks or
	// directories) and restore it if the retry still fails.
	if errors.Is(err, fs.ErrPermission) {
		fi, statErr := root.Lstat(base)
		if statErr == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o200 == 0 {
			origPerm := fi.Mode().Perm()
			if chErr := root.Chmod(base, origPerm|0o200); chErr != nil {
				return err
			}
			retryErr := root.Rename(tmpName, base)
			if retryErr != nil {
				_ = root.Chmod(base, origPerm)
				return retryErr
			}
			return nil
		}
	}
	return err
}
