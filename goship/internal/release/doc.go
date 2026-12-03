// Package release plans and executes layered Go module releases across 1..N
// VCS repositories.
//
// Planning and inspection (InspectSnapshot, PlanFromSnapshot) are pure
// functions over an immutable Snapshot, producing a flat ordered Plan of
// concrete Operations (commit, tag). All VCS I/O is isolated in
// CollectSnapshot and two-phase Execute.
package release
