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
		out.WriteString(word[:1] + strings.ToLower(word[1:]))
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
