package configstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	configSourceIntegrity = "integrity"
	configChecksumGlue    = "||"

	effectiveValuesSelect = `SELECT typeof(key), CAST(key AS BLOB), typeof(value), value IS NULL,
		CAST(value AS BLOB)
		FROM main.config_overrides
		WHERE id IN (SELECT MAX(id) FROM main.config_overrides GROUP BY key) AND key <> ?
		ORDER BY key`
)

// IntegrityResult reports the stored and computed checksum of one configuration store.
type IntegrityResult struct {
	OK       bool    `json:"ok"`
	Stored   *string `json:"stored,omitempty"`
	Computed string  `json:"computed"`
}

// VerifyIntegrity compares the stored _checksum row with a fresh checksum over effective overrides.
func (s *Store) VerifyIntegrity(ctx context.Context) (IntegrityResult, error) {
	rows, err := s.Overrides(ctx)
	if err != nil {
		return IntegrityResult{}, err
	}
	computed := checksumRows(rows)
	latest, found, err := s.Latest(ctx, configChecksumKey)
	if err != nil {
		return IntegrityResult{}, err
	}
	result := IntegrityResult{OK: true, Computed: computed}
	if found && latest.Value != nil {
		stored := *latest.Value
		result.Stored = &stored
		result.OK = stored == computed
		return result, nil
	}
	if hasEffectiveOverrides(rows) {
		result.OK = false
	}
	return result, nil
}

func hasEffectiveOverrides(rows []OverrideRow) bool {
	for _, row := range rows {
		if row.Value != nil {
			return true
		}
	}
	return false
}

// VerifyIntegrity seeds a missing checksum baseline and compares the stored checksum in one transaction.
func (w *Writer) VerifyIntegrity(ctx context.Context) (IntegrityResult, error) {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return IntegrityResult{}, classify(ctx, err, OpenFailed)
	}
	defer func() { _ = tx.Rollback() }()
	computed, err := checksumTx(ctx, tx)
	if err != nil {
		return IntegrityResult{}, classify(ctx, err, InvalidRow)
	}
	var keyType, valueType string
	var key, value []byte
	var unset bool
	err = tx.QueryRowContext(ctx,
		"SELECT typeof(key), CAST(key AS BLOB), typeof(value), value IS NULL, "+
			"CAST(value AS BLOB) FROM main.config_overrides "+
			"WHERE key = ? ORDER BY id DESC LIMIT 1", configChecksumKey,
	).Scan(&keyType, &key, &valueType, &unset, &value)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return IntegrityResult{}, classify(ctx, err, OpenFailed)
	}
	if err == nil && !validChecksumRow(keyType, key, valueType, unset, value) {
		return IntegrityResult{}, &Error{Kind: InvalidRow}
	}
	if errors.Is(err, sql.ErrNoRows) || (err == nil && unset) {
		if insertErr := insertChecksumValueTx(ctx, tx, computed); insertErr != nil {
			return IntegrityResult{}, classify(ctx, insertErr, OpenFailed)
		}
		if commitErr := tx.Commit(); commitErr != nil {
			return IntegrityResult{}, classify(ctx, commitErr, OpenFailed)
		}
		stored := computed
		return IntegrityResult{OK: true, Stored: &stored, Computed: computed}, nil
	}
	stored := string(value)
	result := IntegrityResult{OK: stored == computed, Stored: &stored, Computed: computed}
	if commitErr := tx.Commit(); commitErr != nil {
		return IntegrityResult{}, classify(ctx, commitErr, OpenFailed)
	}
	return result, nil
}

// checksumRows computes the kept SHA-256 over sorted effective non-null override values.
func checksumRows(rows []OverrideRow) string {
	parts := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Value == nil {
			continue
		}
		parts = append(parts, row.Key+configChecksumGlue+*row.Value)
	}
	sort.Strings(parts)
	digest := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(digest[:])
}

func validChecksumRow(keyType string, key []byte, valueType string, unset bool, value []byte) bool {
	if keyType != sqliteTextType || !utf8.Valid(key) {
		return false
	}
	if valueType == sqliteNullType {
		return unset
	}
	return valueType == sqliteTextType && !unset && utf8.Valid(value)
}

func checksumTx(ctx context.Context, tx *sql.Tx) (string, error) {
	rows, err := tx.QueryContext(ctx, effectiveValuesSelect, configChecksumKey)
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	parts := make([]string, 0)
	for rows.Next() {
		var keyType, valueType string
		var key, value []byte
		var unset bool
		if scanErr := rows.Scan(&keyType, &key, &valueType, &unset, &value); scanErr != nil {
			return "", scanErr
		}
		if !validChecksumRow(keyType, key, valueType, unset, value) {
			return "", &Error{Kind: InvalidRow}
		}
		if unset {
			continue
		}
		parts = append(parts, string(key)+configChecksumGlue+string(value))
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	sort.Strings(parts)
	digest := sha256.Sum256([]byte(strings.Join(parts, "\n")))
	return hex.EncodeToString(digest[:]), nil
}

func persistChecksumTx(ctx context.Context, tx *sql.Tx) error {
	checksum, err := checksumTx(ctx, tx)
	if err != nil {
		return err
	}
	return insertChecksumValueTx(ctx, tx, checksum)
}

func insertChecksumValueTx(ctx context.Context, tx *sql.Tx, checksum string) error {
	_, err := tx.ExecContext(ctx,
		"INSERT INTO main.config_overrides (key, value, source, swap_class) VALUES (?, ?, ?, ?)",
		configChecksumKey, checksum, configSourceIntegrity, configSwapHot)
	return err
}
