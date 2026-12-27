//go:build linux

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	liveSkipImageUnset   = "live_oci_unavailable: EXA_LIVE_OCI_IMAGE unset"
	liveSkipNoPodman     = "live_oci_unavailable: rootless_podman_unavailable"
	liveSkipImageMissing = "live_oci_unavailable: image_unavailable"
	// The script runs in the user namespace of rootless Podman, so the file gets the UID of the worker.
	livePlantScript = `cd "$1" && mkdir outside && echo planted > ` + parityOutsideFile +
		` && chown -R 65532:65532 outside`
)

// TestLiveApproveExecutesAndCommits runs the cutover scenario in real rootless Podman containers. The outside
// change is written from the host with the UID of the worker, while the worker container runs.
func TestLiveApproveExecutesAndCommits(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	reason := liveExecutionSkipReason(image,
		func() bool { return hostHasRootlessPodman(t) },
		func() bool { return livePodman(t, "image", "exists", image) == nil })
	if reason != "" {
		t.Log("this run does not prove real rootless Podman isolation")
		t.Skip(reason)
	}
	if !strings.Contains(image, liveImageDigestMarker) {
		t.Fatalf("%s = %q, want a digest-pinned reference", liveOCIImageEnv, image)
	}
	f, receipt := runParityScenario(t, image,
		func(t *testing.T, f *execScenarioFixture) {
			t.Helper()
			work, err := filepath.Glob(filepath.Join(f.attemptRoot, attemptDirGlob, "work"))
			if err != nil || len(work) != 1 {
				t.Fatalf("work directories = %v (%v), want the one of the running worker", work, err)
			}
			if err = livePodman(t, "unshare", "/bin/sh", "-c", livePlantScript, "plant", work[0]); err != nil {
				t.Fatalf("plant the outside file: %v", err)
			}
		})
	assertLiveStepAttempts(t, readDaemonActivityRows(t, f.journal))
	kept, err := filepath.Glob(filepath.Join(f.attemptRoot, attemptDirGlob, "work", parityOutsideFile))
	if err != nil || len(kept) != 1 {
		t.Fatalf("kept outside files = %v (%v), want the one of the refused run", kept, err)
	}
	assertOwnedByEffectiveUser(t, f.attemptRoot)
	t.Logf("live execution receipt: %s", receipt)
}

// assertLiveStepAttempts checks that each step attempt left no container and that its worker program reported the
// digest of the shipped seccomp profile. The digest comes from the worker program, so it shows only that both
// programs hold the same profile. It is no evidence that the kernel applied the profile.
func assertLiveStepAttempts(t *testing.T, rows []daemonActivityRow) {
	t.Helper()
	profiles := map[string]string{}
	for _, row := range scenarioRowsOfAction(rows, daemon.EventAttemptFinished) {
		var payload struct {
			AttemptID string `json:"attempt_id"`
			Profile   string `json:"seccomp_profile_sha256"`
		}
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		profiles[payload.AttemptID] = payload.Profile
	}
	for _, started := range scenarioStartedRows(t, rows) {
		if got, want := profiles[started.AttemptID], string(platform.SeccompProfileSHA256()); got != want {
			t.Fatalf("seccomp profile of attempt %s = %q, want %q", started.AttemptID, got, want)
		}
		assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman), []string{started.AttemptID})
	}
}

// liveExecutionSkipReason returns why the host cannot run the live test, or an empty text when it can.
func liveExecutionSkipReason(image string, rootlessPodman, imagePresent func() bool) string {
	switch {
	case image == "":
		return liveSkipImageUnset
	case !rootlessPodman():
		return liveSkipNoPodman
	case !imagePresent():
		return liveSkipImageMissing
	default:
		return ""
	}
}

func TestLiveExecutionSkipReason(t *testing.T) {
	t.Parallel()
	const image = "worker@sha256:0"
	for name, tt := range map[string]struct {
		image           string
		podman, present bool
		want            string
	}{
		"no image":      {"", true, true, "live_oci_unavailable: EXA_LIVE_OCI_IMAGE unset"},
		"no podman":     {image, false, true, "live_oci_unavailable: rootless_podman_unavailable"},
		"missing image": {image, true, false, "live_oci_unavailable: image_unavailable"},
		"ready":         {image, true, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := liveExecutionSkipReason(tt.image,
				func() bool { return tt.podman }, func() bool { return tt.present })
			if got != tt.want {
				t.Fatalf("skip reason = %q, want %q", got, tt.want)
			}
		})
	}
}

// livePodman runs the trusted Podman of the host.
func livePodman(t *testing.T, args ...string) error {
	t.Helper()
	podman, found := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !found {
		return exec.ErrNotFound
	}
	// #nosec G204 -- The binary resolves from the trusted system directories.
	return exec.CommandContext(t.Context(), podman, args...).Run()
}
