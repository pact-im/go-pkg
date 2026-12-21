// Command goupdate updates Go module dependencies across single modules and Go
// workspaces with isolated shadow planning, targeted API diffs, breaking-change
// policies, and verified tidy/sync convergence.
//
// # Commands
//
// Invoke goupdate as:
//
//	goupdate <command> [flags] [args...]
//
// Subcommands:
//
//   - plan: preview upgrades in an isolated hardlink-backed shadow workspace
//     without touching any real files (-format=text|json|html, -apidiff)
//   - run: compute a verified plan in a shadow workspace, atomically apply
//     planned go.mod/go.sum changes, optionally run tests (-test=none|work|all,
//     -test-short, -test-race), and write a report (-o report.html)
//   - sync: converge GOWORK=off go mod tidy and go work sync to a verified
//     fixed point, detecting oscillation cycles (-check for read-only CI check)
//   - help: show help for goupdate or a specific subcommand
//
// # Architecture
//
// Unlike tools that mutate go.mod files in place, goupdate stages a lightweight
// hardlink projection of the workspace in a temporary directory (copying only
// go.mod, go.sum, and go.work). Upgrade resolution, pre-filters, in-memory MVS
// reverse closure, tidy/sync convergence, targeted apidiff, and workspace
// compile checks all run inside the shadow workspace before a single file is
// written to disk.
//
// # Policies and breaking-change gates
//
// Pre-upgrade filters operate in memory on metadata returned by a batched
// go list -m -e -json ...@upgrade call:
//
//   - -include / -exclude (or positional globs): filter module paths
//   - Go version ceiling (enabled by default; disable with -allow-go-upgrade):
//     hold candidates requiring a newer Go version than the workspace go directive
//   - -cooldown: require a minimum release age before upgrading
//   - -bump=all|minor|patch: cap the allowed semver bump
//
// Post-upgrade gates (-breaking=allow|skip|fail, -break-on=compile|apidiff)
// compare the real and shadow workspaces:
//
//   - allow (default): apply upgrades and surface incompatible API changes
//   - fail: abort without touching disk when breaking changes occur
//   - skip: hold breaking modules and their MVS dependents via reverse closure
//     over cached .mod files, then re-plan in the shadow workspace
//
// # CI usage
//
// Scheduled dependency PR workflow example:
//
//	GOWORK="$PWD/go.work.example" go run ./goupdate run \
//	    -breaking=skip -break-on=compile -test-short -o report.html
package main
