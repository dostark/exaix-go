package configstore

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modernc.org/sqlite"
)

const (
	insertOverride = "INSERT INTO config_overrides(key, value) VALUES (?, ?)"
	sqliteReadOnly = 8
)

func copyStoreFixture(t *testing.T, name string) (root, path string) {
	t.Helper()
	root = t.TempDir()
	dir := filepath.Join(root, ".exa")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(oracleDir(), name+".db"))
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(dir, "config.db")
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return root, path
}

func mutateStore(t *testing.T, path, statement string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err = db.ExecContext(t.Context(), statement, args...); err != nil {
		t.Fatal(err)
	}
}

func expectOpenKind(t *testing.T, root string, want ErrorKind) {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if store != nil {
		_ = store.Close()
	}
	if store != nil || KindOf(err) != want {
		t.Fatalf("opened store %v, got %v, want %q", store, err, want)
	}
}

func TestConfigStoreAdmitsPinnedSchema(t *testing.T) {
	for name, tc := range map[string]struct {
		sql  string
		kind ErrorKind
	}{
		"missing": {"DROP TABLE config_overrides", NotConfigStore},
		"view": {
			"DROP TABLE config_overrides; CREATE VIEW config_overrides AS SELECT 1 AS id",
			SchemaRefused,
		},
		"virtual": {
			"DROP TABLE config_overrides; CREATE VIRTUAL TABLE config_overrides USING fts5(value)",
			SchemaRefused,
		},
		"changed DDL": {"ALTER TABLE config_overrides ADD COLUMN extra TEXT", SchemaRefused},
		"trigger": {
			"CREATE TRIGGER custom AFTER INSERT ON config_overrides BEGIN SELECT 1; END",
			SchemaRefused,
		},
		"unique index": {"CREATE UNIQUE INDEX custom ON config_overrides(key, id)", SchemaRefused},
	} {
		t.Run(name, func(t *testing.T) {
			root, path := copyStoreFixture(t, "set-second")
			mutateStore(t, path, tc.sql)
			expectOpenKind(t, root, tc.kind)
		})
	}
	root, path := copyStoreFixture(t, "set-second")
	mutateStore(t, path, "CREATE TABLE unrelated (value TEXT); CREATE TABLE pragma_index_list (id INTEGER)")
	store := requireStore(t, root)
	shadowConfigTable(t, store.handle.Conn())
	row, found, err := store.Latest(t.Context(), configKey)
	if err != nil || !found || row.Value == nil || *row.Value != "2500" {
		t.Fatalf("latest pinned override = %+v, %v, %v", row, found, err)
	}
}

func shadowConfigTable(t *testing.T, conn *sql.Conn) {
	t.Helper()
	for _, statement := range []string{
		"PRAGMA query_only(0)",
		"CREATE TEMP TABLE config_overrides (unrelated TEXT)",
		"PRAGMA query_only(1)",
	} {
		if _, err := conn.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
}

func requireStore(t *testing.T, root string) *Store {
	t.Helper()
	store, err := OpenRead(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestConfigStoreCannotWrite(t *testing.T) {
	root, path := copyStoreFixture(t, "set-second")
	store := requireStore(t, root)
	conn := store.handle.Conn()
	checkStorePragma(t, conn, "PRAGMA query_only", 1)
	checkStorePragma(t, conn, "PRAGMA trusted_schema", 0)
	checkStoreInsert(t, conn)
	if _, err := conn.ExecContext(t.Context(), "PRAGMA query_only(0)"); err != nil {
		t.Fatal(err)
	}
	checkStorePragma(t, conn, "PRAGMA query_only", 0)
	checkStoreInsert(t, conn)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	mutateStore(t, path, insertOverride, configKey, "2000")
}

func checkStorePragma(t *testing.T, conn *sql.Conn, query string, want int) {
	t.Helper()
	var got int
	if err := conn.QueryRowContext(t.Context(), query).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %d, want %d: %v", query, got, want, err)
	}
}

func checkStoreInsert(t *testing.T, conn *sql.Conn) {
	t.Helper()
	_, err := conn.ExecContext(t.Context(), insertOverride, configKey, "2000")
	if driver, ok := errors.AsType[*sqlite.Error](err); !ok || driver.Code() != sqliteReadOnly {
		t.Fatalf("insert returned %v, want SQLite read-only", err)
	}
}

func TestConfigSelectedRowLimits(t *testing.T) {
	t.Run("UTF-8 byte limit inclusive", func(t *testing.T) {
		checkLatestByteLimit(t)
	})
	for name, value := range map[string]string{
		"invalid UTF-8": "CAST(X'FF' AS TEXT)",
		"BLOB":          "X'3030'",
	} {
		t.Run(name, func(t *testing.T) {
			root, path := copyStoreFixture(t, "set-second")
			mutateStore(t, path, "UPDATE config_overrides SET value="+value)
			_, _, err := requireStore(t, root).Latest(t.Context(), configKey)
			if KindOf(err) != InvalidRow {
				t.Fatalf("read returned %v, want %q", err, InvalidRow)
			}
		})
	}
	for _, name := range []string{"encoding-utf16le", "encoding-utf16be"} {
		t.Run(name, func(t *testing.T) {
			root, _ := copyStoreFixture(t, name)
			expectOpenKind(t, root, SchemaRefused)
		})
	}
}

func checkLatestByteLimit(t *testing.T) {
	t.Helper()
	root, path := copyStoreFixture(t, "set-second")
	const source, swap, date, prefix = "資料", "restart", "clock", "é\x00"
	padding := MaxConfigResultBytes - len(source+swap+date+prefix)
	value := prefix + strings.Repeat("x", padding)
	mutateStore(t, path, "PRAGMA journal_mode=DELETE")
	const insert = "INSERT INTO config_overrides(key,value,source,swap_class,created_at) VALUES (?,?,?,?,?)"
	mutateStore(t, path, insert, configKey, value, source, swap, date)
	store := requireStore(t, root)
	row, found, err := store.Latest(t.Context(), configKey)
	if err != nil || !found || row.Value == nil || *row.Value != value {
		t.Fatalf("inclusive limit returned found=%v, error=%v", found, err)
	}
	mutateStore(t, path, insert, configKey, value, source, swap, date+"x")
	if _, _, err = store.Latest(t.Context(), configKey); KindOf(err) != ResultTooLarge {
		t.Fatalf("one extra byte returned %v", err)
	}
}

func TestConfigStoreBoundaryGuards(t *testing.T) {
	t.Run("empty root fails closed", func(t *testing.T) {
		root, _ := copyStoreFixture(t, "set-second")
		t.Chdir(root)
		for _, bad := range []string{"", "   "} {
			expectOpenKind(t, bad, OpenFailed)
		}
	})
	t.Run("nil and zero close", func(t *testing.T) {
		var nilStore *Store
		if err := nilStore.Close(); err != nil {
			t.Fatalf("nil Store.Close returned %v", err)
		}
		var zeroStore Store
		if err := zeroStore.Close(); err != nil {
			t.Fatalf("zero Store.Close returned %v", err)
		}
	})
	t.Run("history limit bounds", func(t *testing.T) {
		root, _ := copyStoreFixture(t, "set-second")
		store := requireStore(t, root)
		for _, limit := range []int{-1, 0, MaxHistoryLimit + 1} {
			if _, err := store.History(t.Context(), configKey, limit); err == nil {
				t.Fatalf("History accepted out-of-range limit %d", limit)
			}
		}
	})
}
