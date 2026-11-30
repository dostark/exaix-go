package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

const (
	domainEventVersion = 5
	exitDomainEventOK  = 0
	areaDomainEvents   = "domain-events"
)

// domainEventEntry classifies one pinned DomainEventType value.
type domainEventEntry struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Class       string `json:"class"`
	Reason      string `json:"reason"`
	Step        int    `json:"step"`
	TargetPhase string `json:"target_phase"`
}

type domainEvents struct {
	SchemaVersion int                `json:"schema_version"`
	Area          string             `json:"area"`
	Entries       []domainEventEntry `json:"entries"`
}

type domainEventExport struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

type domainEventExports struct {
	Events []domainEventExport `json:"events"`
}

func loadDomainEvents(path string) (domainEvents, error) {
	var value domainEvents
	// #nosec G304 -- The inventory path is a tool flag under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func loadDomainEventExports(path string) (domainEventExports, error) {
	var value domainEventExports
	// #nosec G304 -- The export path is a tool flag under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func validateDomainEvents(inv domainEvents, exportsPath, phasesPath string) []string {
	if inv.SchemaVersion != domainEventVersion || inv.Area != areaDomainEvents {
		return []string{"unsupported domain event inventory header"}
	}
	exports, err := loadDomainEventExports(exportsPath)
	if err != nil {
		return []string{fmt.Sprintf("domain event exports: %v", err)}
	}
	phases, err := loadPhases(phasesPath)
	if err != nil {
		return []string{fmt.Sprintf("phase list: %v", err)}
	}
	exported, exportProblems := exportedEventKeys(exports)
	problems := append([]string{}, exportProblems...)
	seenValue := map[string]bool{}
	seenKey := map[string]bool{}
	for _, entry := range inv.Entries {
		problems = append(problems, validateDomainEventEntry(entry, exported, seenValue, seenKey, phases)...)
	}
	for _, value := range sortedEventValues(exported) {
		if !seenValue[value] {
			problems = append(problems, "domain-events: missing value "+value)
		}
	}
	slices.Sort(problems)
	return problems
}

// exportedEventKeys maps each exported value to its key and reports a duplicate value or key.
func exportedEventKeys(exports domainEventExports) (exported map[string]string, problems []string) {
	exported = make(map[string]string, len(exports.Events))
	seenKeys := map[string]bool{}
	for _, event := range exports.Events {
		if event.Value == "" {
			problems = append(problems, "domain-events: exports hold an empty value")
			continue
		}
		if _, ok := exported[event.Value]; ok {
			problems = append(problems, "domain-events: exports repeat value "+event.Value)
			continue
		}
		if seenKeys[event.Key] {
			problems = append(problems, "domain-events: exports repeat key "+event.Key)
		}
		seenKeys[event.Key] = true
		exported[event.Value] = event.Key
	}
	return exported, problems
}

func sortedEventValues(exported map[string]string) []string {
	values := make([]string, 0, len(exported))
	for value := range exported {
		values = append(values, value)
	}
	slices.Sort(values)
	return values
}

func validateDomainEventEntry(
	entry domainEventEntry,
	exported map[string]string,
	seenValue, seenKey map[string]bool,
	phases map[string]bool,
) []string {
	if strings.TrimSpace(entry.Value) == "" {
		return []string{"domain-events: an entry has no value"}
	}
	if seenValue[entry.Value] {
		return []string{"domain-events: duplicate value " + entry.Value}
	}
	seenValue[entry.Value] = true
	var problems []string
	if strings.TrimSpace(entry.Key) == "" {
		problems = append(problems, "domain-events: value "+entry.Value+" needs a key")
	} else if seenKey[entry.Key] {
		problems = append(problems, "domain-events: duplicate key "+entry.Key)
	}
	seenKey[entry.Key] = true
	exportedKey, ok := exported[entry.Value]
	switch {
	case !ok:
		problems = append(problems, "domain-events: value "+entry.Value+" is not exported")
	case entry.Key != exportedKey:
		problems = append(
			problems,
			"domain-events: value "+entry.Value+" is exported under key "+exportedKey+", not "+entry.Key,
		)
	}
	return append(problems, validateDomainEventClass(entry, phases)...)
}

func validateDomainEventClass(entry domainEventEntry, phases map[string]bool) []string {
	switch entry.Class {
	case classKeep:
		return validateDomainEventKeep(entry)
	case classRedesign, storageClassOmit, storageClassMove:
		return validateDomainEventNonKeep(entry, phases)
	default:
		return []string{"domain-events: unknown class " + entry.Class + " for " + entry.Value}
	}
}

func validateDomainEventKeep(entry domainEventEntry) []string {
	if entry.Step <= 0 {
		return []string{"domain-events: keep value " + entry.Value + " needs a step"}
	}
	if strings.TrimSpace(entry.Reason) != "" || entry.TargetPhase != "" {
		return []string{"domain-events: keep value " + entry.Value + " must not name a reason or target"}
	}
	return nil
}

func validateDomainEventNonKeep(entry domainEventEntry, phases map[string]bool) []string {
	var problems []string
	if strings.TrimSpace(entry.Reason) == "" {
		problems = append(problems, "domain-events: non-keep value "+entry.Value+" needs a reason")
	}
	if entry.Step != 0 {
		problems = append(problems, "domain-events: non-keep value "+entry.Value+" must not name a step")
	}
	switch {
	case entry.Class != storageClassMove && entry.TargetPhase != "":
		problems = append(
			problems,
			"domain-events: "+entry.Class+" value "+entry.Value+" must not name a target_phase",
		)
	case entry.Class == storageClassMove && entry.TargetPhase == "":
		problems = append(problems, "domain-events: move value "+entry.Value+" needs a target_phase")
	case entry.Class == storageClassMove && !phases[entry.TargetPhase]:
		problems = append(
			problems,
			"domain-events: move value "+entry.Value+" names unknown phase "+entry.TargetPhase,
		)
	}
	return problems
}

type domainEventInventoryResult struct {
	Handled  bool
	Count    int
	Problems []string
}

// runDomainEventInventory validates the event inventory and prints its outcome.
// The second result is the exit code.
func runDomainEventInventory(path, exportsPath, phasesPath, mode string) (done bool, code int) {
	result, err := validateDomainEventInventory(path, exportsPath, phasesPath, mode)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, exitFailure
	}
	if !result.Handled {
		return false, exitDomainEventOK
	}
	if len(result.Problems) > 0 {
		for _, problem := range result.Problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		return true, exitFailure
	}
	fmt.Printf("inventory %s: ok (%d entries)\n", mode, result.Count)
	return true, exitDomainEventOK
}

func validateDomainEventInventory(path, exportsPath, phasesPath, mode string) (domainEventInventoryResult, error) {
	probe, err := loadInventory(path)
	if err != nil {
		return domainEventInventoryResult{}, err
	}
	if probe.SchemaVersion != domainEventVersion {
		return domainEventInventoryResult{}, nil
	}
	events, err := loadDomainEvents(path)
	if err != nil {
		return domainEventInventoryResult{Handled: true}, err
	}
	problems := validateDomainEvents(events, exportsPath, phasesPath)
	if mode == closeMode {
		problems = append(problems, missingDeclarations(".", "domain-events", keptEvents(events))...)
	}
	return domainEventInventoryResult{Handled: true, Count: len(events.Entries), Problems: problems}, nil
}
