//go:build exaix_fakeoci

package main

import (
	"os"
	"path/filepath"
)

const fakeAssetWriteBits = 0o222

func completionAgentPaths() agentCompletePaths {
	assets := os.Getenv("EXA_FAKE_OCI_ASSETS")
	return agentCompletePaths{
		socket: os.Getenv("EXA_FAKE_OCI_SOCKET"), assets: assets, staging: os.Getenv("EXA_FAKE_OCI_STAGING"),
		readOnly: func() bool { return fakeAssetsReadOnly(assets) },
	}
}

func fakeAssetsReadOnly(dir string) bool {
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return false
	}
	root, err := os.OpenRoot(filepath.Dir(dir))
	if err != nil {
		return false
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(filepath.Base(dir))
	return err == nil && info.IsDir() && info.Mode().Perm()&fakeAssetWriteBits == 0
}
