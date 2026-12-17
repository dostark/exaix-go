package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	standalonePack      = "../../testdata/scenarios"
	scenarioPassing     = "smoke-request-to-plan"
	scenarioNeedsDrive  = "smoke-requires-driver"
	scenarioGated       = "smoke-security-gate-fail"
	scenarioSuppression = "skill-suppression-ablation"
	runSummaryMsg       = "scenario.run.summary"
)

// copyPack copies the standalone pack into a fresh directory and returns its files and the directory.
func copyPack(t *testing.T) (files map[string]string, dir string) {
	t.Helper()
	files = map[string]string{}
	err := filepath.WalkDir(standalonePack, func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, readErr := os.ReadFile(name)
		if readErr != nil {
			return readErr
		}
		rel, relErr := filepath.Rel(standalonePack, name)
		files[filepath.ToSlash(rel)] = string(data)
		return relErr
	})
	if err != nil {
		t.Fatal(err)
	}
	return files, writePack(t, files)
}

// runMain runs the command in process and returns its exit code, stdout and stderr.
func runMain(t *testing.T, environ []string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	code = run(t.Context(), args, &out, &errs, environ)
	return code, out.String(), errs.String()
}

func decodeSummary(t *testing.T, stdout string) RunSummary {
	t.Helper()
	var summary RunSummary
	if err := json.Unmarshal([]byte(stdout), &summary); err != nil {
		t.Fatalf("summary JSON: %v\n%s", err, stdout)
	}
	return summary
}

// writeExportManifest writes an export manifest for the pack files that lists every fixture scenario.
func writeExportManifest(t *testing.T, files map[string]string) (path string, manifest ExportManifest) {
	t.Helper()
	manifest = manifestFor(files)
	for _, id := range []string{scenarioPassing, scenarioNeedsDrive, scenarioGated, scenarioSuppression} {
		manifest.Cases = append(manifest.Cases, ExportCase{ID: id})
	}
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "export.json")
	if err := os.WriteFile(path, raw, fileMode); err != nil {
		t.Fatal(err)
	}
	return path, manifest
}

func TestMainVerifiesExportBeforeAnyScenario(t *testing.T) {
	files, pack := copyPack(t)
	manifestPath, manifest := writeExportManifest(t, files)
	args := func(workDir string, extra ...string) []string {
		return append([]string{
			"--bin", fakeBin(t), "--scenarios-dir", pack, "--work-dir", workDir,
			"--oci-image", testImage, "--export-manifest", manifestPath, "-o", "json",
		}, extra...)
	}
	t.Run("verified export runs", func(t *testing.T) {
		code, stdout, stderr := runMain(t, os.Environ(), args(t.TempDir(), "--scenario", scenarioNeedsDrive)...)
		summary := decodeSummary(t, stdout)
		if code != 0 || summary.Counts[VerdictUnavailable] != 1 {
			t.Errorf("exit %d, summary %+v, stderr %s", code, summary, stderr)
		}
	})
	t.Run("tampered export", func(t *testing.T) {
		fixture := filepath.Join(pack, "fixtures", "request.md")
		if err := os.WriteFile(fixture, []byte(files["fixtures/request.md"]+"tampered\n"), fileMode); err != nil {
			t.Fatal(err)
		}
		workDir := t.TempDir()
		code, stdout, stderr := runMain(t, os.Environ(), args(workDir)...)
		summary := decodeSummary(t, stdout)
		if code != exitFailure || summary.Counts[VerdictInfrastructureFailure] != len(manifest.Cases) {
			t.Fatalf("exit %d, summary %+v, stderr %s", code, summary, stderr)
		}
		assertMismatchReasons(t, summary)
		assertExportRejected(t, stderr)
		assertEmptyDir(t, workDir)
	})
}

func TestRejectedExportWithUnknownScenarioIsUsageError(t *testing.T) {
	files, pack := copyPack(t)
	manifestPath, _ := writeExportManifest(t, files)
	fixture := filepath.Join(pack, "fixtures", "request.md")
	if err := os.WriteFile(fixture, []byte(files["fixtures/request.md"]+"tampered\n"), fileMode); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, scenario string
		want           int
	}{
		{name: "unknown case", scenario: "no-such-case", want: exitUsage},
		{name: "exported case", scenario: scenarioPassing, want: exitFailure},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			workDir := t.TempDir()
			code, stdout, stderr := runMain(t, os.Environ(), "--bin", fakeBin(t), "--scenarios-dir", pack,
				"--work-dir", workDir, "--oci-image", testImage, "--export-manifest", manifestPath,
				"--scenario", tc.scenario, "-o", formatJSON)
			if code != tc.want {
				t.Fatalf("exit %d, want %d\nstdout %s\nstderr %s", code, tc.want, stdout, stderr)
			}
			assertExportRejected(t, stderr)
			assertEmptyDir(t, workDir)
			assertRejectedOutput(t, tc.scenario, code, stdout, stderr)
		})
	}
}

// assertRejectedOutput checks a rejected-export run: a usage error names the scenario and prints no summary,
// and a run of an exported case reports only that case as export_mismatch.
func assertRejectedOutput(t *testing.T, scenario string, code int, stdout, stderr string) {
	t.Helper()
	if code == exitUsage {
		if !strings.Contains(stderr, scenario) || stdout != "" {
			t.Errorf("usage error does not name %s, or a summary was printed\nstdout %s\nstderr %s",
				scenario, stdout, stderr)
		}
		return
	}
	summary := decodeSummary(t, stdout)
	if len(summary.Scenarios) != 1 || summary.Scenarios[0].ScenarioID != scenario {
		t.Errorf("summary = %+v, want only %s", summary, scenario)
	}
	assertMismatchReasons(t, summary)
}

func assertMismatchReasons(t *testing.T, summary RunSummary) {
	t.Helper()
	for _, entry := range summary.Scenarios {
		if entry.Reason != ReasonExportMismatch {
			t.Errorf("%s reason = %q, want %s", entry.ScenarioID, entry.Reason, ReasonExportMismatch)
		}
	}
}

// assertExportRejected checks the rejection record names the reason and the verification cause.
func assertExportRejected(t *testing.T, stderr string) {
	t.Helper()
	for line := range strings.SplitSeq(stderr, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record["msg"] != exportRecord {
			continue
		}
		if record["reason"] != ReasonExportMismatch || record["cause"] == "" || record["cause"] == nil {
			t.Errorf("rejection record = %v", record)
		}
		return
	}
	t.Errorf("no %s record in stderr:\n%s", exportRecord, stderr)
}

func TestMainExitCodes(t *testing.T) {
	_, pack := copyPack(t)
	bin := fakeBin(t)
	base := []string{"--bin", bin, "--scenarios-dir", pack, "--work-dir", t.TempDir(), "--oci-image", testImage}
	malformed := writePack(t, map[string]string{"scenarios/broken.yaml": "id: [unclosed\n"})
	cases := map[string]struct {
		args []string
		want int
	}{
		"missing bin":         {[]string{"--scenarios-dir", pack}, exitUsage},
		"missing pack":        {[]string{"--bin", bin}, exitUsage},
		"unknown profile":     {append(base, "--profile", "nightly"), exitUsage},
		"unknown scenario":    {append(base, "--scenario", "absent"), exitUsage},
		"unknown format":      {append(base, "-o", "yaml"), exitUsage},
		"malformed image":     {append(base, "--oci-image", "planner:latest"), exitUsage},
		"bin without exactl":  {append(base, "--bin", filepath.Join(t.TempDir(), runtimeProgramName)), exitUsage},
		"malformed catalog":   {[]string{"--bin", bin, "--scenarios-dir", malformed}, exitUsage},
		"unavailable allowed": {append(base, "--scenario", scenarioNeedsDrive), 0},
		"unavailable refused": {append(base, "--scenario", scenarioNeedsDrive, "--fail-on-unavailable"), exitFailure},
		"gated failure":       {append(base, "--scenario", scenarioGated), exitFailure},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if code, stdout, stderr := runMain(t, os.Environ(), tc.args...); code != tc.want {
				t.Errorf("exit %d, want %d\nstdout %s\nstderr %s", code, tc.want, stdout, stderr)
			}
		})
	}
}

func TestRunRefusesRootOverride(t *testing.T) {
	host := t.TempDir()
	files := basePack()
	files[catalogDir+"/escape.yaml"] = scenarioYAML(testFixture, "[]", rootOverride("system.root", host),
		defaultSubmitArgs())
	code, stdout, stderr := runMain(t, os.Environ(), "--bin", fakeBin(t), "--scenarios-dir", writePack(t, files),
		"--oci-image", testImage, "--work-dir", t.TempDir(), "-o", formatJSON)
	summary := decodeSummary(t, stdout)
	if code != exitFailure || len(summary.Scenarios) != 1 {
		t.Fatalf("exit %d, summary %+v, want exit %d with one scenario\n%s", code, summary, exitFailure, stderr)
	}
	got := summary.Scenarios[0]
	if got.Verdict != VerdictInfrastructureFailure || got.Reason != ReasonSandboxPathRejected {
		t.Errorf("verdict %s (%s), want %s (%s)", got.Verdict, got.Reason, VerdictInfrastructureFailure,
			ReasonSandboxPathRejected)
	}
	assertEmptyDir(t, host)
}

func TestMainTextSummaryAndRecord(t *testing.T) {
	_, pack := copyPack(t)
	output := t.TempDir()
	code, stdout, stderr := runMain(t, os.Environ(), "--bin", fakeBin(t), "--scenarios-dir", pack,
		"--work-dir", t.TempDir(), "--oci-image", testImage, "--scenario", scenarioGated, "--output", output)
	if code != exitFailure {
		t.Fatalf("exit %d\n%s\n%s", code, stdout, stderr)
	}
	for _, want := range []string{
		"fail " + scenarioGated + " " + ReasonSecurityGate,
		"summary pass=0 fail=1 unavailable=0 infrastructure_failure=0",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout)
		}
	}
	var written RunManifest
	readJSON(t, filepath.Join(output, scenarioGated, manifestFileName), &written)
	if written.Verdict != VerdictFail {
		t.Errorf("manifest = %+v", written)
	}
	assertSummaryRecord(t, stderr, map[string]float64{"pass": 0, "fail": 1})
}

// assertSummaryRecord checks the scenario.run.summary Info record and the counts it names.
func assertSummaryRecord(t *testing.T, stderr string, counts map[string]float64) {
	t.Helper()
	for line := range strings.Lines(stderr) {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) != nil || record["msg"] != runSummaryMsg {
			continue
		}
		if record["level"] != "INFO" {
			t.Errorf("summary record level = %v", record["level"])
		}
		for key, want := range counts {
			if record[key] != want {
				t.Errorf("summary record %s = %v, want %v", key, record[key], want)
			}
		}
		return
	}
	t.Errorf("no %s record in %s", runSummaryMsg, stderr)
}

// cancelOnRecord forwards log lines to a buffer and cancels when a record with message msg arrives.
type cancelOnRecord struct {
	buffer bytes.Buffer
	msg    string
	cancel context.CancelFunc
}

func (c *cancelOnRecord) Write(data []byte) (int, error) {
	var record map[string]any
	if json.Unmarshal(data, &record) == nil && record["msg"] == c.msg {
		c.cancel()
	}
	return c.buffer.Write(data)
}

func TestRunInterruptedWritesPartialSummary(t *testing.T) {
	files := basePack()
	for _, id := range []string{"interrupt-first", "interrupt-second"} {
		files[catalogDir+"/"+id+".yaml"] = strings.Replace(
			scenarioYAML(testFixture, "[]", "", defaultSubmitArgs()), `id: "sandbox-case"`, `id: "`+id+`"`, 1)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stderr := &cancelOnRecord{msg: verdictRecord, cancel: cancel}
	var stdout bytes.Buffer
	workDir, output := t.TempDir(), t.TempDir()
	code := run(ctx, []string{
		"--bin", fakeBin(t), "--scenarios-dir", writePack(t, files), "--oci-image", testImage,
		"--work-dir", workDir, "--output", output, "-o", formatJSON,
	}, &stdout, stderr, os.Environ())
	if code != exitFailure {
		t.Errorf("exit %d, want %d after an interruption\n%s", code, exitFailure, stderr.buffer.String())
	}
	summary := decodeSummary(t, stdout.String())
	if len(summary.Scenarios) != 1 || summary.Scenarios[0].ScenarioID != "interrupt-first" {
		t.Fatalf("summary = %+v, want only the scenario that ran before the interruption", summary)
	}
	var published RunSummary
	readJSON(t, filepath.Join(output, summaryFileName), &published)
	if len(published.Scenarios) != 1 || published.Scenarios[0].ScenarioID != "interrupt-first" {
		t.Errorf("published summary = %+v, want the one finished scenario", published)
	}
	if _, err := os.Stat(filepath.Join(output, "interrupt-second")); err == nil {
		t.Error("the scenario after the interruption has a run manifest")
	}
	assertEmptyDir(t, workDir)
}
