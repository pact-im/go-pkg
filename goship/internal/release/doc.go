// Package release plans and executes layered multi-module Go releases.
//
// Planning and inspection (InspectSnapshot, PlanFromSnapshot) are pure
// functions over an immutable Snapshot. All VCS I/O is isolated in
// CollectSnapshot and Execute.
package release
