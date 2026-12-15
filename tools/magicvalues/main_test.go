package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeMagicFixture(t *testing.T, root, rel, body string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMagicvaluesPlanwitnessFilesIgnored(t *testing.T) {
	root := t.TempDir()
	writeMagicFixture(t, root, "internal/leaf/ok_planwitness_test.go", `//go:build planwitness

package leaf

func witnessValues() []string {
	return []string{"witness-only-token", "witness-only-token", "witness-only-token"}
}
`)
	writeMagicFixture(t, root, "internal/leaf/tagged_witness.go", `//go:build planwitness

package leaf

func witnessNonTestValues() []string {
	return []string{"tagged-witness-token", "tagged-witness-token", "tagged-witness-token"}
}
`)
	writeMagicFixture(t, root, "internal/leaf/prod.go", `package leaf

func prodValues() []string {
	return []string{"repeated-prod-token", "repeated-prod-token", "repeated-prod-token"}
}
`)
	t.Chdir(root)
	occurrences, files, err := collectVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	if files != 1 {
		t.Fatalf("scanned %d files, want 1 (production file only)", files)
	}
	if len(occurrences["witness-only-token"]) != 0 {
		t.Fatalf("witness test token was scanned: %v", occurrences["witness-only-token"])
	}
	if len(occurrences["tagged-witness-token"]) != 0 {
		t.Fatalf("planwitness-tagged non-test token was scanned: %v", occurrences["tagged-witness-token"])
	}
	if len(occurrences["repeated-prod-token"]) != 3 {
		t.Fatalf("control production token count = %d, want 3", len(occurrences["repeated-prod-token"]))
	}
}
