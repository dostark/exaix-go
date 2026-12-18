package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func adminFixtureDir(t *testing.T) string {
	t.Helper()
	return filepath.Join(repoRoot(t), "testdata", "conformance", adminSuite)
}

func TestAdminCasesReplay(t *testing.T) {
	loaded, err := LoadSuite(adminFixtureDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Name != adminSuite {
		t.Fatalf("suite name = %q, want %q", loaded.Name, adminSuite)
	}
	result, err := Replay(loaded, subjects()[adminSuite], nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Cases != 31 {
		t.Fatalf("admin cases = %d, want 31", result.Cases)
	}
	if result.Unported != 0 || len(result.Pending) != 0 {
		t.Fatalf("admin replay report = %+v", result)
	}
}

func TestAdminReferenceReceiptMatchesManifest(t *testing.T) {
	directory := adminFixtureDir(t)
	receipt, err := AdminSuiteReceipt(directory)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.CaseCount != 31 || receipt.Kept != 29 || receipt.Planned != 2 {
		t.Fatalf("receipt = %+v", receipt)
	}
	if receipt.Reference.Parent != testParent || receipt.Reference.Lockfile != testLockfile {
		t.Fatalf("reference = %+v", receipt.Reference)
	}
	wantCommands := make([]string, 0, len(adminCommands()))
	for name := range adminCommands() {
		wantCommands = append(wantCommands, name)
	}
	slices.Sort(wantCommands)
	if strings.Join(receipt.Commands, ",") != strings.Join(wantCommands, ",") {
		t.Fatalf("receipt commands = %v, want %v", receipt.Commands, wantCommands)
	}
	// The manifest digest, the case digests and the case set are verified by LoadSuite.
	selection := readAdminSelection(t, directory)
	manifestPath := filepath.Join(directory, "generations", selection.Generation, "manifest.json")
	manifestBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(manifestBytes)
	if hex.EncodeToString(sum[:]) != selection.Generation {
		t.Fatalf("generation digest mismatch")
	}
	var manifest generationManifest
	if err = json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatal(err)
	}
	if len(manifest.Cases) != receipt.CaseCount {
		t.Fatalf("manifest cases = %d, receipt = %d", len(manifest.Cases), receipt.CaseCount)
	}
}

func TestAdminReplayRejectsCredentialOutput(t *testing.T) {
	content := `{"class":"kept","kind":"command","command":"config set","args":["x","y"],` +
		`"output":{"api_key":"plaintext"}}`
	got, ported := replayAdmin(suiteCase{Input: input{Kind: "json", Content: content}})
	if !ported || got.Kind != kindError || !strings.Contains(got.Category, "credential-bearing") {
		t.Fatalf("replay = %+v, want credential error", got)
	}
}

func TestAdminSuiteRejectsTampering(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, directory string)
	}{
		{"changed byte", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "limits.json"), "{}\n")
		}},
		{"wrong reference", func(t *testing.T, directory string) {
			t.Helper()
			rewriteAdminManifest(t, directory, func(manifest map[string]any) {
				object(t, manifest["reference"])["parent"] = strings.Repeat("0", 40)
			})
		}},
		{"duplicate case", func(t *testing.T, directory string) {
			t.Helper()
			rewriteAdminManifest(t, directory, func(manifest map[string]any) {
				cases := list(t, manifest["cases"])
				manifest["cases"] = append(cases, cases[0])
			})
		}},
		{"extra file", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "extra.json"), "{}\n")
		}},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			directory := copyAdminSuite(t)
			item.mutate(t, directory)
			if _, err := LoadSuite(directory); err == nil {
				t.Fatal("tampered admin suite accepted")
			}
		})
	}
}

func copyAdminSuite(t *testing.T) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), adminSuite)
	source := adminFixtureDir(t)
	// #nosec G204 -- The test copies its own fixture with fixed arguments.
	command := exec.CommandContext(t.Context(), "cp", "-a", source, dest)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("copy: %v: %s", err, output)
	}
	return dest
}

func readAdminSelection(t *testing.T, directory string) suiteSelection {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "suite.json"))
	if err != nil {
		t.Fatal(err)
	}
	var selection suiteSelection
	if err = json.Unmarshal(data, &selection); err != nil {
		t.Fatal(err)
	}
	return selection
}

func rewriteAdminManifest(t *testing.T, directory string, mutate func(map[string]any)) {
	t.Helper()
	selection := readAdminSelection(t, directory)
	path := filepath.Join(directory, "generations", selection.Generation, "manifest.json")
	// #nosec G304 -- The test reads its own fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	mutate(manifest)
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content := string(body) + "\n"
	write(t, path, content)
	digest := sha256.Sum256([]byte(content))
	updated := map[string]any{
		"schema_version":    2,
		"suite":             adminSuite,
		"generation":        hex.EncodeToString(digest[:]),
		"generator_version": "2",
	}
	selectionBytes, err := json.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(directory, "suite.json"), string(selectionBytes)+"\n")
}
