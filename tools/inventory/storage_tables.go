package main

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

const (
	storageTableVersion  = 4
	exitOK               = 0
	areaStorageTables    = "storage-tables"
	storageClassKeep     = "keep"
	storageClassRedesign = "redesign"
	storageClassOmit     = "omit"
	storageClassMove     = "move"
	databaseJournal      = "journal.db"
	databaseConfig       = "config.db"
	databaseMemory       = "memory.db"
	databaseEvalHistory  = "eval-history"
)

// storageTableEntry classifies one pinned database table.
type storageTableEntry struct {
	Database    string `json:"database"`
	Table       string `json:"table"`
	Class       string `json:"class"`
	Owner       string `json:"owner"`
	Reason      string `json:"reason"`
	Step        int    `json:"step"`
	TargetPhase string `json:"target_phase"`
	Source      string `json:"source"`
}

type storageTables struct {
	SchemaVersion int                 `json:"schema_version"`
	Area          string              `json:"area"`
	Entries       []storageTableEntry `json:"entries"`
}

type storageSchema struct {
	Tables []struct {
		Name string `json:"name"`
	} `json:"tables"`
}

// expectedNonJournalTables are the config.db and eval-history tables that the plan names.
func expectedNonJournalTables() map[string][]string {
	return map[string][]string{
		databaseConfig:      {"config_locked_keys", "config_mcp_blocklist", "config_overrides"},
		databaseMemory:      {"memory_entries", "memory_fts"},
		databaseEvalHistory: {"eval_criteria_results", "eval_run_steps", "eval_runs", "eval_schema_version"},
	}
}

func loadStorageTables(path string) (storageTables, error) {
	var value storageTables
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

func loadStorageSchema(path string) (storageSchema, error) {
	var value storageSchema
	// #nosec G304 -- The schema path is a tool flag under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func validateStorageTables(inv storageTables, schemaPath, phasesPath string) []string {
	if inv.SchemaVersion != storageTableVersion || inv.Area != areaStorageTables {
		return []string{"unsupported storage table inventory header"}
	}
	schema, err := loadStorageSchema(schemaPath)
	if err != nil {
		return []string{fmt.Sprintf("storage schema: %v", err)}
	}
	phases, err := loadPhases(phasesPath)
	if err != nil {
		return []string{fmt.Sprintf("phase list: %v", err)}
	}
	journalTables := make(map[string]bool, len(schema.Tables))
	for _, table := range schema.Tables {
		journalTables[table.Name] = true
	}
	seen := map[string]bool{}
	journalSeen := map[string]bool{}
	nonJournalSeen := map[string]map[string]bool{
		databaseConfig: {}, databaseMemory: {}, databaseEvalHistory: {},
	}
	var problems []string
	for _, entry := range inv.Entries {
		problems = append(
			problems, validateStorageEntry(entry, seen, journalTables, journalSeen, nonJournalSeen, phases)...,
		)
	}
	return append(problems, missingStorageTables(journalTables, journalSeen, nonJournalSeen)...)
}

func validateStorageEntry(
	entry storageTableEntry,
	seen, journalTables, journalSeen map[string]bool,
	nonJournalSeen map[string]map[string]bool,
	phases map[string]bool,
) []string {
	if seen[entry.Database+"/"+entry.Table] {
		return []string{"storage-tables: duplicate table " + entry.Table}
	}
	seen[entry.Database+"/"+entry.Table] = true
	problems := validateStorageClass(entry)
	if entry.Class == storageClassMove && entry.TargetPhase != "" && !phases[entry.TargetPhase] {
		problems = append(problems, "storage-tables: move table "+entry.Table+" names unknown phase "+entry.TargetPhase)
	}
	switch entry.Database {
	case databaseJournal:
		return append(problems, validateJournalEntry(entry, journalTables, journalSeen)...)
	case databaseConfig, databaseEvalHistory:
		return append(problems, validateNonJournalEntry(entry, nonJournalSeen)...)
	case databaseMemory:
		return append(problems, validateMemoryEntry(entry, nonJournalSeen)...)
	default:
		return append(problems, "storage-tables: unknown database "+entry.Database)
	}
}

func validateJournalEntry(entry storageTableEntry, journalTables, journalSeen map[string]bool) []string {
	if !journalTables[entry.Table] {
		return []string{"storage-tables: unknown journal.db table " + entry.Table}
	}
	journalSeen[entry.Table] = true
	if entry.Source != "" {
		return []string{"storage-tables: journal.db table " + entry.Table + " must not name a source"}
	}
	return nil
}

func validateNonJournalEntry(entry storageTableEntry, nonJournalSeen map[string]map[string]bool) []string {
	expected := expectedNonJournalTables()
	if !slices.Contains(expected[entry.Database], entry.Table) {
		return []string{"storage-tables: unknown " + entry.Database + " table " + entry.Table}
	}
	nonJournalSeen[entry.Database][entry.Table] = true
	var problems []string
	if entry.Source == "" {
		problems = append(problems, "storage-tables: "+entry.Database+" table "+entry.Table+" needs a source")
	}
	if entry.Class != storageClassMove {
		problems = append(problems, "storage-tables: "+entry.Database+" table "+entry.Table+" must move")
	}
	return problems
}

func validateMemoryEntry(entry storageTableEntry, nonJournalSeen map[string]map[string]bool) []string {
	expected := expectedNonJournalTables()
	if !slices.Contains(expected[databaseMemory], entry.Table) {
		return []string{"storage-tables: unknown memory.db table " + entry.Table}
	}
	nonJournalSeen[databaseMemory][entry.Table] = true
	var problems []string
	if entry.Class != storageClassRedesign {
		problems = append(problems, "storage-tables: memory.db table "+entry.Table+" must redesign")
	}
	if strings.TrimSpace(entry.Reason) == "" {
		problems = append(problems, "storage-tables: memory.db table "+entry.Table+" needs a reason")
	}
	if entry.Step != 0 {
		problems = append(problems, "storage-tables: memory.db table "+entry.Table+" must not name a step")
	}
	if entry.Source != "" {
		problems = append(problems, "storage-tables: memory.db table "+entry.Table+" must not name a source")
	}
	if entry.TargetPhase != "" {
		problems = append(problems, "storage-tables: memory.db table "+entry.Table+" must not name a target_phase")
	}
	return problems
}

func validateStorageClass(entry storageTableEntry) []string {
	switch entry.Class {
	case storageClassKeep:
		return validateKeepEntry(entry)
	case storageClassRedesign, storageClassOmit, storageClassMove:
		return validateNonKeepEntry(entry)
	default:
		return []string{"storage-tables: unknown class " + entry.Class + " for " + entry.Table}
	}
}

func validateKeepEntry(entry storageTableEntry) []string {
	if entry.Step <= 0 {
		return []string{"storage-tables: keep table " + entry.Table + " needs a step"}
	}
	if entry.Reason != "" || entry.TargetPhase != "" {
		return []string{"storage-tables: keep table " + entry.Table + " must not name a reason or target"}
	}
	return nil
}

func validateNonKeepEntry(entry storageTableEntry) []string {
	if strings.TrimSpace(entry.Reason) == "" {
		return []string{"storage-tables: non-keep table " + entry.Table + " needs a reason"}
	}
	if entry.Step != 0 {
		return []string{"storage-tables: non-keep table " + entry.Table + " must not name a step"}
	}
	if entry.Class == storageClassMove && entry.TargetPhase == "" {
		return []string{"storage-tables: move table " + entry.Table + " needs a target_phase"}
	}
	if entry.Class != storageClassMove && entry.TargetPhase != "" {
		return []string{"storage-tables: " + entry.Class + " table " + entry.Table + " must not name a target_phase"}
	}
	return nil
}

func missingStorageTables(
	journalTables, journalSeen map[string]bool, nonJournalSeen map[string]map[string]bool,
) []string {
	var problems []string
	for table := range journalTables {
		if !journalSeen[table] {
			problems = append(problems, "storage-tables: missing table "+table)
		}
	}
	for database, tables := range expectedNonJournalTables() {
		for _, table := range tables {
			if !nonJournalSeen[database][table] {
				problems = append(problems, "storage-tables: missing "+database+" table "+table)
			}
		}
	}
	return problems
}

func loadPhases(path string) (map[string]bool, error) {
	var value phases
	// #nosec G304 -- The phase list path is a tool flag under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	return set(value.Phases), nil
}

type storageInventoryResult struct {
	Handled  bool
	Count    int
	Problems []string
}

// runStorageInventory validates a storage table inventory and prints its outcome. The second result is the exit code.
func runStorageInventory(path, schemaPath, phasesPath, mode string) (done bool, code int) {
	result, err := validateStorageInventory(path, schemaPath, phasesPath, mode)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return true, exitFailure
	}
	if !result.Handled {
		return false, exitOK
	}
	if len(result.Problems) > 0 {
		for _, problem := range result.Problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		return true, exitFailure
	}
	fmt.Printf("inventory %s: ok (%d entries)\n", mode, result.Count)
	return true, exitOK
}

func validateStorageInventory(path, schemaPath, phasesPath, mode string) (storageInventoryResult, error) {
	probe, err := loadInventory(path)
	if err != nil {
		return storageInventoryResult{}, err
	}
	if probe.SchemaVersion != storageTableVersion {
		return storageInventoryResult{}, nil
	}
	tables, err := loadStorageTables(path)
	if err != nil {
		return storageInventoryResult{Handled: true}, err
	}
	problems := validateStorageTables(tables, schemaPath, phasesPath)
	if mode == closeMode {
		problems = append(problems, missingDeclarations(".", "storage-tables", keptTables(tables))...)
	}
	return storageInventoryResult{Handled: true, Count: len(tables.Entries), Problems: problems}, nil
}
