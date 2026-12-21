package atomicfile

import (
	"io/fs"
	"os"
)

// NotRegularError is returned when the target path already exists and is not a
// regular file (for example, a directory or symbolic link).
type NotRegularError struct {
	Path string
	Mode fs.FileMode
}

// Error implements the [error] interface.
func (e *NotRegularError) Error() string {
	const msg = "atomicfile: not a regular file"
	if e == nil {
		return msg
	}
	kind := fileModeKind(e.Mode)
	if e.Path == "" {
		return msg + " (" + kind + ")"
	}
	return "atomicfile: " + e.Path + ": not a regular file (" + kind + ")"
}

func invalidPathError(op, path string) error {
	return &os.PathError{Op: op, Path: path, Err: fs.ErrInvalid}
}

func closedError(op, path string) error {
	return &os.PathError{Op: op, Path: path, Err: fs.ErrClosed}
}

func fileModeKind(mode fs.FileMode) string {
	switch mode.Type() {
	case fs.ModeDir:
		return "directory"
	case fs.ModeSymlink:
		return "symbolic link"
	case fs.ModeNamedPipe:
		return "named pipe"
	case fs.ModeSocket:
		return "socket"
	case fs.ModeDevice:
		return "device"
	case fs.ModeDevice | fs.ModeCharDevice:
		return "character device"
	case fs.ModeIrregular:
		return "irregular file"
	default:
		return mode.Type().String()
	}
}
