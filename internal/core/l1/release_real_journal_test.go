//layercheck:host-test copies the recorded journal and releases one real effect

package l1_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func copyJournalFixture(t *testing.T) (string, []l1.JournalChainRow) {
	t.Helper()
	data, err := os.ReadFile("../../platform/journalstore/testdata/reference/ts_journal.db")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "journal.db")
	if err = os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := store.ChainRows(t.Context())
	_ = store.Close()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) == 0 || rows[len(rows)-1].RowHash == nil {
		t.Fatal("the recorded journal has no head")
	}
	return path, rows
}

func releaseOnRealJournal(
	t *testing.T, adapter *l1.TrustedDispatch, store *journalstore.Store, order *[]string,
) l1.ReleaseResult {
	t.Helper()
	effect := &recordingEffect{order: order}
	result, err := adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: order}, Apply: effect.Apply,
	}, store)
	if err != nil {
		t.Fatal(err)
	}
	if !effect.applied {
		t.Fatal("the effect did not run")
	}
	return result
}

func TestReleaseAfterAuditReleasesOnRealJournal(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	path, before := copyJournalFixture(t)
	oldHead := *before[len(before)-1].RowHash
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	order := []string{}
	result := releaseOnRealJournal(t, adapter, store, &order)
	if result.Receipt.PrevHash != oldHead || result.Record.PrevHash != oldHead {
		t.Fatalf("receipt %+v did not link to the old head", result.Receipt)
	}
	after, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before)+1 {
		t.Fatalf("got %d rows, want %d", len(after), len(before)+1)
	}
	last := after[len(after)-1]
	if last.PrevHash == nil || *last.PrevHash != oldHead || last.RowHash == nil ||
		*last.RowHash != result.Receipt.Digest {
		t.Fatalf("stored row %+v does not bind the receipt %+v", last, result.Receipt)
	}
	if verified := l1.VerifyJournalChain(after); !verified.OK {
		t.Fatalf("the extended chain did not verify: %+v", verified)
	}
}

func TestReleaseAfterAuditDoesNotReleaseWithoutAck(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	path, _ := copyJournalFixture(t)
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	order := []string{}
	effect := &recordingEffect{order: &order}
	_, err = adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, store)
	category, ok := l1.IsReleaseError(err)
	if !ok || category != l1.ReleaseRejectedSink {
		t.Fatalf("got %v, want a sink refusal", err)
	}
	if effect.applied {
		t.Fatal("a failed append released the effect")
	}
}

// The definition check refuses this table before the insert, so no row and no effect result.
func TestReleaseWithholdsOnAHostileDefinition(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	path, _ := copyJournalFixture(t)
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	earlier := []l1.JournalInput{{
		ID: "earlier", TraceID: "t", Actor: "a", ActionType: "x", Timestamp: releaseTime(),
	}}
	if _, err = store.AppendInputs(t.Context(), earlier); err != nil {
		t.Fatal(err)
	}
	// The store imports the driver, so this test can rebuild the table as a hostile file would.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	for _, statement := range []string{
		"ALTER TABLE activity RENAME TO moved",
		"CREATE TABLE activity (id TEXT PRIMARY KEY, trace_id TEXT NOT NULL, actor TEXT NOT NULL, " +
			"actor_type TEXT, agent_role TEXT, runner_kind TEXT, action_type TEXT NOT NULL, target TEXT, " +
			"payload TEXT NOT NULL, prompt_tokens INTEGER DEFAULT 0, completion_tokens INTEGER DEFAULT 0, " +
			"cost_usd REAL DEFAULT 0.0, cache_read_tokens INTEGER, cache_creation_tokens INTEGER, " +
			"timestamp DATETIME DEFAULT (datetime('now')), prev_hash TEXT, row_hash TEXT, " +
			"UNIQUE (prompt_tokens) ON CONFLICT IGNORE)",
		"INSERT INTO activity SELECT * FROM moved ORDER BY rowid LIMIT 1",
	} {
		if _, err = db.ExecContext(t.Context(), statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	order := []string{}
	effect := &recordingEffect{order: &order}
	_, err = adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, store)
	if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedSink {
		t.Fatalf("got %v, want a sink refusal", err)
	}
	if effect.applied {
		t.Fatal("an unstored audit row released the effect")
	}
}

func TestReleaseAfterAuditDoesNotReleaseOnTriggeredJournal(t *testing.T) {
	adapter, _ := newReleaseFixture(t)
	path, _ := copyJournalFixture(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store, err := journalstore.Open(path, journalstore.Options{
		JournalMode: leaf.SqliteJournalWAL, Create: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	trigger := "CREATE TRIGGER t1 AFTER INSERT ON ACTIVITY BEGIN SELECT 1; END"
	if _, err = db.ExecContext(t.Context(), trigger); err != nil {
		t.Fatal(err)
	}
	order := []string{}
	effect := &recordingEffect{order: &order}
	_, err = adapter.ReleaseAfterAudit(t.Context(), releaseTime(), l1.ProtectedEffect{
		Operation: releaseOperation, Identity: "effect-1", Lease: &recordingLease{order: &order}, Apply: effect.Apply,
	}, store)
	if category, ok := l1.IsReleaseError(err); !ok || category != l1.ReleaseRejectedSink || effect.applied {
		t.Fatalf("got %v, applied %t", err, effect.applied)
	}
}
