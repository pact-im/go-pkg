//go:build !linux

package atomicfile

import (
	"errors"
	"io/fs"
	"os"
)

func createAndCopySiblingTemp(root *os.Root, src *os.File, base, origName string, perm fs.FileMode) (*os.File, string, error) {
	dst, tmpName, err := createSiblingTemp(root, "open", base, origName, perm)
	if err != nil {
		return nil, "", err
	}
	if err := preservePerm(dst, perm); err != nil {
		return nil, "", errors.Join(err, dst.Close(), removeTemp(root, tmpName))
	}
	if err := copyAndRewind(dst, src); err != nil {
		return nil, "", errors.Join(err, dst.Close(), removeTemp(root, tmpName))
	}
	return dst, tmpName, nil
}
