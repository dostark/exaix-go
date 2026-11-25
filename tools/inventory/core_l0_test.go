package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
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

// completedCoreL0Steps lists the steps whose kept targets must exist in the Go tree.
func completedCoreL0Steps() map[int]bool {
	return map[int]bool{3: true, 4: true, 5: true, 6: true, 7: true, 8: true, 9: true, 10: true}
}

func declaredNames(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			collectDeclNames(decl, names)
		}
	}
	return names
}

func collectDeclNames(decl ast.Decl, names map[string]bool) {
	switch typed := decl.(type) {
	case *ast.FuncDecl:
		if typed.Recv == nil {
			names[typed.Name.Name] = true
		}
	case *ast.GenDecl:
		for _, spec := range typed.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				names[s.Name.Name] = true
			case *ast.ValueSpec:
				for _, name := range s.Names {
					names[name.Name] = true
				}
			}
		}
	}
}

func TestCoreL0KeptTargetsExistForCompletedSteps(t *testing.T) {
	root := repoRoot(t)
	inv, err := loadInventory(filepath.Join(root, "port", "inventory", "core-l0.json"))
	if err != nil {
		t.Fatal(err)
	}
	trees := map[string]map[string]bool{
		"leaf": declaredNames(t, filepath.Join(root, "internal", "leaf")),
		"l0":   declaredNames(t, filepath.Join(root, "internal", "core", "l0")),
	}
	checked := 0
	for _, item := range inv.Entries {
		if item.Class != classKeep || !completedCoreL0Steps()[item.Step] {
			continue
		}
		pkg, name, ok := strings.Cut(item.Evidence.Target, ".")
		if !ok || !trees[pkg][name] {
			t.Errorf("%s#%s: target %s is not declared", item.Module, item.Symbol, item.Evidence.Target)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no completed kept entry was checked")
	}
}

// declaredTestNames returns the names of the test and fuzz functions of a directory.
func declaredTestNames(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, file := range files {
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range parsed.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil {
				names[fn.Name.Name] = true
			}
		}
	}
	return names
}

func TestCoreL0RedesignReplacementsAndSpecTestsExistForCompletedSteps(t *testing.T) {
	root := repoRoot(t)
	inv, err := loadInventory(filepath.Join(root, "port", "inventory", "core-l0.json"))
	if err != nil {
		t.Fatal(err)
	}
	l0Dir := filepath.Join(root, "internal", "core", "l0")
	declared := declaredNames(t, l0Dir)
	tests := declaredTestNames(t, l0Dir)
	checked := 0
	for _, item := range inv.Entries {
		if item.Class != classRedesign || !completedCoreL0Steps()[item.Step] {
			continue
		}
		pkg, name, ok := strings.Cut(item.Evidence.Replacement, ".")
		if !ok || pkg != "l0" || !declared[name] {
			t.Errorf("%s#%s: replacement %s is not declared", item.Module, item.Symbol, item.Evidence.Replacement)
		}
		if !tests[item.Evidence.SpecTest] {
			t.Errorf("%s#%s: spec test %s does not exist", item.Module, item.Symbol, item.Evidence.SpecTest)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("no completed redesign entry was checked")
	}
}

func TestVersion3CloseValidatesCoreL0Evidence(t *testing.T) {
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "core-l0.json"))
	if err != nil {
		t.Fatal(err)
	}
	paths := exampleContextPaths(root)
	paths.exports = filepath.Join(dir, "core-l0_exports.json")
	paths.evidence = filepath.Join(dir, "core_l0_evidence.json")
	paths.tests = filepath.Join(root, "internal", "leaf") + "," + filepath.Join(root, "internal", "core", "l0")
	ctx, err := loadContext(paths)
	if err != nil {
		t.Fatal(err)
	}
	if problems := validate(inv, ctx, closeMode); len(problems) > 0 {
		t.Fatalf("close core-l0.json: %v", problems)
	}
}

func TestVersion3CloseRejectsMissingOrCorruptEvidence(t *testing.T) {
	item := v3Keep()
	baseRow := evidenceRow{
		Module: item.Module, Symbol: item.Symbol, Class: classKeep,
		Target: item.Evidence.Target, Oracle: oracleDifferential,
		Positive: []string{"TestPromptFormattingMatchesReferenceByteForByte"},
		Reason:   "Differential reference parity.",
	}
	baseCtx := func(rows []evidenceRow) context {
		ctx := v3Context(item)
		ctx.evidenceLoaded = true
		ctx.evidence = evidenceIndex{SchemaVersion: evidenceVersion, Area: "core-l0", Entries: rows}
		ctx.tests = map[string]bool{"TestPromptFormattingMatchesReferenceByteForByte": true}
		return ctx
	}

	cases := []struct {
		name string
		rows []evidenceRow
		want string
	}{
		{"missing row", nil, "has no evidence row"},
		{"mismatched target", func() []evidenceRow {
			row := baseRow
			row.Target = "l0.WrongTarget"
			return []evidenceRow{row}
		}(), "does not match"},
		{"unknown positive test", func() []evidenceRow {
			row := baseRow
			row.Positive = []string{"TestDoesNotExist"}
			return []evidenceRow{row}
		}(), "unknown test TestDoesNotExist"},
		{"unknown negative test", func() []evidenceRow {
			row := baseRow
			row.Negative = []string{"TestMissingNegative"}
			return []evidenceRow{row}
		}(), "unknown test TestMissingNegative"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problems := validate(v3Inventory(item), baseCtx(tc.rows), closeMode)
			if !has(problems, tc.want) {
				t.Fatalf("want %q in %v", tc.want, problems)
			}
		})
	}
	unloaded := v3Context(item)
	if problems := validate(v3Inventory(item), unloaded, closeMode); !has(problems, "evidence") {
		t.Fatalf("close without loaded evidence must fail: %v", problems)
	}
}
