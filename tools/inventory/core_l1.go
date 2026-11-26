package main

import "strings"

const (
	areaCoreL0 = "core-l0"
	areaCoreL1 = "core-l1"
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
	case areaCoreL0, areaCoreL1:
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
	case areaCoreL0:
		return validateCoreL0Evidence(inv, ctx)
	case areaCoreL1:
		return []string{"core-l1 close gate is not installed yet"}
	default:
		return nil
	}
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
