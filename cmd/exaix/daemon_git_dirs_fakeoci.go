//go:build exaix_fakeoci

package main

// daemonGitTrustedDirs trusts the test binary directory for the fake-OCI Git bridge.
func daemonGitTrustedDirs() []string { return attemptTrustedDirs() }
