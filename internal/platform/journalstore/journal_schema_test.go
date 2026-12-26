package journalstore

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	schemaFixture = "testdata/reference/storage_schema.json"
	journalSource = "testdata/reference/ts_journal.db"
	journalRows   = 10
)

type fixtureColumn struct {
	Name      string  `json:"name"`
	Type      string  `json:"type"`
	NotNull   int     `json:"notnull"`
	DfltValue *string `json:"dflt_value"`
	Pk        int     `json:"pk"`
}

type fixtureIndex struct {
	Name    string   `json:"name"`
	Unique  int      `json:"unique"`
	Columns []string `json:"columns"`
}

type fixtureTable struct {
	Name    string          `json:"name"`
	Columns []fixtureColumn `json:"columns"`
	Indexes []fixtureIndex  `json:"indexes"`
}

type schemaFixtureFile struct {
	Tables []fixtureTable `json:"tables"`
}

func loadActivityFixture(t *testing.T) fixtureTable {
	t.Helper()
	data, err := os.ReadFile(schemaFixture)
	if err != nil {
		t.Fatal(err)
	}
	var file schemaFixtureFile
	if err = json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	for _, table := range file.Tables {
		if table.Name == activityTable {
			return table
		}
	}
	t.Fatal("the fixture has no activity table")
	return fixtureTable{}
}

func openCreated(t *testing.T) *Store {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "journal.db"), Options{
		JournalMode: leaf.SqliteJournalWAL, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestEnsureSchemaMatchesPinnedLogicalSchema(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	fixture := loadActivityFixture(t)
	assertFixtureColumns(t, readColumns(t, store), fixture.Columns)
	assertFixtureIndexes(t, readIndexes(t, store), fixture.Indexes)
}

func readColumns(t *testing.T, store *Store) []fixtureColumn {
	t.Helper()
	rows, err := store.db.QueryContext(context.Background(), "PRAGMA table_info(activity)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var columns []fixtureColumn
	for rows.Next() {
		var column fixtureColumn
		var cid int
		scanErr := rows.Scan(&cid, &column.Name, &column.Type, &column.NotNull, &column.DfltValue, &column.Pk)
		if scanErr != nil {
			t.Fatal(scanErr)
		}
		columns = append(columns, column)
	}
	return columns
}

func assertFixtureColumns(t *testing.T, columns, want []fixtureColumn) {
	t.Helper()
	if len(columns) != len(want) {
		t.Fatalf("%d columns, want %d", len(columns), len(want))
	}
	for index := range columns {
		got := columns[index]
		expected := want[index]
		if got.Name != expected.Name || got.Type != expected.Type || got.NotNull != expected.NotNull ||
			got.Pk != expected.Pk || !sameDefault(expected.DfltValue, got.DfltValue) {
			t.Fatalf("column %d is %+v, want %+v", index, got, expected)
		}
	}
}

func assertFixtureIndexes(t *testing.T, got, fixture []fixtureIndex) {
	t.Helper()
	byName := make(map[string]fixtureIndex, len(got))
	for _, index := range got {
		byName[index.Name] = index
	}
	expected := []struct {
		name    string
		columns []string
	}{
		{name: "idx_activity_trace", columns: []string{"trace_id"}},
		{name: "idx_activity_time", columns: []string{"timestamp"}},
		{name: "idx_activity_actor", columns: []string{"actor"}},
		{name: "idx_activity_agent_role", columns: []string{"agent_role"}},
		{name: "idx_activity_actor_type", columns: []string{"actor_type"}},
		{name: "idx_activity_runner_kind", columns: []string{"runner_kind"}},
	}
	for _, want := range expected {
		index, ok := byName[want.name]
		if !ok {
			t.Fatalf("index %s is missing", want.name)
		}
		if !slices.Equal(index.Columns, want.columns) {
			t.Fatalf("index %s has columns %v, want %v", want.name, index.Columns, want.columns)
		}
	}
	for _, want := range fixture {
		if strings.HasPrefix(want.Name, "sqlite_autoindex") {
			continue
		}
		index, ok := byName[want.Name]
		if !ok {
			t.Fatalf("fixture index %s is missing", want.Name)
		}
		if !slices.Equal(index.Columns, want.Columns) || index.Unique != want.Unique {
			t.Fatalf("index %s is %+v, want %+v", want.Name, index, want)
		}
	}
}

func sameDefault(want, got *string) bool {
	if want == nil || got == nil {
		return want == nil && got == nil
	}
	fold := func(value string) string { return strings.ToLower(strings.Join(strings.Fields(value), "")) }
	return fold(*want) == fold(*got)
}

func readIndexes(t *testing.T, store *Store) []fixtureIndex {
	t.Helper()
	rows, err := store.db.QueryContext(context.Background(), "PRAGMA index_list(activity)")
	if err != nil {
		t.Fatal(err)
	}
	var indexes []fixtureIndex
	for rows.Next() {
		var seq, unique, partial int
		var name, origin string
		if err = rows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
			_ = rows.Close()
			t.Fatal(err)
		}
		if origin == "pk" {
			continue
		}
		index := fixtureIndex{Name: name, Unique: unique}
		index.Columns = indexColumns(t, store, name)
		indexes = append(indexes, index)
	}
	_ = rows.Close()
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return indexes
}

func indexColumns(t *testing.T, store *Store, name string) []string {
	t.Helper()
	rows, err := store.db.QueryContext(context.Background(), "PRAGMA index_info("+name+")")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var columns []string
	for rows.Next() {
		var seq, cid int
		var column string
		if err = rows.Scan(&seq, &cid, &column); err != nil {
			t.Fatal(err)
		}
		columns = append(columns, column)
	}
	return columns
}

const divergentColumns = `id TEXT PRIMARY KEY, trace_id TEXT NOT NULL, actor TEXT NOT NULL,
	actor_type TEXT, agent_role TEXT, runner_kind TEXT, action_type TEXT NOT NULL, target TEXT,
	payload TEXT NOT NULL, prompt_tokens INTEGER DEFAULT 0, completion_tokens INTEGER DEFAULT 0,
	cost_usd REAL DEFAULT 0.0, cache_read_tokens INTEGER, cache_creation_tokens INTEGER,
	timestamp DATETIME DEFAULT (datetime('now')), prev_hash TEXT, row_hash TEXT`

func TestCheckSchemaRejectsDivergentTable(t *testing.T) {
	statements := map[string]string{
		"missing row_hash": "CREATE TABLE activity (" +
			divergentColumns[:len(divergentColumns)-len(", row_hash TEXT")] + ")",
		"payload nullable": "CREATE TABLE activity (" +
			replaceOnce(divergentColumns, "payload TEXT NOT NULL", "payload TEXT") + ")",
	}
	for name, statement := range statements {
		t.Run(name, func(t *testing.T) {
			store := openCreated(t)
			if _, err := store.db.ExecContext(context.Background(), statement); err != nil {
				t.Fatal(err)
			}
			if kind := KindOf(store.CheckSchema(context.Background())); kind != StoreSchemaRefused {
				t.Fatalf("returned %q, want %q", kind, StoreSchemaRefused)
			}
		})
	}
}

func replaceOnce(source, old, replacement string) string {
	for index := 0; index+len(old) <= len(source); index++ {
		if source[index:index+len(old)] == old {
			return source[:index] + replacement + source[index+len(old):]
		}
	}
	return source
}

func TestCheckSchemaRejectsTrigger(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	trigger := "CREATE TRIGGER activity_after AFTER INSERT ON activity BEGIN SELECT 1; END"
	if _, err := store.db.ExecContext(context.Background(), trigger); err != nil {
		t.Fatal(err)
	}
	if kind := KindOf(store.CheckSchema(context.Background())); kind != StoreSchemaRefused {
		t.Fatalf("returned %q, want %q", kind, StoreSchemaRefused)
	}
}

// copyReferenceJournal copies the recorded migration journal into a temporary directory.
func copyReferenceJournal(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(journalSource)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "journal.db")
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestEnsureSchemaIsIdempotent(t *testing.T) {
	path := copyReferenceJournal(t)
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL, Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	for run := range 2 {
		if err = store.EnsureSchema(context.Background()); err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
	}
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != journalRows {
		t.Fatalf("got %d rows, want %d", len(rows), journalRows)
	}
}

func TestOpenWithoutCreateRefusesAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL})
	if kind := KindOf(err); kind != StoreNotJournal {
		t.Fatalf("returned %q, want %q", kind, StoreNotJournal)
	}
	if info, statErr := os.Stat(path); statErr != nil || info.Size() != 0 {
		t.Fatalf("the refused file changed: %v, %v", info, statErr)
	}
}

func TestEnsureSchemaRequiresCreate(t *testing.T) {
	path := copyReferenceJournal(t)
	store, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if _, err = store.db.ExecContext(t.Context(), "DROP TABLE activity"); err != nil {
		t.Fatal(err)
	}
	if kind := KindOf(store.EnsureSchema(t.Context())); kind != StoreNotJournal {
		t.Fatalf("returned %q, want %q", kind, StoreNotJournal)
	}
}
