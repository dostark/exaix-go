package configstore

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

const pinnedOverridesDDL = `CREATE TABLE config_overrides (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	key TEXT NOT NULL,
	value TEXT,
	source TEXT NOT NULL DEFAULT 'cli',
	swap_class TEXT NOT NULL DEFAULT 'hot',
	created_at TEXT NOT NULL DEFAULT (datetime('now'))
)`

const pinnedBlocklistDDL = `CREATE TABLE config_mcp_blocklist (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	agent_role TEXT,
	key_pattern TEXT NOT NULL,
	created_at TEXT NOT NULL DEFAULT (datetime('now')),
	reason TEXT,
	UNIQUE (agent_role, key_pattern)
)`

const pinnedLockedKeysDDL = `CREATE TABLE config_locked_keys (
	key TEXT PRIMARY KEY,
	locked_at TEXT NOT NULL DEFAULT (datetime('now')),
	locked_by TEXT NOT NULL,
	reason TEXT
)`

const pinnedOverridesIndex = `CREATE INDEX IF NOT EXISTS idx_config_overrides_key ON config_overrides(key, id)`

// pinnedTable names one admitted configuration table and its pinned DDL.
type pinnedTable struct {
	name    string
	ddl     string
	allowed []string
}

// pinnedTables lists the three admitted configuration tables and their unique autoindexes.
func pinnedTables() []pinnedTable {
	return []pinnedTable{
		{name: "config_overrides", ddl: pinnedOverridesDDL},
		{
			name:    "config_mcp_blocklist",
			ddl:     pinnedBlocklistDDL,
			allowed: []string{"sqlite_autoindex_config_mcp_blocklist_1"},
		},
		{
			name:    "config_locked_keys",
			ddl:     pinnedLockedKeysDDL,
			allowed: []string{"sqlite_autoindex_config_locked_keys_1"},
		},
	}
}

func admitSchema(ctx context.Context, conn *sql.Conn) error {
	var encoding string
	if err := conn.QueryRowContext(ctx, "PRAGMA main.encoding").Scan(&encoding); err != nil {
		return err
	}
	if encoding != "UTF-8" {
		return &Error{Kind: SchemaRefused}
	}
	for _, table := range pinnedTables() {
		if err := admitTable(ctx, conn, table); err != nil {
			return err
		}
		if err := refuseTriggers(ctx, conn, table.name); err != nil {
			return err
		}
		if err := admitIndexes(ctx, conn, table); err != nil {
			return err
		}
	}
	return nil
}

func refuseTriggers(ctx context.Context, conn *sql.Conn, table string) error {
	query := `SELECT EXISTS(
		SELECT 1 FROM main.sqlite_schema WHERE type = 'trigger' AND tbl_name = ? COLLATE NOCASE
	)`
	var present bool
	if err := conn.QueryRowContext(ctx, query, table).Scan(&present); err != nil {
		return err
	}
	if present {
		return &Error{Kind: SchemaRefused}
	}
	return nil
}

func admitIndexes(ctx context.Context, conn *sql.Conn, table pinnedTable) error {
	// A table can shadow the table-valued pragma_index_list function.
	rows, err := conn.QueryContext(ctx, "PRAGMA main.index_list('"+table.name+"')")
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
		if unique && !slices.Contains(table.allowed, name) {
			return &Error{Kind: SchemaRefused}
		}
	}
	return rows.Err()
}

func admitTable(ctx context.Context, conn *sql.Conn, table pinnedTable) error {
	const query = `SELECT type, sql FROM main.sqlite_schema
		WHERE name = ? COLLATE NOCASE AND type IN ('table', 'view')`
	var kind string
	var definition sql.NullString
	err := conn.QueryRowContext(ctx, query, table.name).Scan(&kind, &definition)
	if errors.Is(err, sql.ErrNoRows) {
		return &Error{Kind: NotConfigStore}
	}
	if err != nil {
		return err
	}
	if kind != "table" || !definition.Valid ||
		!slices.Equal(sqlitefile.Tokens(definition.String), sqlitefile.Tokens(table.ddl)) {
		return &Error{Kind: SchemaRefused}
	}
	return nil
}

// ensureSchema creates the three pinned tables when the database has no configuration table yet.
func ensureSchema(ctx context.Context, db *sql.DB) error {
	var existing int
	const query = `SELECT COUNT(*) FROM main.sqlite_schema
		WHERE type = 'table' AND name IN ('config_overrides', 'config_mcp_blocklist', 'config_locked_keys')`
	if err := db.QueryRowContext(ctx, query).Scan(&existing); err != nil {
		return err
	}
	if existing > 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if scanErr := tx.QueryRowContext(ctx, query).Scan(&existing); scanErr != nil {
		return scanErr
	}
	if existing > 0 {
		return nil
	}
	for _, statement := range []string{
		pinnedOverridesDDL, pinnedBlocklistDDL, pinnedLockedKeysDDL, pinnedOverridesIndex,
	} {
		if _, err = tx.ExecContext(ctx, statement); err != nil {
			return err
		}
	}
	return tx.Commit()
}
