package memorystore

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

const (
	insertEntrySQL = `INSERT INTO main.memory_entries (
		rowid, id, kind, portal, title, body, tags, trust,
		trace_id, run_id, principal, source, created_at, expires_at,
		status, deleted_at, delete_reason
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	insertFTSSQL = `INSERT INTO main.memory_fts (rowid, title, body, tags) VALUES (?, ?, ?, ?)`
	activeStatus = "active"
)

// RebuildIndex recreates memory_entries and memory_fts from the canonical Memory files in one transaction.
func (s *Store) RebuildIndex(ctx context.Context) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	entries, err := collectEntries(s.root)
	if err != nil {
		return 0, err
	}
	active := activeEntries(entries, s.now().UTC())
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err = tx.ExecContext(ctx, "DELETE FROM main.memory_fts"); err != nil {
		return 0, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM main.memory_entries"); err != nil {
		return 0, err
	}
	for index, entry := range active {
		if err := insertEntry(ctx, tx, index+1, entry); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(active), nil
}

func insertEntry(ctx context.Context, tx *sql.Tx, rowid int, entry memoryEntry) error {
	_, err := tx.ExecContext(ctx, insertEntrySQL,
		rowid, entry.ID, string(entry.Kind), entry.Portal, entry.Title, entry.Body,
		strings.Join(entry.Tags, tagSeparator), string(entry.Trust),
		entry.TraceID, entry.RunID, entry.Principal, entry.Source, entry.CreatedAt, entry.ExpiresAt,
		activeStatus, "", "")
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, insertFTSSQL, rowid, entry.Title, entry.Body, strings.Join(entry.Tags, " "))
	return err
}

func activeEntries(entries []memoryEntry, now time.Time) []memoryEntry {
	active := make([]memoryEntry, 0, len(entries))
	for _, entry := range entries {
		if isExpired(entry.ExpiresAt, now) {
			continue
		}
		active = append(active, entry)
	}
	return active
}

func isExpired(expiresAt string, now time.Time) bool {
	if expiresAt == "" {
		return false
	}
	parsed, ok := parseTimestamp(expiresAt)
	return ok && !parsed.After(now)
}
