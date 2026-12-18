//go:build linux

package workerconfine

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/landlock-lsm/go-landlock/landlock"
	llsyscall "github.com/landlock-lsm/go-landlock/landlock/syscall"
)

// Apply enforces paths with Landlock V3 and returns the detected kernel ABI.
func Apply(paths Paths, minABI int) (abi int, err error) {
	return apply(paths, minABI, probeABI, restrictPaths)
}

func probeABI() (int, error) {
	return llsyscall.LandlockGetABIVersion()
}

func apply(
	paths Paths, minABI int, probe func() (int, error), restrict func(Paths) error,
) (abi int, err error) {
	required := max(minABI, MinLandlockABI)
	version, probeErr := probe()
	if probeErr != nil {
		return 0, fmt.Errorf("%w: probe ABI: %w", ErrUnsupported, probeErr)
	}
	if version < required {
		return version, fmt.Errorf("%w: ABI %d below minimum %d", ErrUnsupported, version, required)
	}
	if restrictErr := restrict(paths); restrictErr != nil {
		return version, fmt.Errorf("%w: %w", ErrUnsupported, restrictErr)
	}
	return version, nil
}

func restrictPaths(paths Paths) error {
	rules, err := pathRules(paths)
	if err != nil {
		return err
	}
	return landlock.V3.RestrictPaths(rules...)
}

func pathRules(paths Paths) ([]landlock.Rule, error) {
	readDirs, readFiles, err := readOnlyRules(paths.ReadOnly)
	if err != nil {
		return nil, err
	}
	writeDirs, err := readWriteDirs(paths.ReadWrite)
	if err != nil {
		return nil, err
	}
	var rules []landlock.Rule
	if len(readDirs) > 0 {
		rules = append(rules, landlock.RODirs(readDirs...))
	}
	if len(readFiles) > 0 {
		rules = append(rules, landlock.ROFiles(readFiles...))
	}
	if len(writeDirs) > 0 {
		rules = append(rules, landlock.RWDirs(writeDirs...))
	}
	return rules, nil
}

func readOnlyRules(paths []string) (dirs, files []string, err error) {
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return nil, nil, fmt.Errorf("read-only path %q is not absolute", path)
		}
		info, statErr := os.Stat(path)
		if statErr != nil {
			return nil, nil, statErr
		}
		switch {
		case info.IsDir():
			dirs = append(dirs, path)
		case info.Mode().IsRegular():
			files = append(files, path)
		default:
			return nil, nil, fmt.Errorf("read-only path %q is not a file or directory", path)
		}
	}
	return dirs, files, nil
}

func readWriteDirs(paths []string) ([]string, error) {
	var dirs []string
	for _, path := range paths {
		if !filepath.IsAbs(path) {
			return nil, fmt.Errorf("read-write path %q is not absolute", path)
		}
		info, err := os.Stat(path)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("read-write path %q is not a directory", path)
		}
		dirs = append(dirs, path)
	}
	return dirs, nil
}
