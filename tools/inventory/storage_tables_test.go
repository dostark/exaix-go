package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestTableInventoryClose(t *testing.T) {
	schemaPath := "../../internal/platform/journalstore/testdata/reference/storage_schema.json"
	phasesPath := "../../port/inventory/phases.json"
	valid, err := loadStorageTables("../../port/inventory/storage_tables.json")
	if err != nil {
		t.Fatal(err)
	}
	if problems := validateStorageTables(valid, schemaPath, phasesPath); len(problems) != 0 {
		t.Fatalf("committed inventory: %v", problems)
	}
	for name, want := range map[string]string{
		"storage_missing_table.json":      "missing table activity",
		"storage_duplicate_table.json":    "duplicate table activity",
		"storage_unknown_class.json":      "unknown class archive for leases",
		"storage_non_keep_reason.json":    "non-keep table leases needs a reason",
		"storage_move_unknown_phase.json": "move table provider_costs names unknown phase phase-999",
	} {
		inv, err := loadStorageTables("testdata/" + name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		problems := validateStorageTables(inv, schemaPath, phasesPath)
		if !strings.Contains(strings.Join(problems, "\n"), want) {
			t.Errorf("%s: %v, want %q", name, problems, want)
		}
	}

	assertKeepNeedsDeclaration(t, "storage-tables", keptTables(valid))
	falseKeep := valid
	falseKeep.Entries = append([]storageTableEntry{}, valid.Entries...)
	for index, entry := range falseKeep.Entries {
		if entry.Table == "leases" {
			falseKeep.Entries[index].Class = storageClassKeep
		}
	}
	got := missingDeclarations("../..", "storage-tables", keptTables(falseKeep))
	if !slices.Equal(got, []string{"storage-tables: keep leases has no Go declaration"}) {
		t.Fatalf("false keep: %v", got)
	}
}

// assertKeepNeedsDeclaration checks the committed keep names against the production Go sources.
func assertKeepNeedsDeclaration(t *testing.T, label string, kept []string) {
	t.Helper()
	if len(kept) == 0 {
		t.Fatalf("%s: no keep entry", label)
	}
	if problems := missingDeclarations("../..", label, kept); len(problems) != 0 {
		t.Fatalf("committed inventory: %v", problems)
	}
}

// writeJSON writes a changed inventory for a close-mode run.
func writeJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "inventory.json")
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// falseKeepTables marks a table that no Go code declares as kept.
func falseKeepTables(t *testing.T) string {
	t.Helper()
	tables, err := loadStorageTables("port/inventory/storage_tables.json")
	if err != nil {
		t.Fatal(err)
	}
	for index, entry := range tables.Entries {
		if entry.Table == "leases" {
			entry.Class, entry.Step, entry.Reason, entry.TargetPhase = storageClassKeep, 1, "", ""
			tables.Entries[index] = entry
		}
	}
	return writeJSON(t, tables)
}

// falseKeepEvents marks an exported event that no Go code declares as kept.
func falseKeepEvents(t *testing.T) string {
	t.Helper()
	events, err := loadDomainEvents("port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	declared, err := goStringLiterals(".")
	if err != nil {
		t.Fatal(err)
	}
	for index, entry := range events.Entries {
		if entry.Class == storageClassMove && !declared[entry.Value] {
			entry.Class, entry.Step, entry.Reason, entry.TargetPhase = classKeep, 1, "", ""
			events.Entries[index] = entry
			return writeJSON(t, events)
		}
	}
	t.Fatal("every moved event is declared")
	return ""
}

func TestCloseModeRefusesAFalseKeep(t *testing.T) {
	t.Chdir("../..")
	const (
		schema  = "internal/platform/journalstore/testdata/reference/storage_schema.json"
		phases  = "port/inventory/phases.json"
		exports = "port/inventory/domain_events_exports.json"
	)
	runs := map[string]struct {
		falseKeep string
		run       func(path, mode string) (bool, int)
	}{
		"tables": {
			falseKeep: falseKeepTables(t),
			run:       func(path, mode string) (bool, int) { return runStorageInventory(path, schema, phases, mode) },
		},
		"events": {
			falseKeep: falseKeepEvents(t),
			run: func(path, mode string) (bool, int) {
				return runDomainEventInventory(path, exports, phases, mode)
			},
		},
	}
	for name, test := range runs {
		t.Run(name, func(t *testing.T) {
			// Classify mode accepts the same file, so only the close-mode evidence check refuses it.
			if done, code := test.run(test.falseKeep, classify); !done || code != exitOK {
				t.Fatalf("classify returned %t, %d", done, code)
			}
			if done, code := test.run(test.falseKeep, closeMode); !done || code != exitFailure {
				t.Fatalf("close returned %t, %d, want a failure", done, code)
			}
		})
	}
}

func TestMemoryDatabaseRows(t *testing.T) {
	schemaPath := "../../internal/platform/journalstore/testdata/reference/storage_schema.json"
	phasesPath := "../../port/inventory/phases.json"
	tables, err := loadStorageTables("../../port/inventory/storage_tables.json")
	if err != nil {
		t.Fatal(err)
	}
	if problems := validateStorageTables(tables, schemaPath, phasesPath); len(problems) != 0 {
		t.Fatalf("committed inventory: %v", problems)
	}
	memoryRows := map[string]storageTableEntry{}
	for _, entry := range tables.Entries {
		if entry.Database == databaseMemory {
			memoryRows[entry.Table] = entry
		}
	}
	if len(memoryRows) != 2 {
		t.Fatalf("memory.db rows = %+v, want 2", memoryRows)
	}
	for _, name := range []string{"memory_entries", "memory_fts"} {
		row, ok := memoryRows[name]
		if !ok || row.Class != storageClassRedesign || row.Owner != "internal/platform/memorystore" ||
			row.Reason != "Go-only derived index; files stay canonical (D-271-3)" ||
			row.Source != "" || row.TargetPhase != "" || row.Step != 0 {
			t.Fatalf("memory.db row %s = %+v", name, row)
		}
	}
	bad := tables
	bad.Entries = append(append([]storageTableEntry{}, tables.Entries...), storageTableEntry{
		Database: databaseMemory, Table: "memory_other", Class: storageClassRedesign,
		Owner: "internal/platform/memorystore", Reason: "unknown",
	})
	problems := validateStorageTables(bad, schemaPath, phasesPath)
	if !strings.Contains(strings.Join(problems, "\n"), "unknown memory.db table memory_other") {
		t.Fatalf("unknown memory table problems = %v", problems)
	}
}
