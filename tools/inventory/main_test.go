package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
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
	ctx, err := loadContext(exampleContextPaths(root))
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

func v2Inventory(item entry) inventory {
	return inventory{SchemaVersion: 2, Area: "schemas", Entries: []entry{item}}
}

const (
	v2Module = "packages/schemas/src/config.ts"
	v2Symbol = "ConfigSchema"
)

func v2Keep() entry {
	item := baseEntry()
	item.Module = v2Module
	item.Symbol = v2Symbol
	item.Evidence = evidence{Decoder: "config.ConfigSchema"}
	item.UnknownKeys = "strict"
	item.Step = 7
	return item
}

func v2Context() context {
	ctx := contextFor()
	ctx.exports.Exports = []export{{Module: v2Module, Symbol: v2Symbol}}
	return ctx
}

func TestVersion2KeepEntryNeedsADecoderNotASuite(t *testing.T) {
	item := v2Keep()
	item.Evidence = evidence{Suite: "acceptance-bullets"}
	if problems := validate(v2Inventory(item), v2Context(), classify); !has(problems, "keep needs a decoder") {
		t.Fatalf("a suite is not evidence of a version 2 keep entry: %v", problems)
	}
	item.Evidence = evidence{Decoder: "not a key"}
	if problems := validate(v2Inventory(item), v2Context(), classify); !has(problems, "invalid decoder") {
		t.Fatalf("a malformed decoder name: %v", problems)
	}
	item.Evidence = evidence{Decoder: "plan_schema.PlanSchema"}
	if problems := validate(v2Inventory(item), v2Context(), classify); len(problems) > 0 {
		t.Fatalf("a decoder name: %v", problems)
	}
}

func TestVersion2KeepEntryRequiresUnknownKeysAndStep(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*entry)
		want   string
	}{
		{"missing unknown_keys", func(e *entry) { e.UnknownKeys = "" }, "keep needs unknown_keys"},
		{"invalid unknown_keys", func(e *entry) { e.UnknownKeys = "loose" }, "invalid unknown_keys"},
		{"missing step", func(e *entry) { e.Step = 0 }, "needs a step"},
		{"negative step", func(e *entry) { e.Step = -1 }, "needs a step"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := v2Keep()
			tc.mutate(&item)
			problems := validate(v2Inventory(item), v2Context(), classify)
			if !has(problems, tc.want) {
				t.Fatalf("want %q in %v", tc.want, problems)
			}
		})
	}
	for _, mode := range []string{"strict", "strip", "passthrough", "not_applicable"} {
		item := v2Keep()
		item.UnknownKeys = mode
		if problems := validate(v2Inventory(item), v2Context(), classify); len(problems) > 0 {
			t.Fatalf("%s: %v", mode, problems)
		}
	}
}

func TestVersion2DecoderNamesAreUnique(t *testing.T) {
	first := v2Keep()
	second := v2Keep()
	second.Module = "packages/schemas/src/other.ts"
	ctx := v2Context()
	ctx.exports.Exports = append(ctx.exports.Exports, export{Module: second.Module, Symbol: second.Symbol})
	inv := inventory{SchemaVersion: 2, Area: "schemas", Entries: []entry{first, second}}
	if problems := validate(inv, ctx, classify); !has(problems, "duplicate decoder") {
		t.Fatalf("two entries with one decoder: %v", problems)
	}
}

func TestVersion2RedesignEntryRequiresStep(t *testing.T) {
	item := baseEntry()
	item.Class = "redesign"
	item.Evidence = evidence{Replacement: "Run", SpecTest: "TestSpec"}
	if problems := validate(v2Inventory(item), v2Context(), classify); !has(problems, "needs a step") {
		t.Fatalf("missing step: %v", problems)
	}
	item.Step = 10
	if problems := validate(v2Inventory(item), contextFor(), classify); len(problems) > 0 {
		t.Fatalf("redesign with step: %v", problems)
	}
}

func TestVersion2OmitAndMoveNeedNoStep(t *testing.T) {
	omit := baseEntry()
	omit.Class = "omit"
	omit.Evidence = evidence{Disposition: "no caller"}
	if problems := validate(v2Inventory(omit), contextFor(), classify); len(problems) > 0 {
		t.Fatalf("omit: %v", problems)
	}
	move := baseEntry()
	move.Class = "move"
	move.Evidence = evidence{Phase: "phase-247"}
	if problems := validate(v2Inventory(move), contextFor(), classify); len(problems) > 0 {
		t.Fatalf("move: %v", problems)
	}
}

func TestExampleInventoryVersion1StillClassifies(t *testing.T) {
	root := repoRoot(t)
	inv, err := loadInventory(filepath.Join(root, "port", "inventory", "example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.SchemaVersion != 1 {
		t.Fatalf("example inventory version = %d, want 1", inv.SchemaVersion)
	}
	if problems := validate(inv, contextFor(), classify); len(problems) > 0 {
		t.Fatalf("version 1 entry without v2 fields: %v", problems)
	}
}

func TestUnsupportedVersionIsRejected(t *testing.T) {
	inv := validInventory(baseEntry())
	inv.SchemaVersion = 4
	if problems := validate(inv, contextFor(), classify); !has(problems, "unsupported schema version") {
		t.Fatalf("version 4: %v", problems)
	}
}

func TestSchemasInventoryListsEveryExportOnce(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "schemas.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := loadContext(schemaContextPaths(root, filepath.Join(dir, "schema_evidence.json"),
		filepath.Join(root, "internal", "schemas", "testdata", "sensitivity", "harness_schemas.json")))
	if err != nil {
		t.Fatal(err)
	}
	if inv.SchemaVersion != 2 {
		t.Fatalf("schemas inventory version = %d, want 2", inv.SchemaVersion)
	}
	if problems := validate(inv, ctx, classify); len(problems) > 0 {
		t.Fatalf("classify: %v", problems)
	}
	seen := map[string]bool{}
	for _, item := range ctx.exports.Exports {
		identity := item.Module + "#" + item.Symbol
		if seen[identity] {
			t.Fatalf("export list repeats %s", identity)
		}
		seen[identity] = true
	}
	if len(inv.Entries) != len(ctx.exports.Exports) {
		t.Fatalf("entries = %d, exports = %d", len(inv.Entries), len(ctx.exports.Exports))
	}
}

func TestCloseFailsWhenAKeepEntryHasNoDecoder(t *testing.T) {
	item := v2Keep()
	item.Evidence = evidence{Decoder: "missing_module.MissingSchema"}
	ctx := v2Context()
	if problems := validate(v2Inventory(item), ctx, classify); len(problems) > 0 {
		t.Fatalf("classify must not require a registered decoder: %v", problems)
	}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "no registered decoder") {
		t.Fatalf("close must fail when a v2 keep entry has no decoder: %v", problems)
	}
}

func TestCloseAcceptsTheSchemasInventory(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "schemas.json"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, err := loadContext(schemaContextPaths(root, filepath.Join(dir, "schema_evidence.json"),
		filepath.Join(root, "internal", "schemas", "testdata", "sensitivity", "harness_schemas.json")))
	if err != nil {
		t.Fatal(err)
	}
	if problems := validate(inv, ctx, closeMode); len(problems) > 0 {
		t.Fatalf("close schemas.json failed (%d problems): %v", len(problems), problems)
	}
}

func TestExampleInventoryVersion1StillCloses(t *testing.T) {
	root := repoRoot(t)
	inv, err := loadInventory(filepath.Join(root, "port", "inventory", "example.json"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.SchemaVersion != 1 {
		t.Fatalf("example inventory version = %d, want 1", inv.SchemaVersion)
	}
	if problems := validate(inv, contextFor(), closeMode); len(problems) > 0 {
		t.Fatalf("version 1 entry must close without decoder resolution: %v", problems)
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

func TestCloseRejectsDecoderAssignedToTheWrongIdentity(t *testing.T) {
	item := v2Keep()
	item.Evidence = evidence{Decoder: "plan_schema.PlanSchema"}
	problems := validate(v2Inventory(item), v2Context(), closeMode)
	if !has(problems, "not the canonical decoder") {
		t.Fatalf("a registered decoder of another identity must fail closure: %v", problems)
	}
}

func exampleContextPaths(root string) contextPaths {
	dir := filepath.Join(root, "port", "inventory")
	return contextPaths{
		exports: filepath.Join(dir, "reference_exports.json"),
		suites:  filepath.Join(dir, "suites.json"),
		phases:  filepath.Join(dir, "phases.json"),
		replay:  filepath.Join(dir, "replay.json"),
		results: filepath.Join(dir, "specs.json"),
	}
}

func schemaContextPaths(root, evidence, harness string) contextPaths {
	dir := filepath.Join(root, "port", "inventory")
	return contextPaths{
		exports:  filepath.Join(dir, "schemas_exports.json"),
		suites:   filepath.Join(dir, "suites.json"),
		phases:   filepath.Join(dir, "phases.json"),
		replay:   filepath.Join(dir, "replay.json"),
		results:  filepath.Join(dir, "specs.json"),
		evidence: evidence,
		tests:    filepath.Join(root, "internal", "schemas"),
		harness:  harness,
	}
}

func evidenceContext(rows ...evidenceRow) context {
	ctx := v2Context()
	ctx.evidenceLoaded = true
	ctx.evidence = evidenceIndex{SchemaVersion: evidenceVersion, Area: "schemas", Entries: rows}
	ctx.harnessLoaded = true
	ctx.harnessTyped = map[string]bool{"config.ConfigSchema": true}
	ctx.harnessReal = map[string]bool{}
	return ctx
}

func keepEvidenceRow(item entry) evidenceRow {
	return evidenceRow{
		Module: item.Module, Symbol: item.Symbol, Class: classKeep, Decoder: "config.ConfigSchema",
		Oracle: oracleFieldSensitivity, Positive: []string{"TestKeptDecoderFieldSensitivity"},
	}
}

func TestCloseRejectsMissingEvidenceRow(t *testing.T) {
	ctx := evidenceContext()
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(v2Keep()), ctx, closeMode); !has(problems, "has no evidence row") {
		t.Fatalf("missing evidence: %v", problems)
	}
}

func TestCloseRejectsEmptyEvidenceIndex(t *testing.T) {
	ctx := v2Context()
	ctx.evidenceLoaded = true
	ctx.evidence = evidenceIndex{}
	problems := validate(v2Inventory(v2Keep()), ctx, closeMode)
	if !has(problems, "unsupported evidence schema version") || !has(problems, "has no evidence row") {
		t.Fatalf("an empty index must fail on its version and its rows: %v", problems)
	}
}

func TestCloseRejectsEvidenceFromAnotherArea(t *testing.T) {
	item := v2Keep()
	ctx := evidenceContext(keepEvidenceRow(item))
	ctx.evidence.Area = "other"
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "evidence area") {
		t.Fatalf("an evidence file for another area: %v", problems)
	}
}

func TestCloseRejectsAForeignEvidenceVersion(t *testing.T) {
	item := v2Keep()
	ctx := evidenceContext(keepEvidenceRow(item))
	ctx.evidence.SchemaVersion = 2
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "unsupported evidence schema version") {
		t.Fatalf("an evidence file of another version: %v", problems)
	}
}

func TestCloseRejectsUnknownEvidenceTest(t *testing.T) {
	item := v2Keep()
	ctx := evidenceContext(evidenceRow{
		Module: item.Module, Symbol: item.Symbol, Class: classKeep, Decoder: "config.ConfigSchema",
		Oracle: oracleFieldSensitivity, Positive: []string{"TestMissing"},
	})
	ctx.tests = map[string]bool{}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "unknown test TestMissing") {
		t.Fatalf("an evidence name that no test defines: %v", problems)
	}
}

func TestCloseRejectsDuplicateEvidenceRow(t *testing.T) {
	item := v2Keep()
	row := keepEvidenceRow(item)
	ctx := evidenceContext(row, row)
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "duplicate evidence row") {
		t.Fatalf("a duplicate evidence row: %v", problems)
	}
}

func TestCloseRejectsEvidenceWithAMismatchedClass(t *testing.T) {
	item := v2Keep()
	row := keepEvidenceRow(item)
	row.Class = classRedesign
	ctx := evidenceContext(row)
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "does not match") {
		t.Fatalf("an evidence class that differs from the inventory: %v", problems)
	}
}

func TestCloseRejectsEvidenceForAnUnknownIdentity(t *testing.T) {
	ctx := evidenceContext(evidenceRow{
		Module: "packages/schemas/src/other.ts", Symbol: "Other", Class: classKeep,
		Decoder: "other.Other", Oracle: oracleFieldSensitivity,
		Positive: []string{"TestKeptDecoderFieldSensitivity"},
	})
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(v2Keep()), ctx, closeMode); !has(problems, "unknown identity") {
		t.Fatalf("an evidence row for a non-frozen identity: %v", problems)
	}
}

func TestCloseRejectsStaleRedesignSpecTest(t *testing.T) {
	item := baseEntry()
	item.Class = classRedesign
	item.Evidence = evidence{Replacement: "Run", SpecTest: "TestSpec"}
	ctx := evidenceContext(evidenceRow{
		Module: item.Module, Symbol: item.Symbol, Class: classRedesign,
		Replacement: "Run", SpecTest: "TestSpec",
	})
	ctx.tests = map[string]bool{}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "does not exist") {
		t.Fatalf("a spec test name that no test defines must fail closure: %v", problems)
	}
}

func TestCloseRejectsANonPropertyRowWithoutAReason(t *testing.T) {
	item := v2Keep()
	row := keepEvidenceRow(item)
	row.Oracle = oracleExample
	row.Mentions = "config.ConfigSchema"
	ctx := evidenceContext(row)
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	ctx.testBodies = map[string]string{"TestKeptDecoderFieldSensitivity": "config.ConfigSchema"}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "needs a reason") {
		t.Fatalf("a non-property row without a reason: %v", problems)
	}
}

func TestCloseRejectsAFieldRowWithoutAHarnessTest(t *testing.T) {
	item := v2Keep()
	row := keepEvidenceRow(item)
	row.Positive = []string{"TestRealConfigurationFilesDecode"}
	ctx := evidenceContext(row)
	ctx.tests = map[string]bool{"TestRealConfigurationFilesDecode": true}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "needs a harness test") {
		t.Fatalf("a field-sensitivity row without a harness test: %v", problems)
	}
}

func TestNonFieldEvidenceNeedsAMentionedTest(t *testing.T) {
	item := v2Keep()
	row := keepEvidenceRow(item)
	row.Oracle = oracleExample
	row.Reason = "a TOML front door"
	row.Positive = []string{"TestRunStateTransitionTableIsClosed"}
	ctx := evidenceContext(row)
	ctx.harnessTyped = map[string]bool{}
	ctx.tests = map[string]bool{"TestRunStateTransitionTableIsClosed": true}
	ctx.testBodies = map[string]string{"TestRunStateTransitionTableIsClosed": "unrelated body"}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "mentions") {
		t.Fatalf("an unrelated test must not stand as evidence: %v", problems)
	}
	ctx.testBodies = map[string]string{"TestRunStateTransitionTableIsClosed": "config.ConfigSchema"}
	if problems := validate(v2Inventory(item), ctx, closeMode); len(problems) > 0 {
		t.Fatalf("a test that names the decoder must pass: %v", problems)
	}
}

func TestGoTestNamesRejectsAMissingDirectory(t *testing.T) {
	if _, _, err := goTestNames(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("a missing test directory must fail")
	}
}

func TestGoTestNamesRejectsAnEmptyDirectory(t *testing.T) {
	if _, _, err := goTestNames(t.TempDir()); err == nil {
		t.Fatal("a test directory without test files must fail")
	}
}

func TestEmptyEvidenceIndexFailsClosure(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "schemas.json"))
	if err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(t.TempDir(), "evidence.json")
	if writeErr := os.WriteFile(empty, []byte("{}\n"), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	ctx, err := loadContext(schemaContextPaths(root, empty,
		filepath.Join(root, "internal", "schemas", "testdata", "sensitivity", "harness_schemas.json")))
	if err != nil {
		t.Fatal(err)
	}
	if problems := validate(inv, ctx, closeMode); !has(problems, "has no evidence row") {
		t.Fatalf("an empty evidence index must fail closure: %v", problems)
	}
}

func TestCloseRejectsAFieldRowMissingFromTheHarness(t *testing.T) {
	item := v2Keep()
	ctx := evidenceContext(keepEvidenceRow(item))
	ctx.harnessTyped = map[string]bool{}
	ctx.harnessReal = map[string]bool{}
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	if problems := validate(v2Inventory(item), ctx, closeMode); !has(problems, "not in the harness manifest") {
		t.Fatalf("a field row without a manifest entry: %v", problems)
	}
}

func TestCloseRejectsAHarnessEntryWithoutEvidence(t *testing.T) {
	ctx := evidenceContext()
	ctx.harnessTyped = map[string]bool{"config.ConfigSchema": true}
	ctx.tests = map[string]bool{"TestKeptDecoderFieldSensitivity": true}
	problems := validate(v2Inventory(v2Keep()), ctx, closeMode)
	if !has(problems, "has no field-sensitivity evidence") {
		t.Fatalf("a manifest entry without a field row: %v", problems)
	}
}

func TestCloseRejectsTheWrongHarnessTestForAKind(t *testing.T) {
	item := v2Keep()
	row := keepEvidenceRow(item)
	row.Positive = []string{"TestRealFileFieldSensitivity"}
	ctx := evidenceContext(row)
	ctx.harnessTyped = map[string]bool{"config.ConfigSchema": true}
	ctx.harnessReal = map[string]bool{}
	ctx.tests = map[string]bool{"TestRealFileFieldSensitivity": true}
	problems := validate(v2Inventory(item), ctx, closeMode)
	if !has(problems, "typed subject needs TestKeptDecoderFieldSensitivity") {
		t.Fatalf("a typed subject with the real-file test: %v", problems)
	}
}

func TestLoadContextRejectsAMissingHarness(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "schemas.json"))
	if err != nil {
		t.Fatal(err)
	}
	_ = inv
	_, err = loadContext(schemaContextPaths(root, filepath.Join(dir, "schema_evidence.json"),
		filepath.Join(t.TempDir(), "missing.json")))
	if err == nil {
		t.Fatal("a missing harness manifest must fail")
	}
}

func TestEventInventoryClose(t *testing.T) {
	exportsPath := "../../port/inventory/domain_events_exports.json"
	phasesPath := "../../port/inventory/phases.json"
	valid, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	if problems := validateDomainEvents(valid, exportsPath, phasesPath); len(problems) != 0 {
		t.Fatalf("committed inventory: %v", problems)
	}
	exports, err := loadDomainEventExports(exportsPath)
	if err != nil {
		t.Fatal(err)
	}
	inventedExports := append(slices.Clone(exports.Events),
		domainEventExport{Key: "InventedEvent", Value: "zz.invented.event"})
	inventedPath := filepath.Join(t.TempDir(), "domain_events_exports.json")
	rawExports, err := json.Marshal(domainEventExports{Events: inventedExports})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inventedPath, rawExports, 0o600); err != nil {
		t.Fatal(err)
	}
	if problems := validateDomainEvents(valid, inventedPath, phasesPath); !strings.Contains(
		strings.Join(problems, "\n"), "missing value zz.invented.event",
	) {
		t.Fatalf("invented export passed: %v", problems)
	}
	for name, want := range map[string]string{
		"domain_events_missing_value.json":   "missing value journal.integrity.failed",
		"domain_events_duplicate_value.json": "duplicate value journal.integrity.verified",
		"domain_events_unknown_class.json":   "unknown class archive for journal.integrity.verified",
		"domain_events_non_keep_reason.json": "non-keep value journal.integrity.verified needs a reason",
	} {
		inv, err := loadDomainEvents("testdata/" + name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		problems := validateDomainEvents(inv, exportsPath, phasesPath)
		if !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Errorf("%s: %v, want %q", name, problems, want)
		}
	}
	assertKeepNeedsDeclaration(t, "domain-events", keptEvents(valid))
	falseKeep := valid
	falseKeep.Entries = append([]domainEventEntry{}, valid.Entries...)
	index := slices.IndexFunc(falseKeep.Entries, func(entry domainEventEntry) bool {
		return entry.Class == storageClassMove && !slices.Contains(keptEvents(valid), entry.Value)
	})
	falseKeep.Entries[index].Class = classKeep
	falseKeep.Entries[index].Value = "zz.not.implemented"
	got := missingDeclarations("../..", "domain-events", keptEvents(falseKeep))
	if !slices.Equal(got, []string{"domain-events: keep zz.not.implemented has no Go declaration"}) {
		t.Fatalf("false keep: %v", got)
	}
}

func TestWitnessFilesDoNotSupplyEvidence(t *testing.T) {
	root := t.TempDir()
	writeFixture := func(rel, body string) {
		t.Helper()
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeFixture("internal/leaf/prod.go", "package leaf\n\nconst KeptProd = \"prod.kept.event\"\n")
	writeFixture("internal/leaf/witness_tagged.go",
		"//go:build planwitness\n\npackage leaf\n\nconst WitnessOnly = \"witness.only.event\"\n")
	writeFixture("internal/leaf/copyright_witness.go",
		"/* Copyright */\n//go:build planwitness\n\npackage leaf\n\n"+
			"const CopyrightOnly = \"copyright.only.event\"\n")
	writeFixture("internal/leaf/leading_witness.go",
		" //go:build planwitness\n\npackage leaf\n\nconst LeadingOnly = \"leading.only.event\"\n")
	writeFixture("internal/leaf/chained_witness.go",
		"/* a */ /* b\n*/\n//go:build planwitness\n\npackage leaf\n\n"+
			"const ChainedOnly = \"chained.only.event\"\n")
	writeFixture("internal/leaf/commented_control.go",
		"/*\n//go:build planwitness\n*/\n\npackage leaf\n\n"+
			"const CommentedControl = \"commented.control.event\"\n")
	writeFixture("internal/leaf/ordinary_test.go",
		"package leaf\n\nimport \"testing\"\n\nfunc TestOrdinaryControl(t *testing.T) {}\n")
	writeFixture("internal/leaf/caller_planwitness_test.go",
		"//go:build planwitness\n\npackage leaf\n\nimport \"testing\"\n\n"+
			"func TestWitnessOnlyEvidence(t *testing.T) {}\n")
	writeFixture("internal/leaf/copyright_caller_test.go",
		"/* Copyright */\n//go:build planwitness\n\npackage leaf\n\nimport \"testing\"\n\n"+
			"func TestCopyrightWitnessEvidence(t *testing.T) {}\n")
	writeFixture("internal/leaf/leading_caller_test.go",
		" //go:build planwitness\n\npackage leaf\n\nimport \"testing\"\n\n"+
			"func TestLeadingWitnessEvidence(t *testing.T) {}\n")
	writeFixture("internal/leaf/chained_caller_test.go",
		"/* a */ /* b\n*/\n//go:build planwitness\n\npackage leaf\n\nimport \"testing\"\n\n"+
			"func TestChainedWitnessEvidence(t *testing.T) {}\n")
	writeFixture("internal/leaf/commented_control_test.go",
		"/*\n//go:build planwitness\n*/\n\npackage leaf\n\nimport \"testing\"\n\n"+
			"func TestCommentedControlEvidence(t *testing.T) {}\n")
	writeFixture("cmd/exaix/main.go", "package main\n\nfunc main() {}\n")

	names, _, err := goTestNames(filepath.Join(root, "internal", "leaf"))
	if err != nil {
		t.Fatal(err)
	}
	if !names["TestOrdinaryControl"] {
		t.Fatalf("ordinary test control missing from goTestNames: %v", names)
	}
	if !names["TestCommentedControlEvidence"] {
		t.Fatalf("block-comment control test missing from goTestNames: %v", names)
	}
	for _, name := range []string{
		"TestWitnessOnlyEvidence",
		"TestCopyrightWitnessEvidence",
		"TestLeadingWitnessEvidence",
		"TestChainedWitnessEvidence",
	} {
		if names[name] {
			t.Fatalf("witness test name %q leaked into goTestNames: %v", name, names)
		}
	}

	problems := missingDeclarations(root, "domain-events", []string{
		"prod.kept.event",
		"witness.only.event",
		"copyright.only.event",
		"leading.only.event",
		"chained.only.event",
		"commented.control.event",
	})
	want := []string{
		"domain-events: keep witness.only.event has no Go declaration",
		"domain-events: keep copyright.only.event has no Go declaration",
		"domain-events: keep leading.only.event has no Go declaration",
		"domain-events: keep chained.only.event has no Go declaration",
	}
	if !slices.Equal(problems, want) {
		t.Fatalf("missingDeclarations = %v, want %v", problems, want)
	}
}
