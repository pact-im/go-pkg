// Package planner orchestrates dependency upgrade planning inside an isolated
// hardlink-backed shadow workspace, producing an immutable Plan that can be
// inspected (plan) or atomically applied to disk (run).
package planner
