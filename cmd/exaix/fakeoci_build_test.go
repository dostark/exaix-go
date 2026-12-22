//go:build unix

package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	fakeOCITag     = "exaix_fakeoci"
	fakeOCIDirMode = 0o700
	cgoDisabled    = "0"
)

// buildFakeOCIBinary compiles exaix and exactl with the fake OCI tag, which trusts only their own directory.
func buildFakeOCIBinary(t *testing.T) string {
	t.Helper()
	return buildFakeOCIBinaryCGO(t, cgoDisabled)
}

// buildFakeOCIBinaryCGO builds the fake OCI programs with the given CGO_ENABLED value.
func buildFakeOCIBinaryCGO(t *testing.T, cgo string) string {
	t.Helper()
	return buildTaggedPrograms(t, fakeOCITag, cgo)
}

// buildTaggedPrograms gives the test its own owner-only directory with exaix and exactl linked to one
// build for the tags. A build takes seconds, so the package builds each tag set once.
func buildTaggedPrograms(t *testing.T, tags, cgo string) string {
	t.Helper()
	build, err := taggedBuild(t.Context(), filepath.Dir(sharedBinary(t)), tags, cgo)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, fakeOCIDirMode); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{runtimeProgram, controllerProgram} {
		if err := linkOrCopy(build, filepath.Join(dir, name)); err != nil {
			t.Fatalf("place %s: %v", name, err)
		}
	}
	if slices.Contains(strings.Split(tags, ","), fakeOCITag) {
		writeTestGitWrapper(t, dir, testGitAcceptedVersion)
	}
	return filepath.Join(dir, runtimeProgram)
}

// taggedBuild returns the build for the tags and CGO_ENABLED value in root and builds it on first use.
// It renames a finished build into place, so no test runs a partial file.
func taggedBuild(ctx context.Context, root, tags, cgo string) (string, error) {
	path := filepath.Join(root, "tagged-"+tags+"-cgo"+cgo)
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	partial, err := os.MkdirTemp(root, "partial-")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(partial) }()
	output := filepath.Join(partial, runtimeProgram)
	build := exec.CommandContext(ctx, "go", "build", "-tags", tags, "-o", output, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED="+cgo, "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		return "", fmt.Errorf("build with tags %s: %w\n%s", tags, err, out)
	}
	if err := os.Rename(output, path); err != nil {
		return "", err
	}
	return path, nil
}
