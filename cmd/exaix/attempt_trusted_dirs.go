//go:build !exaix_fakeoci

package main

import "github.com/dostark/exaix-go/internal/platform/oci"

// attemptTrustedDirs lists the directories where the daemon looks for Podman.
func attemptTrustedDirs() []string { return oci.DefaultTrustedDirs() }
