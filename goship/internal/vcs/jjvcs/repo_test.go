package jjvcs_test

import (
	"context"
	"testing"

	"go.pact.im/x/goship/internal/vcs/vcstest"
)

func TestContract(t *testing.T) {
	vcstest.TestContract(t, vcstest.JJHarness())
}

func TestResolveNonCurrentBookmark(t *testing.T) {
	h := vcstest.JJHarness()
	vcstest.SkipIfShort(t)
	vcstest.RequireBinaries(t, h.Binaries...)

	fx := h.Setup(t, "workspace.txtar")
	fx.CreateBranch(t, "release-branch")

	rev, err := fx.VCS.ResolveRev(context.Background(), "release-branch")
	if err != nil {
		t.Fatalf("ResolveRev(release-branch): %v", err)
	}
	if rev.Ref != "release-branch" || rev.Label != "release-branch" {
		t.Fatalf("ResolveRev(release-branch) = %+v, want Ref/Label = release-branch", rev)
	}
}
