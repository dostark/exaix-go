package main

import (
	"context"
	"fmt"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func fullJournalRows(t *testing.T, path string) []journalstore.ActivityRow {
	t.Helper()
	rows, err := listFullJournal(t.Context(), path)
	if err != nil {
		t.Fatalf("listFullJournal: %v", err)
	}
	return rows
}

// listFullJournal returns every journal row, newest first. A read that reaches the list limit is an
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
