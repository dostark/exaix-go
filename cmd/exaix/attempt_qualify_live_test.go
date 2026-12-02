package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
)

const liveOCIImageEnv = "EXA_LIVE_OCI_IMAGE"

func TestLiveAttemptQualifyRealOCI(t *testing.T) {
	image := strings.TrimSpace(os.Getenv(liveOCIImageEnv))
	if image == "" {
		return
	}
	t.Setenv(sentinelEnvName, "live-host-sentinel-secret")
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)

	got := runExaix(t, binary, "exactl", "attempt", "qualify", "--image", image, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("attempt qualify exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", got.code, got.stdout, got.stderr)
	}
	if got.stderr != "" {
		t.Fatalf("unexpected stderr: %q", got.stderr)
	}
	var report attempt.QualificationReport
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatalf("decode JSON report: %v\nraw:\n%s", err, got.stdout)
	}
	if !report.Qualified {
		t.Fatalf("report.Qualified = false, want true; report = %+v", report)
	}
	if len(report.Checks) != 7 {
		t.Fatalf("len(Checks) = %d, want 7", len(report.Checks))
	}
	for _, chk := range report.Checks {
		if !chk.Passed || chk.Status != attempt.CheckStatusPass {
			t.Errorf("check %q did not pass: %+v", chk.Name, chk)
		}
	}
	assertNoLeftoverAttemptContainers(t, string(report.Profile.Backend), report.Checks)
}

func assertNoLeftoverAttemptContainers(t *testing.T, backend string, checks []attempt.CheckResult) {
	t.Helper()
	// #nosec G204 -- Backend is attested to be podman or docker from trusted system dirs.
	out, err := exec.CommandContext(
		t.Context(), backend, "ps", "-a", "--filter", "name=exaix-attempt-", "--format", "{{.Names}}",
	).CombinedOutput()
	if err != nil {
		t.Fatalf("%s ps -a failed: %v\n%s", backend, err, out)
	}
	present := strings.Fields(string(out))
	for _, chk := range checks {
		if chk.AttemptID == "" {
			continue
		}
		target := "exaix-attempt-" + chk.AttemptID
		for _, name := range present {
			if name == target {
				t.Fatalf("leftover attempt container %q found in %v", target, present)
			}
		}
	}
}
