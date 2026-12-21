// Command goupdate updates Go module dependencies across single modules and Go
// workspaces with isolated preflight planning, targeted API diffs,
// breaking-change policies, and verified tidy/sync convergence.
//
// # Commands
//
// Invoke goupdate as:
//
//	goupdate <command> [flags] [args...]
//
// Subcommands:
//
//   - plan: preview upgrades without modifying any workspace files
//     (-format=text|json|html, -apidiff)
//   - run: compute a verified upgrade plan, atomically apply go.mod and go.sum
//     changes, optionally run tests (-test=none|work|all, -test-short,
//     -test-race), and write a report (-o report.html)
//   - sync: converge GOWORK=off go mod tidy and go work sync to a verified
//     fixed point, detecting oscillation cycles (-check for read-only CI check)
//   - help: show help for goupdate or a specific subcommand
//
// # Staging model
//
// goupdate validates upgrades, policy checks, tidy/sync convergence, API diffs,
// and workspace compilation in an isolated temporary copy of the workspace
// before modifying any file on disk.
//
// # Policies and breaking-change gates
//
// Pre-upgrade filters:
//
//   - -include / -exclude (or positional globs): filter module paths
//   - Go version ceiling (enabled by default; disable with -allow-go-upgrade):
//     hold candidates requiring a newer Go version than the requiring workspace
//     modules' go directives
//   - -cooldown: require a minimum release age before upgrading
//   - -bump=all|minor|patch: cap the allowed semver bump
//
// Post-upgrade gates (-breaking=allow|skip|fail, -break-on=compile|apidiff):
//
//   - allow (default): apply upgrades and report incompatible API changes
//   - fail: abort without modifying disk when breaking changes occur
//   - skip: hold breaking modules and their dependents, then re-plan
//
// # CI usage
//
// Scheduled dependency PR workflow example:
//
//	GOWORK="$PWD/go.work.example" go run ./goupdate run \
//	    -breaking=skip -break-on=compile -test-short -o report.html
package main
