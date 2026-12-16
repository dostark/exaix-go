package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/schemas"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func committed(t *testing.T) document {
	t.Helper()
	value, err := load(filepath.Join(repoRoot(t), "port", "decisions", "parser_cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestCommittedCases(t *testing.T) {
	if err := run(committed(t)); err != nil {
		t.Fatal(err)
	}
}

func find(cases document, id string) testCase {
	for _, item := range cases.Cases {
		if item.ID == id {
			return item
		}
	}
	return testCase{}
}

func TestSeededScalarCoercion(t *testing.T) {
	item := find(committed(t), "yaml-float")
	item.Expected.Kind = "string"
	raw, _ := json.Marshal("1.5")
	item.Expected.Value = raw
	if err := run(document{Cases: []testCase{item}}); err == nil {
		t.Fatal("coercion accepted")
	}
}

func TestDifferentErrorCategory(t *testing.T) {
	item := find(committed(t), "yaml-invalid")
	item.Expected.Error = "semantic"
	if err := run(document{Cases: []testCase{item}}); err == nil {
		t.Fatal("different error category accepted")
	}
}

func TestReplaySeparatesLimitsFromSyntax(t *testing.T) {
	t.Parallel()
	item := find(committed(t), "yaml-invalid")
	item.Input = strings.Repeat(" ", schemas.MaxDocumentBytes+1)
	if err := run(document{Cases: []testCase{item}}); err == nil {
		t.Fatal("replay counted an input limit error as a syntax error")
	}
}

func TestUnapprovedDifference(t *testing.T) {
	item := find(committed(t), "yaml-yes")
	raw, _ := json.Marshal("no")
	item.Expected.Value = raw
	if err := run(document{Cases: []testCase{item}}); err == nil {
		t.Fatal("unapproved difference accepted")
	}
}

func TestMissingAndNullAreDistinct(t *testing.T) {
	null := expected{Kind: "null"}
	if err := compare(null, value{Kind: "absent"}); err == nil {
		t.Fatal("null matched absent")
	}
	if err := compare(null, value{Kind: "null"}); err != nil {
		t.Fatal(err)
	}
}

func TestD28NeedsReference(t *testing.T) {
	item := find(committed(t), "yaml-octal")
	item.Reference = reference{}
	if err := run(document{Cases: []testCase{item}}); err == nil {
		t.Fatal("D28 case without reference accepted")
	}
}

func TestGlobAndRegexDivergenceCases(t *testing.T) {
	doc := committed(t)
	counts := map[string]int{}
	divergent := map[string]bool{}
	for _, item := range doc.Cases {
		counts[item.Parser]++
		if item.D28 {
			divergent[item.ID] = true
		}
	}
	if counts["glob"] < 10 || counts["regex"] < 3 {
		t.Fatalf("glob/regex cases = %v, want complete dialect coverage", counts)
	}
	for _, id := range []string{
		"glob-nested-brace", "glob-extended-at", "glob-extended-bang", "glob-extended-plus",
		"glob-extended-star", "glob-extended-question", "regex-bre-group", "regex-invalid",
	} {
		if !divergent[id] {
			t.Fatalf("case %s is not recorded as a divergence", id)
		}
	}
	// Replay only the glob and regex cases through the same runner.
	filtered := document{SchemaVersion: doc.SchemaVersion, Cases: make([]testCase, 0)}
	for _, item := range doc.Cases {
		if item.Parser == "glob" || item.Parser == "regex" {
			filtered.Cases = append(filtered.Cases, item)
		}
	}
	if err := run(filtered); err != nil {
		t.Fatal(err)
	}
}
