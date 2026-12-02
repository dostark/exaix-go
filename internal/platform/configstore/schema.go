package configstore

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

const pinnedDDL = `CREATE TABLE config_overrides (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	key TEXT NOT NULL,
	value TEXT,
	source TEXT NOT NULL DEFAULT 'cli',
	swap_class TEXT NOT NULL DEFAULT 'hot',
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
)`

func admitSchema(ctx context.Context, conn *sql.Conn) error {
	var encoding string
	if err := conn.QueryRowContext(ctx, "PRAGMA main.encoding").Scan(&encoding); err != nil {
		return err
	}
	if encoding != "UTF-8" {
		return &Error{Kind: SchemaRefused}
	}
	if err := admitTable(ctx, conn); err != nil {
		return err
	}
	if err := refuseTriggers(ctx, conn); err != nil {
		return err
	}
	return refuseUniqueIndexes(ctx, conn)
}

func refuseTriggers(ctx context.Context, conn *sql.Conn) error {
	const query = `SELECT EXISTS(
		SELECT 1 FROM main.sqlite_schema WHERE type = 'trigger' AND tbl_name = 'config_overrides' COLLATE NOCASE
	)`
	var present bool
	if err := conn.QueryRowContext(ctx, query).Scan(&present); err != nil {
		return err
	}
	if present {
		return &Error{Kind: SchemaRefused}
	}
	return nil
}

func refuseUniqueIndexes(ctx context.Context, conn *sql.Conn) error {
	// A table can shadow the table-valued pragma_index_list function.
	rows, err := conn.QueryContext(ctx, "PRAGMA main.index_list('config_overrides')")
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sequence, partial int
		var name, origin string
		var unique bool
		if scanErr := rows.Scan(&sequence, &name, &unique, &origin, &partial); scanErr != nil {
			return scanErr
		}
		if unique {
			return &Error{Kind: SchemaRefused}
		}
	}
	return rows.Err()
}

func admitTable(ctx context.Context, conn *sql.Conn) error {
	const query = `SELECT type, sql FROM main.sqlite_schema
		WHERE name = 'config_overrides' COLLATE NOCASE AND type IN ('table', 'view')`
	var kind string
	var definition sql.NullString
	err := conn.QueryRowContext(ctx, query).Scan(&kind, &definition)
	if errors.Is(err, sql.ErrNoRows) {
		return &Error{Kind: NotConfigStore}
	}
	if err != nil {
		return err
	}
	if kind != "table" || !definition.Valid ||
		!slices.Equal(sqlitefile.Tokens(definition.String), sqlitefile.Tokens(pinnedDDL)) {
		return &Error{Kind: SchemaRefused}
	}
	return nil
}
