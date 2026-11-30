package journalstore

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

// activityDDL builds a create statement from the pinned columns and the extra clause.
func activityDDL(columns, clause string) string {
	return "CREATE TABLE activity (" + columns + clause + ")"
}

func storeWithSchema(t *testing.T, statements ...string) *Store {
	t.Helper()
	store := openCreated(t)
	for _, statement := range statements {
		if _, err := store.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	return store
}

func assertAppendRefused(t *testing.T, store *Store) {
	t.Helper()
	if kind := KindOf(store.CheckSchema(t.Context())); kind != StoreSchemaRefused {
		t.Fatalf("CheckSchema returned %q, want %q", kind, StoreSchemaRefused)
	}
	before := activityCount(t, store)
	_, err := store.AppendInputs(t.Context(), []l1.JournalInput{appendInput("row-1", "trace-1")})
	if KindOf(err) != StoreSchemaRefused || activityCount(t, store) != before {
		t.Fatalf("append returned %v, count %d, want %d", err, activityCount(t, store), before)
	}
}

func TestCheckSchemaRejectsTriggerAnyCase(t *testing.T) {
	for _, table := range []string{"ACTIVITY", "Activity", "activity"} {
		t.Run(table, func(t *testing.T) {
			store := storeWithSchema(t,
				activityDDL(divergentColumns, ""),
				"CREATE TABLE victim (x)",
				"CREATE TRIGGER t1 AFTER INSERT ON "+table+" BEGIN INSERT INTO victim VALUES (new.id); END",
			)
			assertAppendRefused(t, store)
			var rows int
			if err := store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM victim").Scan(&rows); err != nil {
				t.Fatal(err)
			}
			if rows != 0 {
				t.Fatalf("the trigger ran %d times", rows)
			}
		})
	}
}

func hostileSchemas() map[string][]string {
	replaceOn := func(old, replacement string) string { return replaceOnce(divergentColumns, old, replacement) }
	return map[string][]string{
		"unique replace": {activityDDL(divergentColumns, ", UNIQUE (actor) ON CONFLICT REPLACE")},
		"unique ignore":  {activityDDL(divergentColumns, ", UNIQUE (actor) ON CONFLICT IGNORE")},
		"primary key replace": {
			activityDDL(replaceOn("id TEXT PRIMARY KEY", "id TEXT PRIMARY KEY ON CONFLICT REPLACE"), ""),
		},
		"collation": {activityDDL(replaceOn("actor TEXT NOT NULL", "actor TEXT NOT NULL COLLATE NOCASE"), "")},
		"generated rowid": {
			activityDDL(divergentColumns, ", rowid INTEGER GENERATED ALWAYS AS (-length(id)) VIRTUAL"),
		},
		"check clause": {activityDDL(divergentColumns, ", CHECK (actor <> '')")},
		"letter that only Unicode folds": {
			activityDDL(replaceOn("prompt_tokens INTEGER", "prompt_to\u212aens INTEGER"), ""),
		},
		"without rowid": {activityDDL(divergentColumns, "") + " WITHOUT ROWID"},
		"virtual table": {
			"CREATE VIRTUAL TABLE activity USING fts5(id, trace_id, actor, action_type, timestamp, payload, " +
				"prev_hash, row_hash)",
		},
		"unique index": {activityDDL(divergentColumns, ""), "CREATE UNIQUE INDEX u1 ON activity(actor)"},
		"clause behind a comment marker in a literal": {
			activityDDL(replaceOn("target TEXT", "target TEXT DEFAULT '--'"), ", UNIQUE (actor) ON CONFLICT IGNORE"),
		},
		"clause behind a block marker in a literal": {
			activityDDL(
				replaceOn("target TEXT", "target TEXT DEFAULT '/*'"),
				", UNIQUE (actor) ON CONFLICT IGNORE, CHECK (actor <> '*/')",
			),
		},
	}
}

func TestCheckSchemaRejectsConstraintClauses(t *testing.T) {
	for name, statements := range hostileSchemas() {
		t.Run(name, func(t *testing.T) { assertAppendRefused(t, storeWithSchema(t, statements...)) })
	}
}

func TestCheckSchemaAcceptsMigrationJournal(t *testing.T) {
	path := copyReferenceJournal(t)
	migration, err := Open(path, Options{JournalMode: leaf.SqliteJournalWAL})
	if err != nil {
		t.Fatalf("the migration journal was refused: %v", err)
	}
	t.Cleanup(func() { _ = migration.Close() })
	if err = migration.CheckSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	created := openCreated(t)
	if err = created.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = created.CheckSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	respaced := storeWithSchema(t, "CREATE TABLE activity (\n  /* one */ "+
		strings.ToUpper(divergentColumns[:1])+divergentColumns[1:]+" -- end\n)")
	if err = respaced.CheckSchema(t.Context()); err != nil {
		t.Fatalf("comments and spacing changed the verdict: %v", err)
	}
}

func TestInsertRecordRequiresTheStoredRow(t *testing.T) {
	store := storeWithSchema(t, activityDDL(divergentColumns, ", UNIQUE (actor) ON CONFLICT IGNORE"))
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback() })
	first, err := l1.EncodeJournalRecord(appendInput("row-1", "trace-1"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = insertRecord(t.Context(), tx, first); err != nil {
		t.Fatal(err)
	}
	second, err := l1.EncodeJournalRecord(appendInput("row-2", "trace-2"), first.RowHash)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = insertRecord(t.Context(), tx, second); KindOf(err) != StoreWriteFailed {
		t.Fatalf("an ignored insert returned %v", err)
	}
}

func TestAppendRefusesMalformedHead(t *testing.T) {
	store := openCreated(t)
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	inputs := []l1.JournalInput{appendInput("row-1", "trace-1")}
	if _, err := store.AppendInputs(t.Context(), inputs); err != nil {
		t.Fatal(err)
	}
	record, err := l1.EncodeJournalRecord(appendInput("audit-1", "trace-audit"), "")
	if err != nil {
		t.Fatal(err)
	}
	for _, head := range []string{"NOTHEX", "", strings.Repeat("A", 64)} {
		if _, err = store.db.ExecContext(t.Context(), "UPDATE activity SET row_hash = ?", head); err != nil {
			t.Fatal(err)
		}
		calls := map[string]func(context.Context) error{
			"append inputs": func(ctx context.Context) error {
				_, appendErr := store.AppendInputs(ctx, []l1.JournalInput{appendInput("row-2", "trace-2")})
				return appendErr
			},
			"audit append": func(ctx context.Context) error {
				_, appendErr := store.Append(ctx, record, "operation-1")
				return appendErr
			},
			"write tx": func(ctx context.Context) error {
				_, txErr := store.WithWriteTx(ctx, func(tx l1.JournalTx) error {
					return tx.AppendInputs([]l1.JournalInput{appendInput("row-3", "trace-3")})
				})
				return txErr
			},
		}
		for name, call := range calls {
			if err = call(t.Context()); !errors.Is(err, l1.ErrInvalidJournalInput) {
				t.Fatalf("head %q, %s returned %v", head, name, err)
			}
		}
		if count := activityCount(t, store); count != 1 {
			t.Fatalf("head %q: %d rows", head, count)
		}
	}
}
