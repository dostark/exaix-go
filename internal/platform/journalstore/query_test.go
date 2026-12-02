package journalstore

import (
	"context"
	"errors"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"modernc.org/sqlite"
)

const queryTestInsert = "INSERT INTO activity(id, trace_id, actor, action_type, payload) " +
	"VALUES ('new', 't', 'a', 'test.event', '{}')"

func assertQueryPragma(t *testing.T, store *QueryStore, name string, want int) {
	t.Helper()
	var got int
	if err := store.handle.Conn().QueryRowContext(t.Context(), name).Scan(&got); err != nil || got != want {
		t.Fatalf("%s = %d, want %d: %v", name, got, want, err)
	}
}

func assertReadOnlyInsert(t *testing.T, store *QueryStore) {
	t.Helper()
	_, err := store.handle.Conn().ExecContext(t.Context(), queryTestInsert)
	driverErr, ok := errors.AsType[*sqlite.Error](err)
	if !ok || driverErr.Code() != sqliteReadOnly {
		t.Fatalf("insert returned %v, want SQLite read-only code %d", err, sqliteReadOnly)
	}
}

func TestQueryStoreCannotWrite(t *testing.T) {
	path := copyReferenceJournal(t)
	store, err := OpenQuery(t.Context(), path, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	assertQueryPragma(t, store, "PRAGMA query_only", 1)
	assertQueryPragma(t, store, "PRAGMA trusted_schema", 0)
	for _, limit := range []int{0, MaxListLimit + 1} {
		if _, limitErr := store.List(t.Context(), ActivityFilter{Limit: limit}, ListOptions{}); limitErr == nil {
			t.Fatalf("read accepted limit %d", limit)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	rows, err := store.List(ctx, ActivityFilter{Limit: 1}, ListOptions{})
	if err != nil || len(rows) != 1 {
		t.Fatalf("list did not use the single reserved connection: %v, rows %d", err, len(rows))
	}
	assertReadOnlyInsert(t, store)
	if _, err = store.handle.Conn().ExecContext(t.Context(), "PRAGMA query_only(0)"); err != nil {
		t.Fatal(err)
	}
	assertQueryPragma(t, store, "PRAGMA query_only", 0)
	assertReadOnlyInsert(t, store)
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	writable, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = writable.Close() }()
	if _, err = writable.db.ExecContext(t.Context(), queryTestInsert); err != nil {
		t.Fatalf("control insert is invalid: %v", err)
	}
}

func TestQueryStoreCloseZeroAndNil(t *testing.T) {
	var nilStore *QueryStore
	if err := nilStore.Close(); err != nil {
		t.Fatalf("nil QueryStore.Close returned %v", err)
	}
	var zeroStore QueryStore
	if err := zeroStore.Close(); err != nil {
		t.Fatalf("zero QueryStore.Close returned %v", err)
	}
}

func TestOpenQueryDoesNotRecover(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("the crash evidence covers linux/amd64")
	}
	path := copyReferenceJournal(t)
	leaveHotJournal(t, path)
	before := map[string]string{}
	for _, file := range []string{path, path + rollbackSuffix} {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		before[file] = digest(data)
	}
	store, err := OpenQuery(t.Context(), path, QueryOptions{})
	if store != nil || KindOf(err) != StoreOpenFailed || err == nil {
		t.Fatalf("open returned %v, want open_failed and no handle", err)
	}
	for file, want := range before {
		data, readErr := os.ReadFile(file)
		if readErr != nil || digest(data) != want {
			t.Fatalf("query changed %s: %v", file, readErr)
		}
	}
	recoveryPath := copyReferenceJournal(t)
	original := journalRowsOf(t, recoveryPath)
	leaveHotJournal(t, recoveryPath)
	if recovered := journalRowsOf(t, recoveryPath); !reflect.DeepEqual(recovered, original) {
		t.Fatal("the writer did not recover its copy to the original rows")
	}
}

func TestQueryStoreListRefusalReleasesTheReadTransaction(t *testing.T) {
	path := copyReferenceJournal(t)
	writable, err := Open(path, Options{})
	if err != nil {
		t.Fatal(err)
	}
	large := strings.Repeat("x", MaxListBytes+1)
	if _, err = writable.db.ExecContext(t.Context(), "UPDATE activity SET payload=?", large); err != nil {
		_ = writable.Close()
		t.Fatal(err)
	}
	if err = writable.Close(); err != nil {
		t.Fatal(err)
	}
	store, err := OpenQuery(t.Context(), path, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		options := ActivityFilter{Limit: 1}
		if _, err = store.List(t.Context(), options, ListOptions{}); KindOf(err) != StoreResultTooLarge {
			t.Fatalf("list returned %v, want result_too_large", err)
		}
	}
	if _, err = store.HeadSequence(t.Context()); err != nil {
		t.Fatalf("store unusable after a refusal: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- store.Close() }()
	select {
	case err = <-done:
		if err != nil {
			t.Fatalf("close: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("store close hung after a list refusal")
	}
}
