//go:build darwin

package atomicfile

import (
	"errors"
	"fmt"
	"testing"

	"golang.org/x/sys/unix"
)

func TestIsCloneFallbackError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "ErrUnsupported", err: errors.ErrUnsupported, want: true},
		{name: "ENOTSUP", err: unix.ENOTSUP, want: true},
		{name: "EOPNOTSUPP", err: unix.EOPNOTSUPP, want: true},
		{name: "wrapped EXDEV", err: fmt.Errorf("fclonefileat: %w", unix.EXDEV), want: true},
		{name: "EINVAL", err: unix.EINVAL, want: true},
		{name: "EPERM", err: unix.EPERM, want: true},
		{name: "EACCES", err: unix.EACCES, want: true},
		{name: "ENOSYS", err: unix.ENOSYS, want: true},
		{name: "ENOTTY", err: unix.ENOTTY, want: true},
		{name: "EIO must not fall back", err: unix.EIO, want: false},
		{name: "ENOSPC must not fall back", err: unix.ENOSPC, want: false},
		{name: "EDQUOT must not fall back", err: unix.EDQUOT, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := isCloneFallbackError(tc.err); got != tc.want {
				t.Fatalf("isCloneFallbackError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
