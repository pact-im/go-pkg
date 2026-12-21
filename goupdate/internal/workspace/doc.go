// Package workspace discovers Go modules and workspaces, parses go.mod and
// go.work files in memory, builds hardlink-backed shadow workspaces for
// isolated planning, and applies planned file changes atomically.
package workspace
