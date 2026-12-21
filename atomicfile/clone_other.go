//go:build !linux && !darwin

package atomicfile

import (
	"io/fs"
	"os"
)

func cloneSiblingTemp(root *os.Root, src *os.File, base, origName string, perm fs.FileMode) (*os.File, string, error) {
	return createAndCopySiblingTemp(root, src, base, origName, perm)
}
