//go:build !exaix_fakeoci && !exaix_testgit

package main

import "github.com/dostark/exaix-go/internal/platform/oci"

// daemonGitTrustedDirs lists the fixed system directories where the daemon resolves trusted Git.
func daemonGitTrustedDirs() []string { return oci.DefaultTrustedDirs() }
