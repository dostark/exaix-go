package memorystore

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

const (
	// EventMemoryFTSRebuilt is the structured slog event emitted when the FTS5 memory index is rebuilt.
	EventMemoryFTSRebuilt = "memory.fts.rebuilt"

	insertEntrySQL = `INSERT INTO main.memory_entries (
		rowid, id, kind, portal, title, body, tags, trust,
		trace_id, run_id, principal, source, created_at, expires_at,
		status, deleted_at, delete_reason, code_hash, supersedes
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`
	insertFTSSQL = `INSERT INTO main.memory_fts (rowid, title, body, tags) VALUES (?, ?, ?, ?)`
	activeStatus = "active"
	staleStatus  = "stale"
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
	recovered := false
	ftsCount, err := s.writeRebuiltIndex(ctx, active)
	if err != nil && isCorruptDBError(err) && s.dbPath != "" {
		if recErr := s.recoverCorruptDB(ctx); recErr != nil {
			return 0, recErr
		}
		recovered = true
		ftsCount, err = s.writeRebuiltIndex(ctx, active)
	}
	if err != nil {
		return 0, err
	}
	okfCount := countOKFEntries(active)
	if s.logger != nil {
		s.logger.InfoContext(
			ctx,
			EventMemoryFTSRebuilt,
			"entries", len(active),
			"fts_indexed", ftsCount,
			"okf_entries", okfCount,
			"recovered", recovered,
		)
	}
	return len(active), nil
}

func (s *Store) recoverCorruptDB(ctx context.Context) error {
	if s.db != nil {
		_ = s.db.Close()
		s.db = nil
	}
	if err := wipeCorruptDB(s.dbPath); err != nil {
		return err
	}
	db, err := openSQLitePrepared(ctx, s.dbPath)
	if err != nil {
		return err
	}
	s.db = db
	return nil
}

func (s *Store) writeRebuiltIndex(ctx context.Context, entries []memoryEntry) (int, error) {
	if err := s.requireDB(); err != nil {
		return 0, err
	}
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
	ftsCount := 0
	for index, entry := range entries {
		indexed, insErr := insertEntry(ctx, tx, index+1, entry)
		if insErr != nil {
			return 0, insErr
		}
		if indexed {
			ftsCount++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return ftsCount, nil
}

func insertEntry(ctx context.Context, tx *sql.Tx, rowid int, entry memoryEntry) (bool, error) {
	status := entry.Status
	if status == "" {
		status = activeStatus
	}
	_, err := tx.ExecContext(ctx, insertEntrySQL,
		rowid, entry.ID, string(entry.Kind), entry.Portal, entry.Title, entry.Body,
		strings.Join(entry.Tags, tagSeparator), string(entry.Trust),
		entry.TraceID, entry.RunID, entry.Principal, entry.Source, entry.CreatedAt, entry.ExpiresAt,
		status, "", "", entry.CodeHash, entry.Supersedes)
	if err != nil {
		return false, err
	}
	if !isSearchableStatus(status) {
		return false, nil
	}
	_, err = tx.ExecContext(ctx, insertFTSSQL, rowid, entry.Title, entry.Body, strings.Join(entry.Tags, " "))
	if err != nil {
		return false, err
	}
	return true, nil
}

func isSearchableStatus(status string) bool {
	return status == activeStatus || status == staleStatus
}

func countOKFEntries(entries []memoryEntry) int {
	count := 0
	for _, entry := range entries {
		if entry.IsOKF {
			count++
		}
	}
	return count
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
