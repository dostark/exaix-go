package configstore

import (
	"context"
	"database/sql"
	"errors"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	compactDeleteSQL = `DELETE FROM main.config_overrides
		WHERE id NOT IN (SELECT MAX(id) FROM main.config_overrides GROUP BY key)`

	allRowsSelect = `SELECT id, key, value IS NULL, CAST(value AS BLOB), CAST(source AS BLOB),
		CAST(swap_class AS BLOB), CAST(created_at AS BLOB),
		typeof(id), typeof(value), typeof(source), typeof(swap_class), typeof(created_at)
		FROM main.config_overrides ORDER BY id`

	insertRowWithIDSQL = `INSERT INTO main.config_overrides
		(id, key, value, source, swap_class, created_at) VALUES (?, ?, ?, ?, ?, ?)`

	advanceSequenceSQL = `UPDATE main.sqlite_sequence SET seq = ?
		WHERE name = 'config_overrides' AND seq < ?`

	sqliteIntegerType = "integer"
	sqliteTextType    = "text"
	sqliteNullType    = "null"
)

type recoveredSnapshot struct {
	rows  []rawOverrideRow
	total int
	maxID int64
}

type rawOverrideRow struct {
	ID        int64
	Key       string
	Value     *string
	Source    string
	SwapClass string
	CreatedAt string
}

// Compact removes superseded override rows while keeping the newest row of every key.
func (w *Writer) Compact(ctx context.Context, by leaf.ActorType) (int, error) {
	if err := requireOperator(by); err != nil {
		return 0, err
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, classify(ctx, err, OpenFailed)
	}
	defer func() { _ = tx.Rollback() }()
	if validateErr := validateAllRows(ctx, tx); validateErr != nil {
		return 0, classify(ctx, validateErr, InvalidRow)
	}
	result, err := tx.ExecContext(ctx, compactDeleteSQL)
	if err != nil {
		return 0, classify(ctx, err, OpenFailed)
	}
	removed, err := result.RowsAffected()
	if err != nil {
		return 0, classify(ctx, err, OpenFailed)
	}
	if err = tx.Commit(); err != nil {
		return 0, classify(ctx, err, OpenFailed)
	}
	return int(removed), nil
}

// CompactRecover rebuilds config_overrides from its readable history rows in one transaction.
// Unreadable rows are dropped, the newest readable row per key stays effective, and the
// checksum row is regenerated. On any failure the existing rows stay unchanged.
func (w *Writer) CompactRecover(ctx context.Context, by leaf.ActorType) (int, error) {
	if err := requireOperator(by); err != nil {
		return 0, err
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, classify(ctx, err, RecoveryRefused)
	}
	defer func() { _ = tx.Rollback() }()
	snapshot, err := readRecoverableRows(ctx, tx)
	if err != nil {
		return 0, classify(ctx, err, RecoveryRefused)
	}
	if err = rewriteRecoveredRows(ctx, tx, snapshot.rows, snapshot.maxID); err != nil {
		return 0, classify(ctx, err, RecoveryRefused)
	}
	if err = verifyRecoveredChecksum(ctx, tx); err != nil {
		return 0, classify(ctx, err, RecoveryRefused)
	}
	if w.recoverBeforeCommit != nil {
		if hookErr := w.recoverBeforeCommit(); hookErr != nil {
			return 0, &Error{Kind: RecoveryRefused, cause: hookErr}
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, classify(ctx, err, RecoveryRefused)
	}
	return snapshot.total - len(snapshot.rows), nil
}

// RecoverConfig opens an existing store read-only, then rebuilds it through CompactRecover.
// An unreadable source reports RecoveryRefused and leaves its bytes unchanged.
func RecoverConfig(ctx context.Context, root string, by leaf.ActorType) (int, error) {
	if err := requireOperator(by); err != nil {
		return 0, err
	}
	store, err := OpenRead(ctx, root)
	if err != nil {
		if KindOf(err) == NotFound {
			return 0, err
		}
		return 0, &Error{Kind: RecoveryRefused, cause: err}
	}
	_ = store.Close()
	writer, err := OpenWrite(ctx, root)
	if err != nil {
		return 0, &Error{Kind: RecoveryRefused, cause: err}
	}
	defer func() { _ = writer.Close() }()
	return writer.CompactRecover(ctx, by)
}

func validateAllRows(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, allRowsSelect)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		_, valid, scanErr := scanRawRow(rows)
		if scanErr != nil {
			return scanErr
		}
		if !valid {
			return &Error{Kind: InvalidRow}
		}
	}
	return rows.Err()
}

func readRecoverableRows(ctx context.Context, tx *sql.Tx) (recoveredSnapshot, error) {
	rows, err := tx.QueryContext(ctx, allRowsSelect)
	if err != nil {
		return recoveredSnapshot{}, err
	}
	defer func() { _ = rows.Close() }()
	snapshot := recoveredSnapshot{rows: make([]rawOverrideRow, 0)}
	for rows.Next() {
		row, valid, scanErr := scanRawRow(rows)
		if scanErr != nil {
			return recoveredSnapshot{}, scanErr
		}
		snapshot.total++
		if row.ID > snapshot.maxID {
			snapshot.maxID = row.ID
		}
		if valid {
			snapshot.rows = append(snapshot.rows, row)
		}
	}
	if err := rows.Err(); err != nil {
		return recoveredSnapshot{}, err
	}
	return snapshot, nil
}

func scanRawRow(rows *sql.Rows) (rawOverrideRow, bool, error) {
	var row rawOverrideRow
	var unset bool
	var value, source, swap, created []byte
	var idType, valueType, sourceType, swapType, createdType string
	if err := rows.Scan(&row.ID, &row.Key, &unset, &value, &source, &swap, &created,
		&idType, &valueType, &sourceType, &swapType, &createdType); err != nil {
		return rawOverrideRow{}, false, &Error{Kind: InvalidRow}
	}
	valid := idType == sqliteIntegerType &&
		(valueType == sqliteNullType || valueType == sqliteTextType) &&
		sourceType == sqliteTextType && swapType == sqliteTextType && createdType == sqliteTextType &&
		utf8.ValidString(row.Key) && row.Key != "" &&
		utf8.Valid(value) && utf8.Valid(source) && utf8.Valid(swap) && utf8.Valid(created)
	row.Source = string(source)
	row.SwapClass = string(swap)
	row.CreatedAt = string(created)
	if !unset {
		row.Value = new(string(value))
	}
	if !valid {
		return row, false, nil
	}
	return row, true, nil
}

func rewriteRecoveredRows(ctx context.Context, tx *sql.Tx, rows []rawOverrideRow, maxID int64) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM main.config_overrides"); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := tx.ExecContext(ctx, insertRowWithIDSQL,
			row.ID, row.Key, nullableArg(row.Value), row.Source, row.SwapClass, row.CreatedAt); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, advanceSequenceSQL, maxID, maxID); err != nil {
		return err
	}
	return persistChecksumTx(ctx, tx)
}

func verifyRecoveredChecksum(ctx context.Context, tx *sql.Tx) error {
	computed, err := checksumTx(ctx, tx)
	if err != nil {
		return err
	}
	var stored sql.NullString
	if err := tx.QueryRowContext(ctx,
		"SELECT value FROM main.config_overrides WHERE key = ? ORDER BY id DESC LIMIT 1",
		configChecksumKey).Scan(&stored); err != nil {
		return err
	}
	if !stored.Valid || stored.String != computed {
		return errors.New("recovered checksum mismatch")
	}
	return nil
}
