package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
)

const (
	omittedCostTable    = "provider_costs"
	repositoryRoot      = "../.."
	pinnedStorageSchema = "../../internal/platform/journalstore/testdata/reference/storage_schema.json"
	testdataDir         = "testdata"
	gitDir              = ".git"
	goSourceSuffix      = ".go"
	goTestSuffix        = "_test.go"
	sqlSourceSuffix     = ".sql"
)

// TestProviderInventory ties the omitted cost table to the settled ledger and keeps the request events moved.
// It also checks that no Go or SQL source names the omitted table.
func TestProviderInventory(t *testing.T) {
	tables, err := loadStorageTables("../../port/inventory/storage_tables.json")
	if err != nil {
		t.Fatal(err)
	}
	var costs *storageTableEntry
	for index := range tables.Entries {
		if tables.Entries[index].Table == omittedCostTable {
			costs = &tables.Entries[index]
		}
	}
	if costs == nil || costs.Class != storageClassOmit ||
		!strings.Contains(costs.Reason, daemon.EventProviderCallSettled) {
		t.Fatalf("%s row = %+v, want omit with a reason that names %s",
			omittedCostTable, costs, daemon.EventProviderCallSettled)
	}
	assertRequestEventsMoved(t)
	if !namesTable(t, pinnedStorageSchema) {
		t.Fatalf("positive control: the scan does not find %s in the pinned schema", omittedCostTable)
	}
	if writers := sourcesNamingTable(t); len(writers) != 0 {
		t.Errorf("Go sources name %s: %v", omittedCostTable, writers)
	}
}

// assertRequestEventsMoved checks that the request provider events stay with the runtime port.
func assertRequestEventsMoved(t *testing.T) {
	t.Helper()
	events, err := loadDomainEvents("../../port/inventory/domain_events.json")
	if err != nil {
		t.Fatal(err)
	}
	moved := map[string]bool{"RequestProviderSelected": false, "RequestProviderSelectionFailed": false}
	for _, entry := range events.Entries {
		if _, ok := moved[entry.Key]; ok {
			moved[entry.Key] = entry.Class == storageClassMove && entry.TargetPhase == providerStageRuntime
		}
	}
	for key, ok := range moved {
		if !ok {
			t.Errorf("%s is not moved to %s", key, providerStageRuntime)
		}
	}
}

// sourcesNamingTable returns every non-test Go and SQL source of the repository that names the omitted table.
func sourcesNamingTable(t *testing.T) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(repositoryRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && (entry.Name() == gitDir || entry.Name() == testdataDir) {
			return filepath.SkipDir
		}
		source := strings.HasSuffix(path, sqlSourceSuffix) ||
			strings.HasSuffix(path, goSourceSuffix) && !strings.HasSuffix(path, goTestSuffix)
		if entry.Type().IsRegular() && source && namesTable(t, path) {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func namesTable(t *testing.T, path string) bool {
	t.Helper()
	// #nosec G304 -- The path is a repository file that the walk found.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.Contains(data, []byte(omittedCostTable))
}
