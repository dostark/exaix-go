package configstore

import (
	"context"
	"database/sql"
	"errors"
	"unicode/utf8"
)

// MaxConfigResultBytes is the largest accepted sum of selected field lengths in UTF-8 bytes.
const MaxConfigResultBytes = 16 << 20

const (
	// DefaultHistoryLimit is the number of rows selected by default.
	DefaultHistoryLimit = 50
	// MaxHistoryLimit is the maximum number of rows one history query accepts.
	MaxHistoryLimit = 1000
)

const (
	selected         = ` FROM main.config_overrides WHERE key = ? ORDER BY id DESC LIMIT ?`
	preflightColumns = `SELECT id, value, source, swap_class, created_at`
	preflight        = `SELECT COALESCE(SUM(
		COALESCE(length(CAST(value AS BLOB)),0) + length(CAST(source AS BLOB)) +
		length(CAST(swap_class AS BLOB)) + length(CAST(created_at AS BLOB))
	),0), COALESCE(MAX(NOT (
		typeof(id) = 'integer' AND typeof(value) IN ('text','null') AND
		typeof(source) = 'text' AND typeof(swap_class) = 'text' AND typeof(created_at) = 'text'
	)),0) FROM (` + preflightColumns + selected + `)`
	readSelected = `SELECT id, value IS NULL, CAST(value AS BLOB), CAST(source AS BLOB),
		CAST(swap_class AS BLOB), CAST(created_at AS BLOB)` + selected

	overridesSelected = ` FROM main.config_overrides WHERE id IN (
		SELECT MAX(id) FROM main.config_overrides GROUP BY key
	) AND key <> ? ORDER BY key`
	overridesPreflightColumns = `SELECT key, id, value, source, swap_class, created_at`
	overridesPreflight        = `SELECT COALESCE(SUM(
		COALESCE(length(CAST(key AS BLOB)),0) + COALESCE(length(CAST(value AS BLOB)),0) +
		length(CAST(source AS BLOB)) + length(CAST(swap_class AS BLOB)) +
		length(CAST(created_at AS BLOB))
	),0), COALESCE(MAX(NOT (
		typeof(id) = 'integer' AND typeof(key) = 'text' AND typeof(value) IN ('text','null') AND
		typeof(source) = 'text' AND typeof(swap_class) = 'text' AND typeof(created_at) = 'text'
	)),0) FROM (` + overridesPreflightColumns + overridesSelected + `)`
	readOverrides = `SELECT typeof(key), CAST(key AS BLOB), id, value IS NULL, CAST(value AS BLOB),
		CAST(source AS BLOB), CAST(swap_class AS BLOB), CAST(created_at AS BLOB)` + overridesSelected
)

// OverrideRow holds the raw persisted value and its provenance.
type OverrideRow struct {
	Key       string  `json:"key,omitempty"`
	ID        int64   `json:"id"`
	Value     *string `json:"value"`
	Source    string  `json:"source"`
	SwapClass string  `json:"swap_class"`
	CreatedAt string  `json:"created_at"`
}

// Latest returns the last override for key, including an explicit unset row.
func (s *Store) Latest(ctx context.Context, key string) (row OverrideRow, found bool, err error) {
	rows, err := s.selectedRows(ctx, key, 1)
	if err != nil || len(rows) == 0 {
		return OverrideRow{}, false, err
	}
	return rows[0], true, nil
}

// History returns up to limit override rows in descending ID order. Limit must be 1 through MaxHistoryLimit.
func (s *Store) History(ctx context.Context, key string, limit int) ([]OverrideRow, error) {
	if limit < 1 || limit > MaxHistoryLimit {
		return nil, errors.New("configuration history limit is out of range")
	}
	return s.selectedRows(ctx, key, limit)
}

// Overrides returns the latest override row of every key except the integrity checksum, ordered by key.
func (s *Store) Overrides(ctx context.Context) ([]OverrideRow, error) {
	rows, err := s.overrideRows(ctx)
	if err == nil {
		return rows, nil
	}
	if unusableConnection(err) {
		_ = s.Close()
	}
	return nil, classify(ctx, err, InvalidRow)
}

func (s *Store) overrideRows(ctx context.Context) ([]OverrideRow, error) {
	tx, err := s.handle.Conn().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	var size int64
	var invalid bool
	if scanErr := tx.QueryRowContext(ctx, overridesPreflight, configChecksumKey).Scan(&size, &invalid); scanErr != nil {
		return nil, scanErr
	}
	if invalid {
		return nil, &Error{Kind: InvalidRow}
	}
	if size > MaxConfigResultBytes {
		return nil, &Error{Kind: ResultTooLarge}
	}
	rows, err := tx.QueryContext(ctx, readOverrides, configChecksumKey)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]OverrideRow, 0)
	for rows.Next() {
		row, scanErr := scanOverrideKey(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return result, nil
}

func (s *Store) selectedRows(ctx context.Context, key string, limit int) ([]OverrideRow, error) {
	rows, err := s.readRows(ctx, key, limit)
	if err == nil {
		return rows, nil
	}
	if unusableConnection(err) {
		_ = s.Close()
	}
	return nil, classify(ctx, err, InvalidRow)
}

func (s *Store) readRows(ctx context.Context, key string, limit int) ([]OverrideRow, error) {
	tx, err := s.handle.Conn().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if checkErr := checkSelection(ctx, tx, key, limit); checkErr != nil {
		return nil, checkErr
	}
	rows, err := scanSelection(ctx, tx, key, limit)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return rows, nil
}

func checkSelection(ctx context.Context, tx *sql.Tx, key string, limit int) error {
	var size int64
	var invalid bool
	if err := tx.QueryRowContext(ctx, preflight, key, limit).Scan(&size, &invalid); err != nil {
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

func scanSelection(ctx context.Context, tx *sql.Tx, key string, limit int) ([]OverrideRow, error) {
	rows, err := tx.QueryContext(ctx, readSelected, key, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]OverrideRow, 0)
	for rows.Next() {
		row, scanErr := scanOverride(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

func scanOverrideKey(rows *sql.Rows) (OverrideRow, error) {
	var keyType string
	var key []byte
	var id int64
	var unset bool
	var value, source, swap, created []byte
	if err := rows.Scan(&keyType, &key, &id, &unset, &value, &source, &swap, &created); err != nil {
		return OverrideRow{}, err
	}
	if keyType != "text" || !utf8.Valid(key) {
		return OverrideRow{}, &Error{Kind: InvalidRow}
	}
	for _, field := range [][]byte{value, source, swap, created} {
		if !utf8.Valid(field) {
			return OverrideRow{}, &Error{Kind: InvalidRow}
		}
	}
	row := OverrideRow{
		Key: string(key), ID: id, Source: string(source), SwapClass: string(swap), CreatedAt: string(created),
	}
	if !unset {
		row.Value = new(string(value))
	}
	return row, nil
}

func scanOverride(rows *sql.Rows) (OverrideRow, error) {
	var id int64
	var unset bool
	var value, source, swap, created []byte
	if err := rows.Scan(&id, &unset, &value, &source, &swap, &created); err != nil {
		return OverrideRow{}, err
	}
	for _, field := range [][]byte{value, source, swap, created} {
		if !utf8.Valid(field) {
			return OverrideRow{}, &Error{Kind: InvalidRow}
		}
	}
	row := OverrideRow{ID: id, Source: string(source), SwapClass: string(swap), CreatedAt: string(created)}
	if !unset {
		row.Value = new(string(value))
	}
	return row, nil
}
