package main

import (
	"path/filepath"
	"testing"
)

const (
	v3Module = "packages/core/src/types/i_config_service.ts"
	v3Symbol = "IConfigService"
)

func v3Inventory(item entry) inventory {
	return inventory{SchemaVersion: versionCoreL0, Area: "core-l0", Entries: []entry{item}}
}

func v3Keep() entry {
	item := baseEntry()
	item.Module = "packages/core/src/func/prompt_formatter.ts"
	item.Symbol = "formatSkillsPrompt"
	item.Kind = kindFunction
	item.Step = 5
	item.Evidence = evidence{Target: "l0.FormatSkillsPrompt"}
	return item
}

func v3Context(item entry) context {
	ctx := contextFor()
	ctx.exports.Exports = []export{{Module: item.Module, Symbol: item.Symbol}}
	return ctx
}

func TestVersion3RejectsKeptServiceInterface(t *testing.T) {
	item := v3Keep()
	item.Module = v3Module
	item.Symbol = v3Symbol
	item.Kind = kindServiceInterface
	item.Evidence = evidence{Target: "l0.ConfigService"}
	problems := validate(v3Inventory(item), v3Context(item), classify)
	if !has(problems, "service_interface cannot be keep") {
		t.Fatalf("a kept service_interface must fail: %v", problems)
	}

	item.Class = "move"
	item.Step = 0
	item.Evidence = evidence{Phase: "stage-4-runtime"}
	if problems = validate(v3Inventory(item), v3Context(item), classify); len(problems) > 0 {
		t.Fatalf("a moved service_interface must pass classify: %v", problems)
	}
}

func TestVersion3RequiresKindAndStep(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*entry)
		want   string
	}{
		{"missing kind", func(e *entry) { e.Kind = "" }, "needs a kind"},
		{"invalid kind", func(e *entry) { e.Kind = "widget" }, "invalid kind"},
		{"missing step on keep", func(e *entry) { e.Step = 0 }, "needs a step"},
		{"missing target on keep", func(e *entry) { e.Evidence.Target = "" }, "keep needs a target"},
		{"missing step on redesign", func(e *entry) {
			e.Class = classRedesign
			e.Step = 0
			e.Evidence = evidence{Replacement: "l0.EvaluatePolicy", SpecTest: "TestSpec"}
		}, "needs a step"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			item := v3Keep()
			tc.mutate(&item)
			problems := validate(v3Inventory(item), v3Context(item), classify)
			if !has(problems, tc.want) {
				t.Fatalf("want %q in %v", tc.want, problems)
			}
		})
	}
	for _, kind := range []string{kindConstant, kindEnum, kindDataType, kindFunction, kindClass} {
		item := v3Keep()
		item.Kind = kind
		if problems := validate(v3Inventory(item), v3Context(item), classify); len(problems) > 0 {
			t.Fatalf("kind %s: %v", kind, problems)
		}
	}
}

func TestVersion3RejectsConstantTargetThatDropsALetter(t *testing.T) {
	item := v3Keep()
	item.Module = "packages/core/src/types/constants.ts"
	item.Symbol = "TOKENS_PER_MTOK"
	item.Kind = kindConstant
	item.Step = 3
	item.Evidence = evidence{Target: "leaf.OkensPerMtok"}
	problems := validate(v3Inventory(item), v3Context(item), classify)
	if !has(problems, "target does not match the symbol name") {
		t.Fatalf("a mangled constant target must fail: %v", problems)
	}

	item.Evidence = evidence{Target: "leaf.TokensPerMtok"}
	if problems = validate(v3Inventory(item), v3Context(item), classify); len(problems) > 0 {
		t.Fatalf("the matching constant target must pass: %v", problems)
	}
}

func TestCoreL0InventoryClassifies(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "core-l0.json"))
	if err != nil {
		t.Fatal(err)
	}
	paths := exampleContextPaths(root)
	paths.exports = filepath.Join(dir, "core-l0_exports.json")
	ctx, err := loadContext(paths)
	if err != nil {
		t.Fatal(err)
	}
	if problems := validate(inv, ctx, classify); len(problems) > 0 {
		t.Fatalf("classify core-l0.json: %v", problems)
	}
}

func TestCoreL0EvidenceIndexMatchesInventoryShape(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "core-l0.json"))
	if err != nil {
		t.Fatal(err)
	}
	var idx evidenceIndex
	if err := decode(filepath.Join(dir, "core_l0_evidence.json"), &idx); err != nil {
		t.Fatal(err)
	}
	if idx.SchemaVersion != evidenceVersion || idx.Area != inv.Area {
		t.Fatalf("unexpected evidence header: version=%d area=%q", idx.SchemaVersion, idx.Area)
	}
	expected := expectedEvidence(inv)
	if len(idx.Entries) != len(expected) {
		t.Fatalf("evidence rows = %d, want %d", len(idx.Entries), len(expected))
	}
	seen := map[string]bool{}
	for _, row := range idx.Entries {
		id := row.Module + "#" + row.Symbol
		if seen[id] {
			t.Fatalf("duplicate evidence row %s", id)
		}
		seen[id] = true
		item, ok := expected[id]
		if !ok || row.Class != item.Class {
			t.Fatalf("mismatched evidence row %s (class=%q)", id, row.Class)
		}
	}
}

func TestCoreL0ConfigKeysAreWellFormedAndUnique(t *testing.T) {
	root := repoRoot(t)
	inv, err := loadInventory(filepath.Join(root, "port", "inventory", "core-l0.json"))
	if err != nil {
		t.Fatal(err)
	}
	owner := map[string]string{}
	for _, item := range inv.Entries {
		key := item.Evidence.ConfigKey
		if key == "" {
			continue
		}
		identity := item.Module + "#" + item.Symbol
		if !configKeyPattern.MatchString(key) {
			t.Errorf("%s: malformed config key %q", identity, key)
		}
		if first, dup := owner[key]; dup {
			t.Errorf("%s: config key %q is already owned by %s", identity, key, first)
		}
		owner[key] = identity
	}
	if len(owner) == 0 {
		t.Fatal("the inventory records no config keys")
	}
}
