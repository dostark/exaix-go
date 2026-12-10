//go:build linux

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	liveOCIImageEnv   = "EXA_LIVE_OCI_IMAGE"
	imageDigestMarker = "@sha256:"
	runnerPackage     = "github.com/dostark/exaix-go/tools/scenariorun"
	runnerProgramName = "scenariorun"
	journalStepID     = "verify-journal"
	cgoDisabledBuild  = "\tbuild\tCGO_ENABLED=0"
	tagsBuildSetting  = "\tbuild\t-tags="
)

// liveImage returns the digest-pinned image of EXA_LIVE_OCI_IMAGE, or skips without it or rootless Podman.
func liveImage(t *testing.T) string {
	t.Helper()
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		t.Skip(liveOCIImageEnv + " is unset")
	}
	if !strings.Contains(image, imageDigestMarker) {
		t.Fatalf("%s = %q, want a digest-pinned reference", liveOCIImageEnv, image)
	}
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		t.Skip("podman is not in a trusted directory")
	}
	// #nosec G204 -- podman resolves from the trusted system directories; the arguments are constants.
	out, err := exec.CommandContext(t.Context(), podman, "info", "--format", "{{.Host.Security.Rootless}}").Output()
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		t.Skip("rootless Podman is unavailable")
	}
	return image
}

// buildRunner builds tools/scenariorun with CGO disabled and no build tags, apart from the exaix directory.
func buildRunner(t *testing.T) string {
	t.Helper()
	runner := filepath.Join(t.TempDir(), runnerProgramName)
	build := exec.CommandContext(t.Context(), "go", "build", "-o", runner, runnerPackage)
	build.Env = append(os.Environ(), "GOWORK=off", "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build %s: %v\n%s", runnerPackage, err, output)
	}
	return runner
}

// assertUntaggedStandalone checks the build information of a binary: CGO disabled and no build tags.
// It returns the binary's sha256 for the receipt.
func assertUntaggedStandalone(t *testing.T, binary string) string {
	t.Helper()
	info, err := exec.CommandContext(t.Context(), "go", "version", "-m", binary).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect %s: %v\n%s", binary, err, info)
	}
	if !strings.Contains(string(info), cgoDisabledBuild) || strings.Contains(string(info), tagsBuildSetting) {
		t.Errorf("%s is not an untagged CGO_ENABLED=0 build:\n%s", binary, info)
	}
	raw, err := os.ReadFile(binary) // #nosec G304 -- the test's own build output.
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// envValue returns the last value of key in an environment list.
func envValue(environ []string, key string) string {
	value := ""
	for _, entry := range environ {
		if rest, found := strings.CutPrefix(entry, key+"="); found {
			value = rest
		}
	}
	return value
}

// runRunner runs the compiled runner in dir with the environment and returns its exit code and output.
func runRunner(t *testing.T, runner, dir string, environ []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	command := exec.CommandContext(t.Context(), runner, args...) // #nosec G204 -- the test's own build output.
	command.Dir, command.Env, command.Stdout, command.Stderr = dir, environ, &out, &errs
	err := command.Run()
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		return exitErr.ExitCode(), out.String(), errs.String()
	}
	if err != nil {
		t.Fatalf("run %s: %v", runner, err)
	}
	return 0, out.String(), errs.String()
}

// TestLiveCutoverBuiltBinariesWithoutDeno runs the compiled runner and exaix with real Podman. It needs a
// digest-pinned EXA_LIVE_OCI_IMAGE and rootless Podman; the fake OCI suite keeps the coverage otherwise.
func TestLiveCutoverBuiltBinariesWithoutDeno(t *testing.T) {
	image := liveImage(t)
	bin := buildPrograms(t)
	runner := buildRunner(t)
	exaixDigest := assertUntaggedStandalone(t, bin)
	runnerDigest := assertUntaggedStandalone(t, runner)
	environ := denoEnviron(t)
	t.Run("scrubbed PATH has no deno", func(t *testing.T) {
		clean := BuildCleanEnv(environ, MatrixCell{Tool: StepExactl, Provider: mockProvider}, "")
		t.Setenv("PATH", envValue(clean, "PATH"))
		if found, err := exec.LookPath(denoCommand); err == nil {
			t.Fatalf("deno resolves to %s under the runner's environment", found)
		}
	})
	_, pack := copyPack(t)
	output := t.TempDir()
	code, stdout, stderr := runRunner(t, runner, pack, environ,
		"--bin", bin, "--scenarios-dir", pack, "--scenario", scenarioPassing, "--oci-image", image,
		"--work-dir", shortWorkDir(t), "--output", output, "-o", formatJSON)
	summary := decodeSummary(t, stdout)
	if code != 0 || summary.Counts[VerdictPass] != 1 {
		t.Fatalf("exit %d, summary %+v\nstderr %s", code, summary, stderr)
	}
	var manifest RunManifest
	readJSON(t, filepath.Join(output, scenarioPassing, manifestFileName), &manifest)
	if last := manifest.Steps[len(manifest.Steps)-1]; last.StepID != journalStepID || last.Status != StepStatusPassed {
		t.Errorf("the journal verification step = %+v", last)
	}
	t.Logf("receipt: backend=podman tags=none image=%s exaix_sha256=%s scenariorun_sha256=%s verdict=%s log_verify=ok",
		image, exaixDigest, runnerDigest, manifest.Verdict)
}
