// Package gitport runs host Git plumbing through trusted, hardened subprocesses.
//
// Boundary: platform. It imports the standard library, internal/core/l0,
// internal/core/l1 and internal/platform/hostexec, invokes no shell and reads
// no wall clock.
package gitport
