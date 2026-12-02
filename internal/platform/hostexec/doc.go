// Package hostexec runs allowlisted host subprocesses with explicit env, bounded output, and PGID teardown.
//
// Boundary: platform. It implements Layer 1 process execution over os/exec and syscall.
package hostexec
