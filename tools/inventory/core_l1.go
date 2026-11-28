package main

import (
	"go/ast"
	"go/parser"
	"strings"
)

const (
	areaCoreL0          = "core-l0"
	areaCoreL1          = "core-l1"
	areaStorageJournal  = "storage-journal"
	coreL1EvidenceOwner = "senior-coder"
)

type reexportEdge struct {
	FromModule     string `json:"from_module"`
	ExportedSymbol string `json:"exported_symbol"`
	TargetModule   string `json:"target_module"`
	TargetSymbol   string `json:"target_symbol"`
	Owner          string `json:"owner"`
	Kind           string `json:"kind"`
}

// deduplicateCoreL1Exports resolves re-export edges to their declaring identity and drops out-of-area re-exports.
func deduplicateCoreL1Exports(raw []export, edges []reexportEdge) []export {
	byFrom := make(map[string]reexportEdge, len(edges))
	for _, edge := range edges {
		byFrom[edge.FromModule+"#"+edge.ExportedSymbol] = edge
	}
	seen := make(map[string]bool, len(raw))
	out := make([]export, 0, len(raw))
	for _, item := range raw {
		key := item.Module + "#" + item.Symbol
		if edge, ok := byFrom[key]; ok {
			if edge.Owner != areaCoreL1 {
				continue
			}
			item = export{Module: edge.TargetModule, Symbol: edge.TargetSymbol}
			key = item.Module + "#" + item.Symbol
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, item)
	}
	return out
}

func validateVersion3Area(inv inventory) []string {
	switch inv.Area {
	case areaCoreL0, areaCoreL1, areaStorageJournal:
		return nil
	default:
		return []string{"unsupported version 3 area " + inv.Area}
	}
}

func prepareVersion3Context(inv inventory, ctx context) (prepared context, problems []string) {
	problems = validateVersion3Area(inv)
	if inv.Area == areaCoreL1 {
		ctx.exports.Exports = deduplicateCoreL1Exports(ctx.exports.Exports, ctx.exports.Reexports)
	}
	return ctx, problems
}

func validateVersion3Close(inv inventory, ctx context) []string {
	switch inv.Area {
	case areaCoreL0, areaStorageJournal:
		return validateCoreL0Evidence(inv, ctx)
	case areaCoreL1:
		return validateCoreL1Evidence(inv, ctx)
	default:
		return nil
	}
}

// validateCoreL1Evidence binds every keep and redesign row to the selected generation and an executed case.
func validateCoreL1Evidence(inv inventory, ctx context) []string {
	if !ctx.evidenceLoaded {
		return []string{"core-l1 close requires an evidence index"}
	}
	if ctx.coreL1Receipt.Generation == "" || len(ctx.coreL1Receipt.Cases) == 0 {
		return []string{"invalid core-l1 replay receipt"}
	}
	var problems []string
	if !matchesCoreL1Manifest(ctx.coreL1Receipt, ctx.coreL1Manifest) {
		problems = append(problems, "core-l1 receipt does not match the selected manifest")
	}
	if ctx.evidence.SchemaVersion != evidenceVersion {
		problems = append(problems, "unsupported evidence schema version")
	}
	if ctx.evidence.Area != inv.Area {
		problems = append(problems, "evidence area "+ctx.evidence.Area+" does not match "+inv.Area)
	}
	expected := expectedEvidence(inv)
	seen := map[string]bool{}
	cases := receiptCases(ctx.coreL1Receipt)
	for _, row := range ctx.evidence.Entries {
		problems = append(problems, validateCoreL1EvidenceRow(row, expected, ctx, cases, seen)...)
	}
	for identity := range expected {
		if !seen[identity] {
			problems = append(problems, identity+": has no evidence row")
		}
	}
	return problems
}

func receiptCases(receipt coreL1ReplayReceipt) map[string]string {
	cases := map[string]string{}
	for _, item := range receipt.Cases {
		cases[item.ID] = item.SHA256
	}
	return cases
}

func validateCoreL1EvidenceRow(
	row evidenceRow, expected map[string]entry, ctx context, cases map[string]string, seen map[string]bool,
) []string {
	identity := row.Module + "#" + row.Symbol
	if seen[identity] {
		return []string{"duplicate evidence row " + identity}
	}
	seen[identity] = true
	item, ok := expected[identity]
	if !ok {
		return []string{identity + ": evidence row names an unknown identity"}
	}
	if row.Class != item.Class {
		return []string{identity + ": evidence class " + row.Class + " does not match " + item.Class}
	}
	if row.Owner != coreL1EvidenceOwner {
		return []string{identity + ": evidence needs the owner " + coreL1EvidenceOwner}
	}
	if item.Class == classRedesign {
		return validateCoreL1Redesign(identity, row, item, ctx)
	}
	return validateCoreL1Keep(identity, row, item, ctx, cases)
}

func validateCoreL1Redesign(identity string, row evidenceRow, item entry, ctx context) []string {
	var problems []string
	if row.Replacement != item.Evidence.Replacement || row.SpecTest != item.Evidence.SpecTest {
		problems = append(problems, identity+": evidence does not name the inventory replacement and spec test")
	}
	if !ctx.tests[row.SpecTest] {
		problems = append(problems, identity+": spec test "+row.SpecTest+" does not exist")
	} else if !ctx.coreL1Assertions[row.SpecTest] {
		problems = append(problems, identity+": spec test "+row.SpecTest+" did not pass in the test run")
	}
	if row.Handoff == "" {
		problems = append(problems, identity+": redesign needs a handoff")
	}
	return problems
}

func validateCoreL1Keep(identity string, row evidenceRow, item entry, ctx context, cases map[string]string) []string {
	problems := validateCoreL1Assertion(identity, row, item, ctx)
	if item.Evidence.CaseID == "" {
		if row.Suite != "" || row.CaseID != "" || row.Generation != "" || row.CaseDigest != "" {
			problems = append(problems, identity+": Go spec evidence cannot claim pinned replay")
		}
		return problems
	}
	return append(problems, validateCoreL1CaseBinding(identity, row, item, ctx, cases)...)
}

func validateCoreL1Assertion(identity string, row evidenceRow, item entry, ctx context) []string {
	var problems []string
	if row.Target != item.Evidence.Target {
		problems = append(problems, identity+": evidence target does not match the inventory target")
	}
	if row.AssertionTest == "" || row.AssertionTest != item.Evidence.AssertionTest || !ctx.tests[row.AssertionTest] {
		problems = append(problems, identity+": needs a named assertion test from the inventory")
	} else if !ctx.coreL1Assertions[row.AssertionTest] ||
		!testMentionsTarget(ctx.testBodies[row.AssertionTest], item.Evidence.Target) {
		problems = append(problems, identity+": named assertion test must pass and exercise the target")
	}
	if !strings.Contains(row.Assertion, item.Evidence.Target) {
		problems = append(problems, identity+": evidence assertion does not name the target")
	}
	if row.Handoff == "" {
		problems = append(problems, identity+": keep needs a Stage 4 handoff")
	}
	return problems
}

func testMentionsTarget(body, target string) bool {
	// The final component is a symbol or a method selector. Parse the body so comments and
	// string literals cannot stand in for a reference.
	name := target[strings.LastIndex(target, ".")+1:]
	expr, err := parser.ParseExpr("func() " + body)
	if err != nil {
		return false
	}
	found := false
	ast.Inspect(expr, func(node ast.Node) bool {
		if ident, ok := node.(*ast.Ident); ok && ident.Name == name {
			found = true
		}
		return !found
	})
	return found
}

func validateCoreL1CaseBinding(
	identity string, row evidenceRow, item entry, ctx context, cases map[string]string,
) []string {
	var problems []string
	if row.Suite != areaCoreL1 {
		problems = append(problems, identity+": evidence suite is not core-l1")
	}
	if row.Generation != ctx.coreL1Receipt.Generation {
		problems = append(problems, identity+": evidence generation is stale")
	}
	if row.CaseID != item.Evidence.CaseID {
		problems = append(problems, identity+": evidence does not match the inventory case")
	}
	digest, found := cases[row.CaseID]
	if !found {
		problems = append(problems, identity+": evidence case "+row.CaseID+" did not execute")
	} else if digest != row.CaseDigest {
		problems = append(problems, identity+": evidence case digest is substituted")
	}
	return problems
}

func validateCoreL1Fields(item entry, ctx context) []string {
	problems := validateCoreL0Fields(item)
	identity := item.Module + "#" + item.Symbol
	for _, edge := range ctx.exports.Reexports {
		if edge.FromModule == item.Module && edge.ExportedSymbol == item.Symbol {
			problems = append(
				problems,
				identity+": re-export of "+edge.TargetModule+"#"+edge.TargetSymbol+" (owner "+edge.Owner+")",
			)
		}
	}
	if item.Class == "move" && strings.TrimSpace(item.Evidence.Phase) != "" && !ctx.phases[item.Evidence.Phase] {
		problems = append(problems, identity+": move target phase does not exist")
	}
	return problems
}
