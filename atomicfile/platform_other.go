//go:build !windows

package atomicfile

import (
	"io/fs"
	"os"
)

// preservePerm explicitly applies an existing file's mode to the staging file
// so a tighter process umask does not narrow preserved permissions.
func preservePerm(f *os.File, perm fs.FileMode) error {
	return f.Chmod(perm)
}

func renameInRoot(root *os.Root, tmpName, base string) error {
	return root.Rename(tmpName, base)
}
