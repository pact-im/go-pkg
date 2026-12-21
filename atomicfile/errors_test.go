package atomicfile

import (
	"errors"
	"io/fs"
	"os"
	"testing"
)

func TestErrorTypes(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantText   string
		wantIs     []error
		wantNotIs  []error
		wantUnwrap error
	}{
		{
			name:     "NotRegularError directory",
			err:      &NotRegularError{Path: "/tmp/sub", Mode: fs.ModeDir | 0o755},
			wantText: "atomicfile: /tmp/sub: not a regular file (directory)",
		},
		{
			name:     "NotRegularError symlink",
			err:      &NotRegularError{Path: "link.txt", Mode: fs.ModeSymlink | 0o777},
			wantText: "atomicfile: link.txt: not a regular file (symbolic link)",
		},
		{
			name:     "NotRegularError empty path",
			err:      &NotRegularError{Mode: fs.ModeNamedPipe},
			wantText: "atomicfile: not a regular file (named pipe)",
		},
		{
			name:     "NotRegularError nil",
			err:      (*NotRegularError)(nil),
			wantText: "atomicfile: not a regular file",
		},
		{
			name:       "invalidPathError",
			err:        invalidPathError("create", ".."),
			wantText:   "create ..: invalid argument",
			wantIs:     []error{fs.ErrInvalid, os.ErrInvalid},
			wantNotIs:  []error{fs.ErrNotExist},
			wantUnwrap: fs.ErrInvalid,
		},
		{
			name:       "closedError",
			err:        closedError("write", "out.txt"),
			wantText:   "write out.txt: file already closed",
			wantIs:     []error{fs.ErrClosed, os.ErrClosed},
			wantUnwrap: fs.ErrClosed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.err.Error(); got != tc.wantText {
				t.Errorf("Error() = %q, want %q", got, tc.wantText)
			}
			for _, target := range tc.wantIs {
				if !errors.Is(tc.err, target) {
					t.Errorf("errors.Is(%v, %v) = false, want true", tc.err, target)
				}
			}
			for _, target := range tc.wantNotIs {
				if errors.Is(tc.err, target) {
					t.Errorf("errors.Is(%v, %v) = true, want false", tc.err, target)
				}
			}
			if tc.wantUnwrap != nil {
				if got := errors.Unwrap(tc.err); got != tc.wantUnwrap {
					t.Errorf("Unwrap() = %v, want %v", got, tc.wantUnwrap)
				}
			}
		})
	}
}

func TestFileModeKind(t *testing.T) {
	tests := []struct {
		mode fs.FileMode
		want string
	}{
		{fs.ModeDir, "directory"},
		{fs.ModeSymlink, "symbolic link"},
		{fs.ModeNamedPipe, "named pipe"},
		{fs.ModeSocket, "socket"},
		{fs.ModeDevice, "device"},
		{fs.ModeDevice | fs.ModeCharDevice, "character device"},
		{fs.ModeIrregular, "irregular file"},
	}
	for _, tc := range tests {
		t.Run(tc.want, func(t *testing.T) {
			if got := fileModeKind(tc.mode); got != tc.want {
				t.Fatalf("fileModeKind(%v) = %q, want %q", tc.mode, got, tc.want)
			}
		})
	}
}
