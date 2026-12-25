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
	selected     = ` FROM main.config_overrides WHERE key = ? ORDER BY id DESC LIMIT ?`
	readSelected = `SELECT typeof(id), id, typeof(value), value IS NULL, CAST(value AS BLOB), ` +
		`typeof(source), CAST(source AS BLOB), typeof(swap_class), CAST(swap_class AS BLOB), ` +
		`typeof(created_at), CAST(created_at AS BLOB)` + selected

	overridesSelected = ` FROM main.config_overrides WHERE id IN (
		SELECT MAX(id) FROM main.config_overrides GROUP BY key
	) AND key <> ? ORDER BY key`
	readOverrides = `SELECT typeof(key), CAST(key AS BLOB), typeof(id), id, typeof(value), ` +
		`value IS NULL, CAST(value AS BLOB), typeof(source), CAST(source AS BLOB), ` +
		`typeof(swap_class), CAST(swap_class AS BLOB), typeof(created_at), CAST(created_at AS BLOB)` +
		overridesSelected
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

// Overrides returns the latest override row of every key except the legacy checksum row, ordered by key.
func (s *Store) Overrides(ctx context.Context) ([]OverrideRow, error) {
	rows, err := readBoundedList(ctx, s, readOverrides, scanOverrideKey, configChecksumKey)
	if err == nil {
		return rows, nil
	}
	if unusableConnection(err) {
		_ = s.Close()
	}
	return nil, classify(ctx, err, InvalidRow)
}

func (s *Store) selectedRows(ctx context.Context, key string, limit int) ([]OverrideRow, error) {
	rows, err := readBoundedList(ctx, s, readSelected, scanOverride, key, limit)
	if err == nil {
		return rows, nil
	}
	if unusableConnection(err) {
		_ = s.Close()
	}
	return nil, classify(ctx, err, InvalidRow)
}

func validOverrideTypes(idType, valType, srcType, swapType, createdType string) bool {
	return idType == sqliteIntegerType &&
		(valType == sqliteTextType || valType == sqliteNullType) &&
		srcType == sqliteTextType && swapType == sqliteTextType && createdType == sqliteTextType
}

func scanOverrideKey(rows *sql.Rows) (OverrideRow, int64, error) {
	var keyType, idType, valType, srcType, swapType, createdType string
	var key, value, source, swap, created []byte
	var id int64
	var unset bool
	if err := rows.Scan(
		&keyType, &key, &idType, &id, &valType, &unset, &value,
		&srcType, &source, &swapType, &swap, &createdType, &created,
	); err != nil {
		return OverrideRow{}, 0, err
	}
	if keyType != sqliteTextType || !validOverrideTypes(idType, valType, srcType, swapType, createdType) {
		return OverrideRow{}, 0, &Error{Kind: InvalidRow}
	}
	if !allValidUTF8(key, value, source, swap, created) {
		return OverrideRow{}, 0, &Error{Kind: InvalidRow}
	}
	row := OverrideRow{
		Key: string(key), ID: id, Source: string(source), SwapClass: string(swap), CreatedAt: string(created),
	}
	if !unset {
		row.Value = new(string(value))
	}
	size := int64(len(key) + len(value) + len(source) + len(swap) + len(created))
	return row, size, nil
}

func scanOverride(rows *sql.Rows) (OverrideRow, int64, error) {
	var idType, valType, srcType, swapType, createdType string
	var value, source, swap, created []byte
	var id int64
	var unset bool
	if err := rows.Scan(
		&idType, &id, &valType, &unset, &value,
		&srcType, &source, &swapType, &swap, &createdType, &created,
	); err != nil {
		return OverrideRow{}, 0, err
	}
	if !validOverrideTypes(idType, valType, srcType, swapType, createdType) ||
		!allValidUTF8(value, source, swap, created) {
		return OverrideRow{}, 0, &Error{Kind: InvalidRow}
	}
	row := OverrideRow{ID: id, Source: string(source), SwapClass: string(swap), CreatedAt: string(created)}
	if !unset {
		row.Value = new(string(value))
	}
	size := int64(len(value) + len(source) + len(swap) + len(created))
	return row, size, nil
}

func allValidUTF8(fields ...[]byte) bool {
	for _, field := range fields {
		if !utf8.Valid(field) {
			return false
		}
	}
	return true
}
