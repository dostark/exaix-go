package main

import (
	"cmp"
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

// fullJournalRows returns every journal row, last written first. The list query sorts by timestamp, and a
// wall clock that steps back would change that order.
func fullJournalRows(t *testing.T, path string) []journalstore.ActivityRow {
	t.Helper()
	rows, err := listFullJournal(t.Context(), path)
	if err != nil {
		t.Fatalf("listFullJournal: %v", err)
	}
	rowIDs := make(map[string]int64, len(rows))
	for _, row := range readDaemonActivityRows(t, path) {
		rowIDs[row.ID] = row.RowID
	}
	slices.SortStableFunc(rows, func(a, b journalstore.ActivityRow) int {
		return cmp.Compare(rowIDs[b.ID], rowIDs[a.ID])
	})
	return rows
}

// listFullJournal returns every journal row, latest timestamp first. A read that reaches the list limit is an
// error, because older rows can be missing. The error contains no row content.
func listFullJournal(ctx context.Context, path string) ([]journalstore.ActivityRow, error) {
	query, err := journalstore.OpenQuery(ctx, path, journalstore.QueryOptions{})
	if err != nil {
		return nil, fmt.Errorf("open journal: %w", err)
	}
	defer func() { _ = query.Close() }()
	rows, err := query.List(
		ctx, journalstore.ActivityFilter{Limit: journalstore.MaxListLimit}, journalstore.ListOptions{},
	)
	if err != nil {
		return nil, fmt.Errorf("list journal: %w", err)
	}
	if len(rows) >= journalstore.MaxListLimit {
		return nil, fmt.Errorf("journal scan reached the limit of %d rows", journalstore.MaxListLimit)
	}
	return rows, nil
}

func TestFullJournalRowsKeepWriteOrderAcrossClockStep(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal.db")
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	// The clock goes back two seconds before the second row.
	inputs := make([]l1.JournalInput, 0, 3)
	for index, second := range []int64{10, 8, 9} {
		inputs = append(inputs, l1.JournalInput{
			ID: fmt.Sprintf("row-%d", index), TraceID: "trace", Actor: "system",
			ActionType: "test.row", Payload: []byte("{}"), Timestamp: time.Unix(second, 0).UTC(),
		})
	}
	if _, err = store.AppendInputs(t.Context(), inputs); err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(inputs))
	for _, row := range fullJournalRows(t, path) {
		got = append(got, row.ID)
	}
	if want := []string{"row-2", "row-1", "row-0"}; !slices.Equal(got, want) {
		t.Fatalf("rows = %v, want %v", got, want)
	}
}
