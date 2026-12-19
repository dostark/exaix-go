package configstore

import (
	"context"
	"database/sql"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	configLockedByCLI = "cli"

	locksPreflight = `SELECT COALESCE(SUM(
		COALESCE(length(CAST(key AS BLOB)),0) + length(CAST(locked_at AS BLOB)) +
		length(CAST(locked_by AS BLOB)) + COALESCE(length(CAST(reason AS BLOB)),0)
	),0), COALESCE(MAX(NOT (
		typeof(key) = 'text' AND typeof(locked_at) = 'text' AND
		typeof(locked_by) = 'text' AND typeof(reason) IN ('text','null')
	)),0) FROM main.config_locked_keys`
	locksRead = `SELECT CAST(key AS BLOB), CAST(locked_at AS BLOB), CAST(locked_by AS BLOB),
		reason IS NULL, CAST(reason AS BLOB)
		FROM main.config_locked_keys ORDER BY locked_at DESC, key`
	blocksPreflight = `SELECT COALESCE(SUM(
		length(CAST(key_pattern AS BLOB)) + length(CAST(created_at AS BLOB)) +
		COALESCE(length(CAST(reason AS BLOB)),0)
	),0), COALESCE(MAX(NOT (
		typeof(key_pattern) = 'text' AND typeof(created_at) = 'text' AND
		typeof(reason) IN ('text','null')
	)),0) FROM main.config_mcp_blocklist`
	blocksRead = `SELECT CAST(key_pattern AS BLOB), reason IS NULL, CAST(reason AS BLOB),
		CAST(created_at AS BLOB) FROM main.config_mcp_blocklist ORDER BY id DESC`

	lockUpsertSQL = `INSERT INTO main.config_locked_keys (key, locked_by, reason) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET locked_by = excluded.locked_by,
		reason = excluded.reason, locked_at = datetime('now')`
	unlockSQL   = `DELETE FROM main.config_locked_keys WHERE key = ?`
	blockExists = `SELECT COUNT(*) FROM main.config_mcp_blocklist
		WHERE agent_role IS NULL AND key_pattern = ?`
	blockInsertSQL = `INSERT INTO main.config_mcp_blocklist (agent_role, key_pattern, reason)
		VALUES (NULL, ?, ?)`
	unblockSQL = `DELETE FROM main.config_mcp_blocklist WHERE key_pattern = ? AND agent_role IS NULL`
)

// LockedKey is one stored key lock.
type LockedKey struct {
	Key      string  `json:"key"`
	LockedAt string  `json:"locked_at"`
	LockedBy string  `json:"locked_by"`
	Reason   *string `json:"reason"`
}

// BlockRule is one stored block pattern.
type BlockRule struct {
	Pattern   string  `json:"pattern"`
	Reason    *string `json:"reason"`
	CreatedAt string  `json:"created_at"`
}

// Lock stores or refreshes one key lock for the operator principal.
func (w *Writer) Lock(ctx context.Context, path, reason string, by leaf.ActorType) error {
	if err := requireOperator(by); err != nil {
		return err
	}
	return w.execTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, lockUpsertSQL, path, configLockedByCLI, nullableReason(reason))
		return err
	})
}

// Unlock removes the key lock when present.
func (w *Writer) Unlock(ctx context.Context, path string, by leaf.ActorType) error {
	if err := requireOperator(by); err != nil {
		return err
	}
	return w.execTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, unlockSQL, path)
		return err
	})
}

// Block adds one global block pattern. A duplicate pattern is ignored.
func (w *Writer) Block(ctx context.Context, pattern, reason string, by leaf.ActorType) error {
	if err := requireOperator(by); err != nil {
		return err
	}
	return w.execTx(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, blockExists, pattern).Scan(&count); err != nil {
			return err
		}
		if count > 0 {
			return nil
		}
		_, err := tx.ExecContext(ctx, blockInsertSQL, pattern, nullableReason(reason))
		return err
	})
}

// Unblock removes one global block pattern when present.
func (w *Writer) Unblock(ctx context.Context, pattern string, by leaf.ActorType) error {
	if err := requireOperator(by); err != nil {
		return err
	}
	return w.execTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, unblockSQL, pattern)
		return err
	})
}

func (w *Writer) execTx(ctx context.Context, work func(*sql.Tx) error) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return classify(ctx, err, OpenFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if err = work(tx); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	if err = tx.Commit(); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	return nil
}

func nullableReason(reason string) any {
	if reason == "" {
		return nil
	}
	return reason
}

// globMatches keeps the supported single-wildcard form: prefix, suffix and a key at least as long as both.
func globMatches(pattern, key string) bool {
	if !strings.Contains(pattern, "*") {
		return pattern == key
	}
	prefix, suffix, _ := strings.Cut(pattern, "*")
	suffix, _, _ = strings.Cut(suffix, "*")
	return strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) &&
		len(key) >= len(prefix)+len(suffix)
}

func checkWriteRules(ctx context.Context, tx *sql.Tx, key string) error {
	var locked int
	if err := tx.QueryRowContext(ctx,
		"SELECT COUNT(*) FROM main.config_locked_keys WHERE key = ?", key).Scan(&locked); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	if locked > 0 {
		return &Error{Kind: KeyLocked}
	}
	rows, err := tx.QueryContext(ctx,
		"SELECT key_pattern FROM main.config_mcp_blocklist WHERE agent_role IS NULL")
	if err != nil {
		return classify(ctx, err, OpenFailed)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var pattern string
		if scanErr := rows.Scan(&pattern); scanErr != nil {
			return classify(ctx, scanErr, OpenFailed)
		}
		if globMatches(pattern, key) {
			return &Error{Kind: PathBlocked}
		}
	}
	if err := rows.Err(); err != nil {
		return classify(ctx, err, OpenFailed)
	}
	return nil
}

// Locks returns all stored key locks, newest lock first.
func (s *Store) Locks(ctx context.Context) ([]LockedKey, error) {
	locks, err := s.readLocks(ctx)
	if err == nil {
		return locks, nil
	}
	if unusableConnection(err) {
		_ = s.Close()
	}
	return nil, classify(ctx, err, InvalidRow)
}

func (s *Store) readLocks(ctx context.Context) ([]LockedKey, error) {
	return readBoundedList(ctx, s, locksPreflight, locksRead, scanLockedKey)
}

func readBoundedList[T any](
	ctx context.Context, s *Store, preflight, query string, scan func(*sql.Rows) (T, error),
) ([]T, error) {
	tx, err := s.handle.Conn().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if checkErr := checkListSize(ctx, tx, preflight); checkErr != nil {
		return nil, checkErr
	}
	rows, err := tx.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]T, 0)
	for rows.Next() {
		item, scanErr := scan(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func scanLockedKey(rows *sql.Rows) (LockedKey, error) {
	var key, at, by, reason []byte
	var nullReason bool
	if err := rows.Scan(&key, &at, &by, &nullReason, &reason); err != nil {
		return LockedKey{}, err
	}
	for _, field := range [][]byte{key, at, by, reason} {
		if !utf8.Valid(field) {
			return LockedKey{}, &Error{Kind: InvalidRow}
		}
	}
	item := LockedKey{Key: string(key), LockedAt: string(at), LockedBy: string(by)}
	if !nullReason {
		item.Reason = new(string(reason))
	}
	return item, nil
}

// Blocks returns all stored block patterns, newest first.
func (s *Store) Blocks(ctx context.Context) ([]BlockRule, error) {
	blocks, err := s.readBlocks(ctx)
	if err == nil {
		return blocks, nil
	}
	if unusableConnection(err) {
		_ = s.Close()
	}
	return nil, classify(ctx, err, InvalidRow)
}

func (s *Store) readBlocks(ctx context.Context) ([]BlockRule, error) {
	return readBoundedList(ctx, s, blocksPreflight, blocksRead, scanBlockRule)
}

func scanBlockRule(rows *sql.Rows) (BlockRule, error) {
	var pattern, reason, created []byte
	var nullReason bool
	if err := rows.Scan(&pattern, &nullReason, &reason, &created); err != nil {
		return BlockRule{}, err
	}
	for _, field := range [][]byte{pattern, reason, created} {
		if !utf8.Valid(field) {
			return BlockRule{}, &Error{Kind: InvalidRow}
		}
	}
	item := BlockRule{Pattern: string(pattern), CreatedAt: string(created)}
	if !nullReason {
		item.Reason = new(string(reason))
	}
	return item, nil
}

func checkListSize(ctx context.Context, tx *sql.Tx, query string) error {
	var size int64
	var invalid bool
	if err := tx.QueryRowContext(ctx, query).Scan(&size, &invalid); err != nil {
		return err
	}
	if invalid {
		return &Error{Kind: InvalidRow}
	}
	if size > MaxConfigResultBytes {
		return &Error{Kind: ResultTooLarge}
	}
	return nil
}
