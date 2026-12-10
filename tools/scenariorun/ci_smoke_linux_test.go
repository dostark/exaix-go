package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"testing"
)

func TestCISmokeCatalogRunsWithoutDeno(t *testing.T) {
	export := smokeExportDir(t)
	bin, image := buildFakeOCIPrograms(t)
	environ := append(denoEnviron(t), "EXA_LLM_PROVIDER="+mockProvider)
	code, stdout, stderr := runMain(t, environ,
		"--bin", bin, "--scenarios-dir", export, "--profile", ProfileSmoke, "--oci-image", image,
		"--export-manifest", smokeManifest, "--work-dir", shortWorkDir(t), "--output", t.TempDir(), "-o", formatJSON)
	summary := decodeSummary(t, stdout)
	for _, problem := range compareSmoke(expectedClassification(), summary.Scenarios) {
		t.Error(problem)
	}
	if code != 0 {
		t.Errorf("exit %d\nstderr %s", code, stderr)
	}
	raw, err := os.ReadFile(bin) // #nosec G304 -- the test's own build output.
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := ReadExportManifest(smokeManifest)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	t.Logf("receipt: backend=fakeoci tags=%s profile=%s exaix_sha256=%s export_sha256=%s counts=%v",
		fakeOCITag, ProfileSmoke, hex.EncodeToString(digest[:]), manifest.ExportSHA256, summary.Counts)
}
