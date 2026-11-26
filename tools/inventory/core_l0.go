package main

import (
	"regexp"
	"strings"
)

const (
	// Inventory version and entry kinds for Core Layer 0.
	versionCoreL0        = 3
	kindConstant         = "constant"
	kindEnum             = "enum"
	kindDataType         = "data_type"
	kindServiceInterface = "service_interface"
	kindFunction         = "function"
	kindClass            = "class"
)

var configKeyPattern = regexp.MustCompile(`^[a-z0-9_*-]+(\.[a-z0-9_*-]+)+$`)

var screamingSnake = regexp.MustCompile(`^[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`)

// pascalFromScreamingSnake converts TOKENS_PER_MTOK to TokensPerMtok.
func pascalFromScreamingSnake(symbol string) string {
	var out strings.Builder
	for word := range strings.SplitSeq(symbol, "_") {
		out.WriteString(word[:1])
		out.WriteString(strings.ToLower(word[1:]))
	}
	return out.String()
}

func knownCoreL0Kind(kind string) bool {
	switch kind {
	case kindConstant, kindEnum, kindDataType, kindServiceInterface, kindFunction, kindClass:
		return true
	default:
		return false
	}
}

// validateCoreL0Fields checks the fields that only a version 3 (core-l0) inventory carries.
func validateCoreL0Fields(item entry) []string {
	var problems []string
	identity := item.Module + "#" + item.Symbol
	if strings.TrimSpace(item.Kind) == "" {
		problems = append(problems, identity+": entry needs a kind")
	} else if !knownCoreL0Kind(item.Kind) {
		problems = append(problems, identity+": invalid kind "+item.Kind)
	}
	if item.Kind == kindServiceInterface && item.Class == classKeep {
		problems = append(problems, identity+": service_interface cannot be keep")
	}
	if (item.Class == classKeep || item.Class == classRedesign) && item.Step <= 0 {
		problems = append(problems, identity+": "+item.Class+" needs a step")
	}
	return problems
}

// validateCoreL0Keep checks the evidence of a version 3 keep entry: a Go target symbol.
func validateCoreL0Keep(item entry, identity string) []string {
	if strings.TrimSpace(item.Evidence.Target) == "" {
		return []string{identity + ": keep needs a target"}
	}
	if item.Kind == kindConstant && screamingSnake.MatchString(item.Symbol) {
		name := item.Evidence.Target[strings.LastIndex(item.Evidence.Target, ".")+1:]
		if name != pascalFromScreamingSnake(item.Symbol) {
			return []string{identity + ": keep target does not match the symbol name"}
		}
	}
	return nil
}

// validateCoreL0Evidence checks that core_l0_evidence.json covers every keep and redesign entry of core-l0.json
// and that every named test exists in the loaded Go test suites.
func validateCoreL0Evidence(inv inventory, ctx context) []string {
	if !ctx.evidenceLoaded {
		return []string{"core-l0 close requires an evidence index"}
	}
	var problems []string
	if ctx.evidence.SchemaVersion != evidenceVersion {
		problems = append(problems, "unsupported evidence schema version")
	}
	if ctx.evidence.Area != inv.Area {
		problems = append(problems, "evidence area "+ctx.evidence.Area+" does not match "+inv.Area)
	}
	expected := expectedEvidence(inv)
	seen := map[string]bool{}
	for _, row := range ctx.evidence.Entries {
		problems = append(problems, validateCoreL0EvidenceRow(row, expected, ctx, seen)...)
	}
	for identity := range expected {
		if !seen[identity] {
			problems = append(problems, identity+": has no evidence row")
		}
	}
	return problems
}

func validateCoreL0EvidenceRow(
	row evidenceRow, expected map[string]entry, ctx context, seen map[string]bool,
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
	if item.Class == classRedesign {
		return validateRedesignEvidence(identity, row, item)
	}
	return validateCoreL0KeepRow(identity, row, item, ctx)
}

func validateCoreL0KeepRow(identity string, row evidenceRow, item entry, ctx context) []string {
	var problems []string
	if row.Target != item.Evidence.Target {
		problems = append(problems, identity+": evidence target "+row.Target+" does not match "+item.Evidence.Target)
	}
	if !knownOracle(row.Oracle) {
		problems = append(problems, identity+": unknown oracle "+row.Oracle)
	}
	if len(row.Positive) == 0 {
		problems = append(problems, identity+": has no positive test")
	}
	if strings.TrimSpace(row.Reason) == "" {
		problems = append(problems, identity+": keep evidence needs a reason")
	}
	problems = append(problems, unknownTestNames(identity, row.Positive, ctx.tests)...)
	problems = append(problems, unknownTestNames(identity, row.Negative, ctx.tests)...)
	return problems
}
