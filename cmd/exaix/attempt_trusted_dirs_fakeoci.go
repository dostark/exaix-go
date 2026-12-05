//go:build exaix_fakeoci

package main

import (
	"os"
	"path/filepath"
)

// attemptTrustedDirs trusts only the directory of the test binary, where a test places a fake podman.
// Only test builds with the exaix_fakeoci tag compile this file.
func attemptTrustedDirs() []string {
	executable, err := os.Executable()
	if err != nil {
		return nil
	}
	if executable, err = filepath.EvalSymlinks(executable); err != nil {
		return nil
	}
	return []string{filepath.Dir(executable)}
}
