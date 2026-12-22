// Package gitport runs host Git plumbing through trusted, hardened subprocesses.
//
// Boundary: platform. It imports hostexec and trustedbin, invokes no shell and reads no wall clock.
package gitport
