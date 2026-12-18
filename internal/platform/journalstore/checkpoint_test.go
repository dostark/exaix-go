package journalstore

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestJournalAckLastRowID(t *testing.T) {
	store, path := openCheckpointTestStore(t)
	ack := assertAppendInputsRowID(t, store)
	assertZeroRowAcks(t, store)
	assertWriteTxRowID(t, store, ack)
	receipt := assertAuditAppendReceipt(t, store)
	rows := assertChainRowSequences(t, store, ack, receipt)
	assertQueryChainRowSequences(t, path, rows)
}

func openCheckpointTestStore(t *testing.T) (store *Store, path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "journal.db")
	opened, err := Open(path, Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	store = opened
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(context.Background()); err != nil {
		t.Fatal(err)
	}
	return store, path
}

func assertAppendInputsRowID(t *testing.T, store *Store) l1.JournalAck {
	t.Helper()
	ack, err := store.AppendInputs(context.Background(), []l1.JournalInput{
		appendInput("uuid-row-a", "trace-a"), appendInput("uuid-row-b", "trace-b"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ack.Rows != 2 || ack.LastRowID != "uuid-row-b" || ack.LastSequence == 0 || ack.FirstSequence == 0 {
		t.Fatalf("AppendInputs ack = %+v", ack)
	}
	if ack.LastRowID == "1" || ack.LastRowID == "2" {
		t.Fatalf("LastRowID collapsed to a sequence: %+v", ack)
	}
	return ack
}

func assertZeroRowAcks(t *testing.T, store *Store) {
	t.Helper()
	ctx := context.Background()
	empty, err := store.WithWriteTx(ctx, func(l1.JournalTx) error { return nil })
	if err != nil || empty.Rows != 0 || empty.LastRowID != "" {
		t.Fatalf("zero-row WithWriteTx ack = %+v, %v", empty, err)
	}
	emptyAppend, err := store.AppendInputs(ctx, nil)
	if err != nil || emptyAppend.Rows != 0 || emptyAppend.LastRowID != "" {
		t.Fatalf("zero-row AppendInputs ack = %+v, %v", emptyAppend, err)
	}
}

func assertWriteTxRowID(t *testing.T, store *Store, batch l1.JournalAck) {
	t.Helper()
	tx, err := store.WithWriteTx(context.Background(), func(tx l1.JournalTx) error {
		return tx.AppendInputs([]l1.JournalInput{
			appendInput("uuid-row-c", "trace-c"), appendInput("uuid-row-d", "trace-d"),
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Rows != 2 || tx.LastRowID != "uuid-row-d" || tx.LastSequence != batch.LastSequence+2 {
		t.Fatalf("WithWriteTx ack = %+v", tx)
	}
}

func assertAuditAppendReceipt(t *testing.T, store *Store) l1.AuditReceipt {
	t.Helper()
	record, err := l1.EncodeJournalRecord(appendInput("uuid-row-e", "trace-e"), "")
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := store.Append(context.Background(), record, "op-audit")
	if err != nil {
		t.Fatal(err)
	}
	if receipt.RecordID != "uuid-row-e" || receipt.Sequence == 0 {
		t.Fatalf("Append receipt = %+v", receipt)
	}
	return receipt
}

func assertChainRowSequences(
	t *testing.T, store *Store, batch l1.JournalAck, receipt l1.AuditReceipt,
) []l1.JournalChainRow {
	t.Helper()
	rows, err := store.ChainRows(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 5 || rows[4].ID != "uuid-row-e" || rows[4].Sequence != receipt.Sequence ||
		rows[0].Sequence != batch.FirstSequence || rows[1].Sequence != batch.LastSequence {
		t.Fatalf("Store.ChainRows = %+v", rows)
	}
	return rows
}

func assertQueryChainRowSequences(
	t *testing.T, path string, rows []l1.JournalChainRow,
) {
	t.Helper()
	ctx := context.Background()
	query, err := OpenQuery(ctx, path, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = query.Close() })
	queryRows, err := query.ChainRows(ctx)
	if err != nil || len(queryRows) != len(rows) {
		t.Fatalf("QueryStore.ChainRows = %+v, %v", queryRows, err)
	}
	for index := range rows {
		if queryRows[index].Sequence != rows[index].Sequence || queryRows[index].ID != rows[index].ID {
			t.Fatalf("QueryStore row %d = %+v, want %+v", index, queryRows[index], rows[index])
		}
	}
}
