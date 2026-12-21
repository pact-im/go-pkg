// Package syncer drives GOWORK=off go mod tidy and go work sync to a verified
// fixed point while detecting oscillation cycles with exact file diffs.
//
// # Why layering, iteration, and cycle detection exist
//
// Three distinct mechanisms are combined here for three separate reasons:
//
//  1. Topological layering by local replace directives (fundamental, not a Go
//     bug). When module B contains a local replace targeting workspace module A
//     (for example, replace example.com/a => ../), running GOWORK=off go mod
//     tidy concurrently on A and B races on A/go.mod: B reads A/go.mod while A
//     rewrites it. Partitioning tidy into topological layers ensures A always
//     finishes before B starts.
//
//  2. Iterative tidy <-> work sync convergence (cmd/go design + Go <= 1.27
//     bugs). By design, go mod tidy operates on one module in isolation and
//     ignores go.work (https://go.dev/issue/50750), and there is no single
//     workspace-wide upgrade command (https://go.dev/issue/61397). Conversely,
//     go work sync pushes workspace MVS upgrades into individual go.mod files
//     without re-tidying those modules:
//     - Upgraded dependencies can change a module's pruned indirect require set
//     and go.sum entries, so GOWORK=off go mod tidy must re-run on modules
//     touched by go work sync (and on any module locally replacing them).
//     - In Go 1.27.x, go work sync also omits /go.mod checksums for upgraded
//     versions from go.sum (https://go.dev/issue/81127, fixed on Go master
//     for 1.28; see also https://go.dev/issue/63901).
//     - Re-tidying an upgraded module can introduce or raise an indirect
//     requirement that shifts the workspace MVS build list, requiring a
//     follow-up go work sync check.
//     In a bug-free toolchain, MVS versions are monotonically non-decreasing on
//     a finite graph, so this loop always converges in 1-2 rounds.
//
//  3. Oscillation cycle detection (defensive guard against cmd/go bugs).
//     Theoretically, a monotone MVS loop should never oscillate. In practice,
//     toolchain bugs can break monotonicity and make go work sync and
//     GOWORK=off go mod tidy ping-pong indefinitely (for example, Go 1.27.3's
//     order-dependent reuse of moduleLoader in workcmd/sync.go when multiple
//     use/replace-parent pairs coexist in go.work; see also related workspace
//     sync issues https://go.dev/issue/73655 and https://go.dev/issue/81139).
//     Recording SHA-256 digests of every post-tidy workspace snapshot detects
//     any period-k cycle immediately and reports the exact oscillating lines
//     instead of looping forever.
package syncer
