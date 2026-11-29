//layercheck:host-test copies the recorded journal and releases one real effect

package l1_test

import (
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
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true,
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
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true,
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
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true,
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
