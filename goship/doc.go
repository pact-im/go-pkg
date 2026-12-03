// Goship is a release tool for Go modules. It works with single-module
// repositories, multi-module monorepos, polyrepos, and mixed-VCS setups
// (Git, Jujutsu, Mercurial, and Fossil).
//
// Given a set of modules, goship computes their dependency layers, tags each
// layer in topological order, calculates canonical Go module checksums
// directly from tracked repository files without contacting a module proxy,
// and commits updated go.mod and go.sum files for downstream dependents.
//
// Releases never modify uncommitted working-tree files on failure, and nothing
// is pushed to a remote unless -push is passed.
//
// # Usage
//
//	goship <command> [flags] [args...]
//
// Commands:
//
//	plan   Preview release layers, commits, and tags without mutating repos
//	run    Execute a release locally (use -push to publish to remotes)
//	diff   Show exported Go API changes since each module’s latest tag
//	list   List modules, dependency layers, latest tags, and change status
//	graph  Render the module dependency graph (text, json, dot, mermaid)
//	help   Show help for goship or a specific subcommand
//
// Run "goship help <command>" for the full list of flags.
//
// Examples:
//
//	goship list                               # inspect modules and change status
//	goship diff                               # inspect exported API changes
//	goship plan -changed auto                 # infer bumps from API diffs
//	goship plan minor-rc                      # start a prerelease (-rc.1)
//	goship plan pre                           # increment prerelease (-rc.1 -> -rc.2)
//	goship plan release                       # graduate prerelease to final
//	goship plan patch traces=minor-rc         # patch with a per-module override
//	goship plan -dir ../lib -dir ../app auto  # ad-hoc multi-repo plan
//	goship run -push v0.1.0                   # execute locally and push
//
// # Versioning
//
// Plan and run take a version spec followed by optional module targets and
// overrides (selector=<spec>). A spec is either a canonical semantic version
// (v0.2.0, v1.2.3-rc.1) or a relative bump:
//
//	auto[-<pre>]     Infer bump from exported API changes
//	patch[-<pre>]    Increment patch (vX.Y.Z -> vX.Y.(Z+1))
//	minor[-<pre>]    Increment minor (vX.Y.Z -> vX.(Y+1).0)
//	major[-<pre>]    Increment major (vX.Y.Z -> v(X+1).0.0)
//	pre[-<pre>]      Advance an existing prerelease (v1.3.0-rc.1 -> v1.3.0-rc.2)
//	release          Graduate an existing prerelease (v1.3.0-rc.2 -> v1.3.0)
//
// Unnumbered prerelease labels default to ".1" (minor-rc -> v1.3.0-rc.1),
// while numbered labels are kept verbatim (minor-rc.0 -> v1.3.0-rc.0). Both
// pre and release require an existing prerelease tag.
//
// Under auto and -check (off, warn, error), API compatibility follows three
// tiers:
//
//   - Unreleased and v0.0.z: always patch (unreleased starts at v0.0.1);
//     no compatibility warnings.
//   - v0.y.z (y >= 1): breaking changes require minor; compatible additions
//     and internal changes bump patch (never auto-promoting to v1).
//   - v1+: breaking changes require major (with a /vN module path), compatible
//     additions require minor, and internal changes bump patch.
//
// Multi-major layouts follow Go’s module tagging rules: major-version
// subdirectories drop their trailing /vN directory from the tag prefix
// (v2/ -> v2.0.0, sub/v2/ -> sub/v2.0.0), tags are matched by each module’s
// major version, and unreleased /vN modules start at vN.0.0. Build metadata
// and +incompatible versions are rejected.
//
// # Multiple Repositories
//
// Just like go.mod and go.work, goship separates per-repository configuration
// (goship.json, committed in each repository) from multi-repository workspace
// composition (goship.work.json, kept locally in a parent workspace directory
// or passed via -config). Multi-repo releases can also be run ad-hoc by
// repeating -dir. Each repository’s own goship.json is the sole source of
// truth for that repository.
//
// Targets and overrides match by full module path (go.pact.im/x/traces),
// repo:dir (pact-go:.), unambiguous bare dir (traces), or repository name
// (go-pkg=patch).
//
// Excluded modules and repositories with "tag": false in their goship.json act
// as consumers: they are never tagged, but their non-locally-replaced
// dependencies on released modules are updated in a single commit per
// repository. When -push is set, repositories are pushed in dependency order.
//
// # Configuration
//
// Goship loads goship.work.json from -dir if present, or otherwise loads
// goship.json from the repository root (overridable via -config).
//
// Per-repository goship.json example:
//
//	{
//	  "workspace": { "work": { "file": "go.work.example" } },
//	  "check": "warn",
//	  "exclude": ["_tools", "**/tests", "**/_example"],
//	  "excludeVersions": ["v0.0.0-00010101000000-000000000000"]
//	}
//
// Multi-repository goship.work.json example (each listed directory uses its
// own goship.json, e.g. pact-go/goship.json setting "tag": false):
//
//	{
//	  "use": {
//	    "go-pkg": "./go-pkg",
//	    "pact-go": "./pact-go"
//	  }
//	}
//
// Workspace sources can be {"auto": {}}, {"work": {"file": "..."}},
// {"walk": {}}, or {"modules": {"dirs": [...]}} (CLI: -workspace). VCS
// backends can be {"auto": {}}, {"git": {...}}, {"jj": {...}}, {"hg": {...}},
// or {"fossil": {...}} (CLI: -vcs).
package main
