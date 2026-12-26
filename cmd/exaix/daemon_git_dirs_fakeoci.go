//go:build exaix_fakeoci

package main

import "github.com/dostark/exaix-go/internal/platform/oci"

// daemonGitTrustedDirs prefers the test binary directory (for old-git tests) and falls back to host system dirs.
func daemonGitTrustedDirs() []string {
	return append(attemptTrustedDirs(), oci.DefaultTrustedDirs()...)
}
