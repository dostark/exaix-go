package journalstore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	referenceRevision = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	referenceLock     = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
	manifestFile      = "ts_journal.json"
	schemaFile        = "storage_schema.json"
	journalFile       = "ts_journal.db"
	outcomeFile       = "verify_outcome_rows.json"
)

type storageManifest struct {
	SchemaVersion     int               `json:"schema_version"`
	ReferenceRevision string            `json:"reference_revision"`
	LockfileSHA256    string            `json:"lockfile_sha256"`
	Files             map[string]string `json:"files"`
	Expected          struct {
		OK             bool  `json:"ok"`
		RowsChecked    int64 `json:"rows_checked"`
		UnhashedPrefix int64 `json:"unhashed_prefix"`
	} `json:"expected"`
}

type recordedSchema struct {
	DefaultPragmas struct {
		JournalMode   string  `json:"journal_mode"`
		ForeignKeys   bool    `json:"foreign_keys"`
		BusyTimeoutMs float64 `json:"busy_timeout_ms"`
	} `json:"default_pragmas"`
	Tables []fixtureTable `json:"tables"`
}

type recordedOutcomes struct {
	ReferenceRevision string `json:"reference_revision"`
	LockfileSHA256    string `json:"lockfile_sha256"`
	Cases             []struct {
		Name string                     `json:"name"`
		Row  map[string]json.RawMessage `json:"row"`
	} `json:"cases"`
}

func fixtureDir() string { return filepath.Join("testdata", "reference") }

func digest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

// verifyFixtureDir checks the manifest, the exact file set, every digest and the values their author chose.
func verifyFixtureDir(t *testing.T, dir string) error {
	t.Helper()
	var manifest storageManifest
	if err := readJSON(filepath.Join(dir, manifestFile), &manifest); err != nil {
		return err
	}
	if manifest.SchemaVersion != 2 || manifest.ReferenceRevision != referenceRevision ||
		manifest.LockfileSHA256 != referenceLock {
		return fmt.Errorf("manifest header %+v", manifest)
	}
	if err := verifyFileSet(dir, manifest.Files); err != nil {
		return err
	}
	if err := verifySchemaValues(t, filepath.Join(dir, schemaFile)); err != nil {
		return err
	}
	if err := verifyJournalValues(t, filepath.Join(dir, journalFile), manifest); err != nil {
		return err
	}
	return verifyOutcomeValues(filepath.Join(dir, outcomeFile))
}

func verifyFileSet(dir string, files map[string]string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", entry.Name())
		}
		names = append(names, entry.Name())
	}
	want := slices.Sorted(maps.Keys(files))
	want = append(want, manifestFile)
	slices.Sort(want)
	if !slices.Equal(names, want) {
		return fmt.Errorf("file set %v, want %v", names, want)
	}
	for name, recorded := range files {
		data, readErr := os.ReadFile(filepath.Join(dir, name))
		if readErr != nil {
			return readErr
		}
		if digest(data) != recorded {
			return fmt.Errorf("%s digest differs", name)
		}
	}
	return nil
}

// verifySchemaValues compares the recorded activity columns and pragmas with what the Go store creates.
func verifySchemaValues(t *testing.T, path string) error {
	t.Helper()
	var recorded recordedSchema
	if err := readJSON(path, &recorded); err != nil {
		return err
	}
	pragmas := recorded.DefaultPragmas
	if !strings.EqualFold(pragmas.JournalMode, string(leaf.SqliteJournalWAL)) || !pragmas.ForeignKeys ||
		pragmas.BusyTimeoutMs != schemas.DefaultSQLiteBusyTimeoutMs {
		return fmt.Errorf("default pragmas %+v", pragmas)
	}
	created := createdJournal(t)
	columns := readColumns(t, created)
	for _, table := range recorded.Tables {
		if table.Name == activityTable {
			return sameColumns(columns, table.Columns)
		}
	}
	return errors.New("the schema has no activity table")
}

func sameColumns(got, want []fixtureColumn) error {
	if len(got) != len(want) {
		return fmt.Errorf("%d columns, want %d", len(want), len(got))
	}
	for index := range got {
		column, expected := got[index], want[index]
		if column.Name != expected.Name || column.Type != expected.Type || column.NotNull != expected.NotNull ||
			column.Pk != expected.Pk || !sameDefault(column.DfltValue, expected.DfltValue) {
			return fmt.Errorf("column %d is %+v, want %+v", index, expected, column)
		}
	}
	return nil
}

// verifyJournalValues replays the recorded journal on a copy and compares the pinned result.
func verifyJournalValues(t *testing.T, path string, manifest storageManifest) error {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	copied := filepath.Join(t.TempDir(), journalFile)
	if writeErr := os.WriteFile(copied, data, 0o600); writeErr != nil {
		return writeErr
	}
	store, err := Open(copied, Options{JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		return err
	}
	result := l1.VerifyJournalChain(rows)
	want := manifest.Expected
	if result.OK != want.OK || result.RowsChecked != want.RowsChecked || result.UnhashedPrefix != want.UnhashedPrefix {
		return fmt.Errorf("chain result %+v, want %+v", result, want)
	}
	return nil
}

func verifyOutcomeValues(path string) error {
	var outcomes recordedOutcomes
	if err := readJSON(path, &outcomes); err != nil {
		return err
	}
	if outcomes.ReferenceRevision != referenceRevision || outcomes.LockfileSHA256 != referenceLock {
		return fmt.Errorf("outcome header %+v", outcomes)
	}
	actions := map[string]string{
		"verified":     "journal.integrity.verified",
		"failed":       "journal.integrity.failed",
		"escaped":      "journal.integrity.failed",
		"damaged_head": "journal.integrity.failed",
	}
	names := make([]string, 0, len(outcomes.Cases))
	for _, item := range outcomes.Cases {
		names = append(names, item.Name)
		if err := verifyOutcomeRow(item.Row, actions[item.Name]); err != nil {
			return fmt.Errorf("%s: %w", item.Name, err)
		}
	}
	if !slices.Equal(names, []string{"verified", "failed", "escaped", "damaged_head"}) {
		return fmt.Errorf("outcome cases %v", names)
	}
	return nil
}

// verifyOutcomeRow checks the actor, target and action, and that the row hash binds the row.
func verifyOutcomeRow(row map[string]json.RawMessage, action string) error {
	fields := map[string]string{}
	for _, name := range []string{
		"id", "trace_id", "actor", "action_type", "target", "payload", "timestamp", "prev_hash", "row_hash",
	} {
		var value string
		if err := json.Unmarshal(row[name], &value); err != nil {
			return fmt.Errorf("column %s: %w", name, err)
		}
		fields[name] = value
	}
	if fields["actor"] != "system" || fields["target"] != "exactl-journal-verify" || fields["action_type"] != action {
		return fmt.Errorf("actor, target or action: %v", fields)
	}
	bound := l1.HashJournalRecord(fields["prev_hash"], l1.JournalActivity{
		ID: fields["id"], TraceID: fields["trace_id"], Actor: fields["actor"], ActionType: fields["action_type"],
		Timestamp: fields["timestamp"], Payload: fields["payload"],
	})
	if bound != fields["row_hash"] {
		return errors.New("the row hash does not bind the row")
	}
	return nil
}

// copyFixtureDir copies the committed fixtures for a tamper case.
func copyFixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	entries, err := os.ReadDir(fixtureDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		data, readErr := os.ReadFile(filepath.Join(fixtureDir(), entry.Name()))
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(filepath.Join(dir, entry.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func replaceInFile(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(old)) {
		t.Fatalf("%s does not hold %q", path, old)
	}
	if err = os.WriteFile(path, bytes.Replace(data, []byte(old), []byte(replacement), 1), 0o600); err != nil {
		t.Fatal(err)
	}
}

// refreshDigest records the current digest of one file, so only a value check can refuse the change.
func refreshDigest(t *testing.T, dir, name string) {
	t.Helper()
	path := filepath.Join(dir, manifestFile)
	var manifest storageManifest
	if err := readJSON(path, &manifest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	replaceInFile(t, path, manifest.Files[name], digest(data))
}

func changeJournalPayload(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open(driverName, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	statements := []string{
		`UPDATE activity SET payload = '{"a":2}' WHERE rowid = (SELECT max(rowid) FROM activity)`,
		"PRAGMA wal_checkpoint(TRUNCATE)",
	}
	for _, statement := range statements {
		if _, err = db.ExecContext(context.Background(), statement); err != nil {
			t.Fatal(err)
		}
	}
}

func tamperCases() map[string]func(t *testing.T, dir string) {
	changed := func(name, old, replacement string, refresh bool) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			t.Helper()
			replaceInFile(t, filepath.Join(dir, name), old, replacement)
			if refresh {
				refreshDigest(t, dir, name)
			}
		}
	}
	return map[string]func(t *testing.T, dir string){
		"schema byte":  changed(schemaFile, `"leases"`, `"leasez"`, false),
		"journal byte": changed(journalFile, "SQLite format 3", "SQLite format 4", false),
		"outcome byte": changed(outcomeFile, `"system"`, `"systen"`, false),
		"missing file": func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, schemaFile)); err != nil {
				t.Fatal(err)
			}
		},
		"extra file": func(t *testing.T, dir string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "extra.json"), []byte("{}"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"schema column":  changed(schemaFile, `"prev_hash"`, `"prior_hash"`, true),
		"schema pragma":  changed(schemaFile, `"busy_timeout_ms": 5000`, `"busy_timeout_ms": 1`, true),
		"outcome actor":  changed(outcomeFile, `"actor": "system"`, `"actor": "daemon"`, true),
		"outcome target": changed(outcomeFile, `exactl-journal-verify`, `exactl-journal-verifz`, true),
		"outcome payload": changed(
			outcomeFile, `\"rows_checked\":8`, `\"rows_checked\":9`, true,
		),
		"journal payload": func(t *testing.T, dir string) {
			t.Helper()
			changeJournalPayload(t, filepath.Join(dir, journalFile))
			refreshDigest(t, dir, journalFile)
		},
	}
}

func TestStorageSchemaFixtureDigests(t *testing.T) {
	if err := verifyFixtureDir(t, fixtureDir()); err != nil {
		t.Fatal(err)
	}
	for name, tamper := range tamperCases() {
		t.Run(name, func(t *testing.T) {
			dir := copyFixtureDir(t)
			tamper(t, dir)
			if err := verifyFixtureDir(t, dir); err == nil {
				t.Fatal("a tampered fixture was accepted")
			}
		})
	}
}
