// Goship releases multi-module Go repositories by tagging modules in
// topological dependency layers and updating dependent go.mod and go.sum files
// locally.
//
// For each dependency layer, goship tags all independent modules, computes
// canonical Go module zip and go.mod checksums directly from tracked VCS files
// without contacting a module proxy, and batches dependent go.mod/go.sum
// updates into a single commit before tagging the next layer. Releases execute
// inside an isolated VCS workspace (a temporary git worktree, hg clone, fossil
// checkout, or jj workspace) and publish refs atomically. Nothing is pushed to
// a remote unless -push is passed.
//
// # Usage
//
//	goship <command> [flags] [args...]
//
// Commands:
//
//	plan   Preview layers, version transitions, commits, and tags without mutating the repo
//	run    Execute the release locally (pass -push to publish to remote)
//	diff   Show exported Go API changes since each module’s latest tag
//	list   Show modules, dependency layers, latest tags, and change status
//	graph  Render the layered dependency graph (text, json, dot, mermaid)
//
// Target versions may be an explicit semver (e.g. v0.2.0) or a semantic
// version bump (auto, patch, minor, major, pre, release, with optional -<pre>
// suffix such as minor-rc) computed from each module’s latest VCS tag, with
// optional per-module overrides (module=<spec>, e.g. traces=minor-rc or
// traces=v0.1.0). Passing auto selects the bump from apidiff changes: v0.0.z
// modules bump patch, v0.y.z (y >= 1) modules bump minor on breaking changes
// and patch otherwise, and v1+ modules follow SemVer (major/minor/patch). Pass
// -check=warn or -check=error (or set "check" in goship.json) to validate
// target versions against exported API changes. Unreleased modules start at
// v0.0.1 under auto/patch.
//
// # Examples
//
//	goship plan v0.0.25                  # explicit version for all modules
//	goship plan -changed auto            # infer bump per changed module via apidiff
//	goship plan patch                    # bump each module’s latest tag by patch
//	goship plan -changed -check=warn patch
//	goship plan minor-rc                 # minor bump with prerelease suffix (-rc.1)
//	goship plan pre                      # increment prerelease counter (-rc.1 -> -rc.2)
//	goship plan release                  # graduate prerelease to final release
//	goship plan patch traces=minor-rc    # patch bump with per-module override
//	goship diff                          # inspect exported API changes since latest tags
//	goship run -push v0.0.25             # execute release and push to remote
//
// # Configuration
//
// Goship automatically loads goship.json from the repository root if present
// (overridable via -config and CLI flags). Supported VCS backends are git, hg,
// fossil, and jj; workspace modules can be loaded from go.work, by walking
// tracked go.mod files, or from an explicit list of module directories.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"

	"go.pact.im/x/goship/internal/cli"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()

	if err := cli.Run(ctx, os.Args[1:], os.Stdout, os.Stderr); err != nil {
		if exitErr, ok := errors.AsType[cli.ExitError](err); ok {
			if exitErr.Err != nil {
				_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", exitErr.Err)
			}
			return exitErr.Code
		}
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}
