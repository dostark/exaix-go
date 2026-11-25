package main

import (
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
	return nil
}
