package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func v3CoreL1Inventory(entries ...entry) inventory {
	return inventory{SchemaVersion: versionCoreL0, Area: areaCoreL1, Entries: entries}
}

func v3CoreL1Keep() entry {
	item := baseEntry()
	item.Module = "packages/core/src/prompt_budget_allocator.ts"
	item.Symbol = "PromptBudgetAllocator"
	item.Kind = kindClass
	item.Step = 5
	item.Evidence = evidence{Target: "l0.AllocatePromptBudget"}
	return item
}

func TestCoreL1ClassificationMatchesPinnedExports(t *testing.T) {
	t.Run("pinned core-l1 inventory classifies cleanly", assertCoreL1PinnedClassifies)
	t.Run("rejects missing, extra, and misclassified symbols", assertCoreL1RejectsInvalidEntries)
	t.Run("deduplicates re-export and rejects alias", assertCoreL1DeduplicatesReexports)
	t.Run("preserves core-l0 validation path and rejects unknown v3 area", assertCoreL0PathPreserved)
}

func assertCoreL1PinnedClassifies(t *testing.T) {
	t.Helper()
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "core-l1.json"))
	if err != nil {
		t.Fatal(err)
	}
	if inv.Area != areaCoreL1 {
		t.Fatalf("area = %q, want %q", inv.Area, areaCoreL1)
	}
	paths := exampleContextPaths(root)
	paths.exports = filepath.Join(dir, "core-l1_exports.json")
	ctx, err := loadContext(paths)
	if err != nil {
		t.Fatal(err)
	}
	if problems := validate(inv, ctx, classify); len(problems) > 0 {
		t.Fatalf("classify core-l1.json: %v", problems)
	}
}

func assertCoreL1RejectsInvalidEntries(t *testing.T) {
	t.Helper()
	keep := v3CoreL1Keep()
	extra := v3CoreL1Keep()
	extra.Symbol = "UnexpectedExport"

	svc := v3CoreL1Keep()
	svc.Module = "packages/core/src/logger/event_logger.ts"
	svc.Symbol = "IEventLogger"
	svc.Kind = kindServiceInterface
	svc.Evidence = evidence{Target: "l1.EventLogger"}

	missingStep := v3CoreL1Keep()
	missingStep.Step = 0

	badMove := v3CoreL1Keep()
	badMove.Class = "move"
	badMove.Step = 0
	badMove.Evidence = evidence{Phase: "unknown-phase"}

	badOmit := v3CoreL1Keep()
	badOmit.Class = "omit"
	badOmit.Step = 0
	badOmit.Evidence = evidence{}

	ctxOf := func(item entry) context {
		ctx := contextFor()
		ctx.exports.Exports = []export{{Module: item.Module, Symbol: item.Symbol}}
		return ctx
	}

	cases := []struct {
		name string
		inv  inventory
		ctx  context
		want string
	}{
		{"missing symbol", v3CoreL1Inventory(), ctxOf(keep), "missing inventory entry"},
		{"extra symbol", v3CoreL1Inventory(keep, extra), ctxOf(keep), "not in the frozen export list"},
		{"misclassified service_interface", v3CoreL1Inventory(svc), ctxOf(svc), "service_interface cannot be keep"},
		{"misclassified keep without step", v3CoreL1Inventory(missingStep), ctxOf(missingStep), "needs a step"},
		{"misclassified move phase", v3CoreL1Inventory(badMove), ctxOf(badMove), "move target phase does not exist"},
		{"misclassified omit", v3CoreL1Inventory(badOmit), ctxOf(badOmit), "omit needs a caller disposition"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			problems := validate(tc.inv, tc.ctx, classify)
			if !has(problems, tc.want) {
				t.Fatalf("want %q in %v", tc.want, problems)
			}
		})
	}
}

func assertCoreL1DeduplicatesReexports(t *testing.T) {
	t.Helper()
	decl := export{
		Module: "packages/core/src/prompt_budget_allocator.ts",
		Symbol: "PromptBudgetAllocator",
	}
	alias := export{
		Module: "packages/core/src/context/prompt_budget_allocator.ts",
		Symbol: "PromptBudgetAllocator",
	}
	outOfArea := export{
		Module: "packages/core/src/execution-memory/mod.ts",
		Symbol: "IExecutionMemoryStore",
	}
	edges := []reexportEdge{
		{
			FromModule:     alias.Module,
			ExportedSymbol: alias.Symbol,
			TargetModule:   decl.Module,
			TargetSymbol:   decl.Symbol,
			Owner:          areaCoreL1,
			Kind:           "alias",
		},
		{
			FromModule:     outOfArea.Module,
			ExportedSymbol: outOfArea.Symbol,
			TargetModule:   "packages/core/src/types/i_execution_memory_store.ts",
			TargetSymbol:   "IExecutionMemoryStore",
			Owner:          areaCoreL0,
			Kind:           "barrel_named",
		},
	}

	deduped := deduplicateCoreL1Exports([]export{decl, alias, outOfArea}, edges)
	if len(deduped) != 1 || deduped[0] != decl {
		t.Fatalf("deduplicateCoreL1Exports = %+v, want [%+v]", deduped, decl)
	}

	ctx := contextFor()
	ctx.exports.Exports = []export{decl}
	ctx.exports.Reexports = edges

	aliasEntry := v3CoreL1Keep()
	aliasEntry.Module = alias.Module
	problems := validate(v3CoreL1Inventory(v3CoreL1Keep(), aliasEntry), ctx, classify)
	if !has(problems, "re-export of") {
		t.Fatalf("classifying a re-export alias must fail with declaring identity hint: %v", problems)
	}
}

func assertCoreL0PathPreserved(t *testing.T) {
	t.Helper()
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
	if problems := validate(inv, ctx, classify); len(problems) > 0 {
		t.Fatalf("core-l0 classify regressed: %v", problems)
	}
	if problems := validate(inv, ctx, closeMode); len(problems) > 0 {
		t.Fatalf("core-l0 close regressed: %v", problems)
	}

	unknownArea := inventory{
		SchemaVersion: versionCoreL0,
		Area:          "core-unknown",
		Entries:       []entry{v3CoreL1Keep()},
	}
	unknownCtx := contextFor()
	unknownCtx.exports.Exports = []export{{
		Module: v3CoreL1Keep().Module,
		Symbol: v3CoreL1Keep().Symbol,
	}}
	if problems := validate(unknownArea, unknownCtx, classify); !has(problems, "unsupported version 3 area") {
		t.Fatalf("unknown v3 area must fail: %v", problems)
	}
}

func coreL1CloseFixture(t *testing.T) (inventory, context) {
	t.Helper()
	root := repoRoot(t)
	dir := filepath.Join(root, "port", "inventory")
	inv, err := loadInventory(filepath.Join(dir, "core-l1.json"))
	if err != nil {
		t.Fatal(err)
	}
	paths := exampleContextPaths(root)
	paths.exports = filepath.Join(dir, "core-l1_exports.json")
	paths.evidence = filepath.Join(dir, "core_l1_evidence.json")
	paths.tests = filepath.Join(root, "internal", "core", "l1")
	ctx, err := loadContext(paths)
	if err != nil {
		t.Fatal(err)
	}
	ctx.coreL1Receipt = coreL1ReplayReceipt{
		Suite: areaCoreL1, Generation: ctx.evidence.Entries[0].Generation,
		Cases: []coreL1ReceiptCase{},
	}
	seen := map[string]bool{}
	for _, row := range ctx.evidence.Entries {
		if row.CaseID == "" || seen[row.CaseID] {
			continue
		}
		seen[row.CaseID] = true
		ctx.coreL1Receipt.Cases = append(ctx.coreL1Receipt.Cases, coreL1ReceiptCase{
			ID:     row.CaseID,
			SHA256: row.CaseDigest,
		})
	}
	ctx.specs = map[string]bool{
		"TestRunContentPublicationIsImmutable":      true,
		"TestProtectedEffectEvaluatesExactDispatch": true,
	}
	return inv, ctx
}

func TestCoreL1CloseBindsNamedEvidence(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		inv, ctx := coreL1CloseFixture(t)
		if problems := validate(inv, ctx, closeMode); len(problems) > 0 {
			t.Fatalf("valid close: %v", problems)
		}
	})
	cases := []struct {
		name   string
		mutate func(*inventory, *context)
		want   string
	}{
		{"wrong owner", func(_ *inventory, ctx *context) {
			ctx.evidence.Entries[0].Owner = "other"
		}, "needs the owner"},
		{"unexecuted case", func(_ *inventory, ctx *context) {
			ctx.evidence.Entries[0].CaseID = "not-executed"
		}, "did not execute"},
		{"changed selector", func(_ *inventory, ctx *context) {
			ctx.coreL1Receipt.Generation = strings.Repeat("f", 64)
		}, "generation is stale"},
		{"substituted digest", func(_ *inventory, ctx *context) {
			ctx.evidence.Entries[0].CaseDigest = strings.Repeat("0", 64)
		}, "digest is substituted"},
		{"unrelated assertion", func(_ *inventory, ctx *context) {
			ctx.evidence.Entries[0].Assertion = "something else"
		}, "assertion does not name the target"},
		{"missing handoff", func(_ *inventory, ctx *context) {
			ctx.evidence.Entries[0].Handoff = ""
		}, "needs a Stage 4 handoff"},
		{"zero case", func(_ *inventory, ctx *context) { ctx.coreL1Receipt.Cases = nil }, "invalid"},
		{"bad omission", func(_ *inventory, ctx *context) {
			ctx.evidence.Entries = ctx.evidence.Entries[1:]
		}, "has no evidence row"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			inv, ctx := coreL1CloseFixture(t)
			tc.mutate(&inv, &ctx)
			problems := validate(inv, ctx, closeMode)
			if !has(problems, tc.want) {
				t.Fatalf("want %q in %v", tc.want, problems)
			}
		})
	}
}
