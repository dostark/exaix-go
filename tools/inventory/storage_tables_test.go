package main

import (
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
