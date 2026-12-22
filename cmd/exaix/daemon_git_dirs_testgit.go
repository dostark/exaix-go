//go:build exaix_testgit && !exaix_fakeoci

package main

import (
	"os"
	"path/filepath"
)

// daemonGitTrustedDirs trusts the test binary directory so daemon tests can stage a Git wrapper.
func daemonGitTrustedDirs() []string {
	executable, err := os.Executable()
	if err != nil {
		return nil
	}
	if executable, err = filepath.EvalSymlinks(executable); err != nil {
		return nil
	}
	return []string{filepath.Dir(executable)}
}
