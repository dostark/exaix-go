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
	writeMagicFixture(t, root, "internal/leaf/copyright_witness.go", `/* Copyright */
//go:build planwitness

package leaf

func copyrightValues() []string {
	return []string{"copyright-witness-token", "copyright-witness-token", "copyright-witness-token"}
}
`)
	writeMagicFixture(t, root, "internal/leaf/leading_witness.go", ` //go:build planwitness

package leaf

func leadingValues() []string {
	return []string{"leading-witness-token", "leading-witness-token", "leading-witness-token"}
}
`)
	writeMagicFixture(t, root, "internal/leaf/chained_witness.go", `/* a */ /* b
*/
//go:build planwitness

package leaf

func chainedValues() []string {
	return []string{"chained-witness-token", "chained-witness-token", "chained-witness-token"}
}
`)
	writeMagicFixture(t, root, "internal/leaf/commented.go", `/*
//go:build planwitness
*/

package leaf

func commentedValues() []string {
	return []string{"commented-control-token", "commented-control-token", "commented-control-token"}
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
	if files != 2 {
		t.Fatalf("scanned %d files, want 2 (production and block-comment control only)", files)
	}
	for _, token := range []string{
		"witness-only-token",
		"tagged-witness-token",
		"copyright-witness-token",
		"leading-witness-token",
		"chained-witness-token",
	} {
		if len(occurrences[token]) != 0 {
			t.Fatalf("witness token %q was scanned: %v", token, occurrences[token])
		}
	}
	if len(occurrences["commented-control-token"]) != 3 {
		t.Fatalf("block-comment control token count = %d, want 3", len(occurrences["commented-control-token"]))
	}
	if len(occurrences["repeated-prod-token"]) != 3 {
		t.Fatalf("control production token count = %d, want 3", len(occurrences["repeated-prod-token"]))
	}
}

func TestMagicvaluesSkipsVerified(t *testing.T) {
	root := t.TempDir()
	verifiedModel := "internal/verified/reachability/ReachabilityModel/ReachabilityModel.go"
	writeMagicFixture(t, root, verifiedModel, `package ReachabilityModel

func values() []string {
	return []string{
		"null", "null", "null", "null", "null",
		"null", "null", "null", "null", "null",
	}
}
`)
	writeMagicFixture(t, root, "internal/leaf/control.go", `package leaf

func values() []string {
	return []string{"null", "null"}
}
`)
	t.Chdir(root)
	occurrences, files, err := collectVocabulary()
	if err != nil {
		t.Fatal(err)
	}
	if files != 1 {
		t.Fatalf("scanned %d files, want 1 (control only)", files)
	}
	if len(occurrences["null"]) != 2 {
		t.Fatalf("verified literal was scanned: %v", occurrences["null"])
	}
	if reportVocabulary(occurrences) {
		t.Fatal("magic values reported a finding caused by a verified literal")
	}
}
