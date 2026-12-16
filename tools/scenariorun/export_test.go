package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const exportManifestPath = "testdata/ci_smoke_export.json"

func sha256Text(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// manifestFor lists files with their digests and the export digest.
func manifestFor(files map[string]string) ExportManifest {
	manifest := ExportManifest{SchemaVersion: 1, Reference: pinnedParent}
	for _, name := range slices.Sorted(maps.Keys(files)) {
		file := ExportFile{ExportPath: name, SourcePath: "src/" + name, SHA256: sha256Text(files[name])}
		manifest.Files = append(manifest.Files, file)
	}
	manifest.ExportSHA256 = exportDigestLines(manifest.Files)
	return manifest
}

// exportDigestLines digests the path<TAB>sha256 lines of files, sorted by path.
func exportDigestLines(files []ExportFile) string {
	lines := make([]string, 0, len(files))
	for _, file := range files {
		lines = append(lines, file.ExportPath+"\t"+file.SHA256+"\n")
	}
	slices.Sort(lines)
	return sha256Text(strings.Join(lines, ""))
}

func exportProblem(t *testing.T, err error) string {
	t.Helper()
	var exportErr *ExportError
	if !errors.As(err, &exportErr) {
		t.Fatalf("error %v is not an export error", err)
	}
	return exportErr.Problem
}

type exportTamper struct {
	name    string
	problem string
	tamper  func(dir string, manifest *ExportManifest) error
}

const (
	tamperFixture = "fixtures/requests/a.md"
	tamperAgent   = "Blueprints/Agents/x.md"
	tamperYAML    = "scenarios/smoke/case.yaml"
	tamperScript  = "scenarios/driver.ts"
)

func tamperFiles() map[string]string {
	return map[string]string{tamperYAML: "id: case\n", tamperFixture: "# A\n", tamperAgent: "agent\n"}
}

func exportTampers() []exportTamper {
	return []exportTamper{
		{name: "clean", tamper: func(string, *ExportManifest) error { return nil }},
		{name: "changed byte", problem: ExportDigestMismatch, tamper: func(dir string, _ *ExportManifest) error {
			return writeFileAt(dir, tamperFixture, "# B\n")
		}},
		{name: "extra file", problem: ExportExtraFile, tamper: func(dir string, _ *ExportManifest) error {
			return writeFileAt(dir, "fixtures/requests/extra.md", "extra\n")
		}},
		{name: "missing file", problem: ExportMissingFile, tamper: func(dir string, _ *ExportManifest) error {
			return os.Remove(filepath.Join(dir, filepath.FromSlash(tamperAgent)))
		}},
		{name: "executable bit", problem: ExportExecutable, tamper: func(dir string, _ *ExportManifest) error {
			return os.Chmod(filepath.Join(dir, filepath.FromSlash(tamperYAML)), execMode)
		}},
		{name: "typescript file", problem: ExportForbiddenFile, tamper: func(dir string, m *ExportManifest) error {
			listed := tamperFiles()
			listed[tamperScript] = "Deno.exit(0);\n"
			*m = manifestFor(listed)
			return writeFileAt(dir, tamperScript, listed[tamperScript])
		}},
		{name: "symlink", problem: ExportForbiddenFile, tamper: func(dir string, _ *ExportManifest) error {
			return plantSymlink("/etc/hostname", dir, "fixtures/requests/link.md")
		}},
		{name: "export digest", problem: ExportManifestDigest, tamper: func(_ string, m *ExportManifest) error {
			m.ExportSHA256 = sha256Text("other")
			return nil
		}},
		{name: "unsafe manifest path", problem: ExportForbiddenFile, tamper: func(_ string, m *ExportManifest) error {
			*m = manifestFor(map[string]string{"../escape.md": "x"})
			return nil
		}},
	}
}

func TestVerifyExportRejectsTamper(t *testing.T) {
	for _, tc := range exportTampers() {
		t.Run(tc.name, func(t *testing.T) { checkTamper(t, tc) })
	}
}

func checkTamper(t *testing.T, tc exportTamper) {
	t.Helper()
	dir := writePack(t, tamperFiles())
	manifest := manifestFor(tamperFiles())
	if err := tc.tamper(dir, &manifest); err != nil {
		t.Fatalf("tamper: %v", err)
	}
	err := VerifyExport(dir, manifest)
	switch {
	case tc.problem == "" && err != nil:
		t.Fatalf("VerifyExport rejected a clean export: %v", err)
	case tc.problem == "":
		return
	case err == nil:
		t.Fatalf("VerifyExport accepted %s", tc.name)
	}
	if problem := exportProblem(t, err); problem != tc.problem {
		t.Errorf("problem = %q, want %q (%v)", problem, tc.problem, err)
	}
}

// writeFileAt writes text to the slash path name under dir.
func writeFileAt(dir, name, text string) error {
	path := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), dirMode); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), fileMode)
}

// TestCommittedExportManifestMatchesReference checks the committed export manifest against the recorded cases.
func TestCommittedExportManifestMatchesReference(t *testing.T) {
	manifest, err := ReadExportManifest(exportManifestPath)
	if err != nil {
		t.Fatalf("ReadExportManifest: %v", err)
	}
	if manifest.Reference != pinnedParent || manifest.ExportSHA256 != exportDigestLines(manifest.Files) {
		t.Fatalf("manifest provenance or export digest differs: %s", manifest.ExportSHA256)
	}
	digests := map[string]string{}
	for _, file := range manifest.Files {
		digests[file.ExportPath] = file.SHA256
	}
	recorded := readReference[smokeFixture](t, "ci_smoke_cases.json")
	verdicts := expectedVerdicts(t)
	if got := len(manifest.Cases); got != len(recorded.Cases) {
		t.Fatalf("manifest has %d cases, the recorded catalog %d", got, len(recorded.Cases))
	}
	for index, recordedCase := range recorded.Cases {
		exported := manifest.Cases[index]
		if exported.ID != recordedCase.ID || exported.Verdict != verdicts[recordedCase.ID] {
			t.Errorf("case %d = %+v, want %s %s", index, exported, recordedCase.ID, verdicts[recordedCase.ID])
		}
		checkExportedCase(t, recordedCase, exported, digests)
	}
	for _, portal := range manifest.Portals {
		if portal.Alias != "portal-exaix" || portal.Disposition != PortalDeclaredUnused {
			t.Errorf("portal disposition = %+v", portal)
		}
	}
}

// expectedVerdicts maps each recorded ID to pass for a baseline case and unavailable otherwise.
func expectedVerdicts(t *testing.T) map[string]Verdict {
	t.Helper()
	verdicts := map[string]Verdict{}
	for id, classification := range expectedClassification() {
		verdicts[id] = VerdictUnavailable
		if classification.Runnable {
			verdicts[id] = VerdictPass
		}
	}
	return verdicts
}

func checkExportedCase(t *testing.T, recorded smokeCase, exported ExportCase, digests map[string]string) {
	t.Helper()
	scenario := decodeTestScenario(t, recorded.YAML)
	yamlPath, yamlDigest := recordedPath(t, recorded.ID)
	if digests[yamlPath] != yamlDigest {
		t.Errorf("%s: the exported YAML digest differs from the recorded digest", recorded.ID)
	}
	paths := []string{scenario.RequestFixture}
	if exported.Verdict == VerdictPass && scenario.Matrix != nil && len(recorded.ActiveCells) > 0 {
		paths = append(paths, scenario.Matrix.Cells[recorded.ActiveCells[0].Index].Config)
	}
	for _, path := range paths {
		if digests[path] == "" {
			t.Errorf("%s: %s is not exported", recorded.ID, path)
		}
	}
	if digests[scenario.RequestFixture] != sha256Text(recorded.RequestFixture) {
		t.Errorf("%s: the exported fixture digest differs from the recorded text", recorded.ID)
	}
}

// recordedPath returns the scenario path and the YAML digest that the reference recorded for id.
func recordedPath(t *testing.T, id string) (scenarioPath, yamlDigest string) {
	t.Helper()
	type pathCase struct {
		ID           string `json:"id"`
		ScenarioPath string `json:"scenario_path"`
		YAMLSHA256   string `json:"yaml_sha256"`
	}
	fixture := readReference[struct {
		Cases []pathCase `json:"cases"`
	}](t, "ci_smoke_cases.json")
	index := slices.IndexFunc(fixture.Cases, func(c pathCase) bool { return c.ID == id })
	return fixture.Cases[index].ScenarioPath, fixture.Cases[index].YAMLSHA256
}
