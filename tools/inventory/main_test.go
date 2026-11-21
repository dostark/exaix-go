package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func baseEntry() entry {
	return entry{
		Module:         "packages/core/src/planning/delegate_brief.ts",
		Symbol:         "parseAcceptanceFromContent",
		Class:          "keep",
		FactoryConcept: "contract",
		Reason:         "The parser is the reference.",
		Callers:        []string{"packages/core/src/planning/plan_executor.ts"},
		Evidence:       evidence{Suite: "acceptance-bullets"},
	}
}

func contextFor() context {
	return context{
		exports: exports{Exports: []export{{Module: baseEntry().Module, Symbol: baseEntry().Symbol}}},
		suites:  map[string]bool{"acceptance-bullets": true},
		phases:  map[string]bool{"phase-247": true},
		replays: map[string]replay{"acceptance-bullets": {OK: true, Digest: strings.Repeat("a", 64)}},
		specs:   map[string]bool{"TestSpec": true},
	}
}

func validInventory(item entry) inventory {
	return inventory{SchemaVersion: 1, Area: "test", Entries: []entry{item}}
}

func has(problems []string, fragment string) bool {
	for _, problem := range problems {
		if strings.Contains(problem, fragment) {
			return true
		}
	}
	return false
}

func TestValidClassifyAndClose(t *testing.T) {
	inv := validInventory(baseEntry())
	ctx := contextFor()
	if problems := validate(inv, ctx, classify); len(problems) > 0 {
		t.Fatalf("classify: %v", problems)
	}
	if problems := validate(inv, ctx, closeMode); len(problems) > 0 {
		t.Fatalf("close: %v", problems)
	}
}

func TestDuplicateAndExportCoverage(t *testing.T) {
	item := baseEntry()
	inv := inventory{SchemaVersion: 1, Area: "test", Entries: []entry{item, item}}
	if problems := validate(inv, contextFor(), classify); !has(problems, "duplicate entry") {
		t.Fatalf("missing duplicate: %v", problems)
	}
	inv = validInventory(item)
	ctx := contextFor()
	ctx.exports.Exports = append(ctx.exports.Exports, export{Module: "other.ts", Symbol: "Other"})
	if problems := validate(inv, ctx, classify); !has(problems, "missing inventory entry") {
		t.Fatalf("missing coverage: %v", problems)
	}
	item.Symbol = "Unknown"
	problems := validate(validInventory(item), contextFor(), classify)
	if !has(problems, "not in the frozen export list") {
		t.Fatalf("missing export check: %v", problems)
	}
}

func TestInvalidClassAndEvidence(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*entry)
		want   string
	}{
		{"class", func(item *entry) { item.Class = "other" }, "invalid class"},
		{"keep", func(item *entry) { item.Evidence.Suite = "" }, "keep needs a suite"},
		{"redesign", func(item *entry) { item.Class = "redesign" }, "redesign needs"},
		{"spec", func(item *entry) {
			item.Class = "redesign"
			item.Evidence.Replacement = "x"
			item.Evidence.SpecTest = "TestSpec"
		}, ""},
		{"omit", func(item *entry) { item.Class = "omit" }, "omit needs"},
		{"move", func(item *entry) { item.Class = "move" }, "move needs"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			item := baseEntry()
			test.mutate(&item)
			problems := validate(validInventory(item), contextFor(), classify)
			if test.want == "" {
				if len(problems) > 0 {
					t.Fatalf("unexpected: %v", problems)
				}
				return
			}
			if !has(problems, test.want) {
				t.Fatalf("want %q in %v", test.want, problems)
			}
		})
	}
}

func TestEmptyCallersNeedAudit(t *testing.T) {
	item := baseEntry()
	item.Callers = nil
	if problems := validate(validInventory(item), contextFor(), classify); !has(problems, "empty callers") {
		t.Fatalf("missing audit: %v", problems)
	}
	item.Audit = &audit{Roots: []string{"packages/core"}, Lookup: "export scan"}
	if problems := validate(validInventory(item), contextFor(), classify); len(problems) > 0 {
		t.Fatalf("audited empty callers rejected: %v", problems)
	}
}

func TestMoveTargetAndPlannedEvidence(t *testing.T) {
	item := baseEntry()
	item.Class = "move"
	item.Evidence.Phase = "phase-999"
	if problems := validate(validInventory(item), contextFor(), classify); len(problems) > 0 {
		t.Fatalf("classify should accept planned move: %v", problems)
	}
	if problems := validate(validInventory(item), contextFor(), closeMode); !has(problems, "does not exist") {
		t.Fatalf("close should reject missing move target: %v", problems)
	}
	item = baseEntry()
	ctx := contextFor()
	ctx.replays = map[string]replay{}
	if problems := validate(validInventory(item), ctx, classify); len(problems) > 0 {
		t.Fatalf("classify should accept planned keep: %v", problems)
	}
	if problems := validate(validInventory(item), ctx, closeMode); !has(problems, "no verified replay") {
		t.Fatalf("close should reject planned keep: %v", problems)
	}
}

func TestRedesignClose(t *testing.T) {
	item := baseEntry()
	item.Class = "redesign"
	item.Evidence = evidence{Replacement: "new-parser", SpecTest: "TestSpec"}
	ctx := contextFor()
	if problems := validate(validInventory(item), ctx, classify); len(problems) > 0 {
		t.Fatalf("classify: %v", problems)
	}
	ctx.specs = map[string]bool{}
	if problems := validate(validInventory(item), ctx, closeMode); !has(problems, "has not passed") {
		t.Fatalf("close: %v", problems)
	}
}

func TestCommittedExample(t *testing.T) {
	root := repoRoot(t)
	inv, err := loadInventory(filepath.Join(root, "port", "inventory", "example.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := loadContext(
		filepath.Join(root, "port", "inventory", "reference_exports.json"),
		filepath.Join(root, "port", "inventory", "suites.json"),
		filepath.Join(root, "port", "inventory", "phases.json"),
		filepath.Join(root, "port", "inventory", "replay.json"),
		filepath.Join(root, "port", "inventory", "specs.json"),
	)
	if err != nil {
		t.Fatal(err)
	}
	if problems := validate(inv, ctx, classify); len(problems) > 0 {
		t.Fatalf("classify: %v", problems)
	}
	if problems := validate(inv, ctx, closeMode); len(problems) > 0 {
		t.Fatalf("close: %v", problems)
	}
}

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
