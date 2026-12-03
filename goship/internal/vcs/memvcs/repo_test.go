package memvcs_test

import (
	"testing"

	"go.pact.im/x/goship/internal/vcs/vcstest"
)

func TestContract(t *testing.T) {
	vcstest.TestContract(t, vcstest.MemHarness())
}
