package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// denoEnviron returns the host environment with a directory holding a deno executable first on PATH.
func denoEnviron(t *testing.T) []string {
	t.Helper()
	dir := t.TempDir()
	writeExecutable(t, dir, denoCommand)
	environ := []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")}
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "PATH=") {
			environ = append(environ, entry)
		}
	}
	return environ
}

func TestStandaloneFixturePackEndToEnd(t *testing.T) {
	bin, image := buildFakeOCIPrograms(t)
	environ := denoEnviron(t)
	runPack := func(t *testing.T, extra ...string) (int, RunSummary, string, string) {
		t.Helper()
		output := t.TempDir()
		args := append([]string{
			"--bin", bin, "--scenarios-dir", standalonePack, "--work-dir", shortWorkDir(t),
			"--oci-image", image, "--output", output, "-o", "json",
		}, extra...)
		code, stdout, stderr := runMain(t, environ, args...)
		return code, decodeSummary(t, stdout), stderr, output
	}
	t.Run("positive fixture", func(t *testing.T) {
		code, summary, stderr, output := runPack(t, "--scenario", scenarioPassing)
		if code != 0 || summary.Counts[VerdictPass] != 1 || len(summary.Scenarios) != 1 {
			t.Fatalf("exit %d, summary %+v\nstderr %s", code, summary, stderr)
		}
		var manifest RunManifest
		readJSON(t, filepath.Join(output, scenarioPassing, manifestFileName), &manifest)
		if manifest.Verdict != VerdictPass || manifest.CellID != "exactl:mock" {
			t.Errorf("manifest = %+v", manifest)
		}
	})
	t.Run("whole pack", func(t *testing.T) {
		code, summary, stderr, output := runPack(t)
		if code != exitFailure {
			t.Fatalf("exit %d, want %d; summary %+v\nstderr %s", code, exitFailure, summary, stderr)
		}
		want := map[string][2]string{
			scenarioPassing:    {string(VerdictPass), ""},
			scenarioNeedsDrive: {string(VerdictUnavailable), ReasonRequiresDriver},
			scenarioGated:      {string(VerdictFail), ReasonSecurityGate},
		}
		for id, verdict := range want {
			var manifest RunManifest
			readJSON(t, filepath.Join(output, id, manifestFileName), &manifest)
			if string(manifest.Verdict) != verdict[0] || manifest.Reason != verdict[1] {
				t.Errorf("%s = %s (%s), want %v", id, manifest.Verdict, manifest.Reason, verdict)
			}
		}
		assertSummaryRecord(t, stderr, map[string]float64{
			"pass": 1, "fail": 1, "unavailable": 1, "infrastructure_failure": 0,
		})
	})
}
