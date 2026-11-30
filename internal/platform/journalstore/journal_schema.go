package journalstore

import (
	"context"
	"database/sql"
	_ "embed"
	"strings"
)

//go:embed journal_schema.sql
var journalSchemaSQL string

const (
	schemaStatementCount = 7
	columnText           = "TEXT"
	columnInteger        = "INTEGER"
	columnReal           = "REAL"
	columnDateTime       = "DATETIME"
	columnActor          = "actor"
	columnTraceID        = "trace_id"
)

// journalColumn is one expected logical column of activity.
type journalColumn struct {
	name         string
	columnType   string
	notNull      bool
	defaultValue *string
	primaryKey   int
}

// journalIndex is one expected explicit index of activity.
type journalIndex struct {
	name    string
	columns []string
}

// expectedColumns is the pinned logical activity schema of migration 001.
func expectedColumns() []journalColumn {
	return []journalColumn{
		{name: "id", columnType: columnText, primaryKey: 1},
		{name: columnTraceID, columnType: columnText, notNull: true},
		{name: columnActor, columnType: columnText, notNull: true},
		{name: "actor_type", columnType: columnText},
		{name: "agent_role", columnType: columnText},
		{name: "runner_kind", columnType: columnText},
		{name: "action_type", columnType: columnText, notNull: true},
		{name: "target", columnType: columnText},
		{name: "payload", columnType: columnText, notNull: true},
		{name: "prompt_tokens", columnType: columnInteger, defaultValue: new("0")},
		{name: "completion_tokens", columnType: columnInteger, defaultValue: new("0")},
		{name: "cost_usd", columnType: columnReal, defaultValue: new("0.0")},
		{name: "cache_read_tokens", columnType: columnInteger},
		{name: "cache_creation_tokens", columnType: columnInteger},
		{name: "timestamp", columnType: columnDateTime, defaultValue: new("datetime('now')")},
		{name: "prev_hash", columnType: columnText},
		{name: "row_hash", columnType: columnText},
	}
}

// expectedIndexes is the pinned set of explicit activity indexes.
func expectedIndexes() []journalIndex {
	return []journalIndex{
		{name: "idx_activity_trace", columns: []string{"trace_id"}},
		{name: "idx_activity_time", columns: []string{"timestamp"}},
		{name: "idx_activity_actor", columns: []string{"actor"}},
		{name: "idx_activity_agent_role", columns: []string{"agent_role"}},
		{name: "idx_activity_actor_type", columns: []string{"actor_type"}},
		{name: "idx_activity_runner_kind", columns: []string{"runner_kind"}},
	}
}

// schemaQueryer is the read surface that a database handle and a transaction share.
type schemaQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// CheckSchema refuses activity that diverges from the pinned logical schema or carries a trigger.
func (s *Store) CheckSchema(ctx context.Context) error {
	return checkSchema(ctx, s.db)
}

// EnsureSchema creates activity and its indexes when the table is absent and Create is set.
// An existing table is checked, never migrated.
func (s *Store) EnsureSchema(ctx context.Context) error {
	exists, err := activityExists(ctx, s.db)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	if !exists {
		if !s.create {
			return storeError(StoreNotJournal)
		}
		if createErr := s.createSchema(ctx); createErr != nil {
			return createErr
		}
	}
	return checkSchema(ctx, s.db)
}

func checkSchema(ctx context.Context, queryer schemaQueryer) error {
	exists, err := activityExists(ctx, queryer)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	if !exists {
		return storeError(StoreNotJournal)
	}
	tableType, err := lookupTableType(ctx, queryer)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	if tableType != journalTableType {
		return storeError(StoreNotJournal)
	}
	if columnErr := compareColumns(ctx, queryer); columnErr != nil {
		return columnErr
	}
	return refuseTriggers(ctx, queryer)
}

func activityExists(ctx context.Context, queryer schemaQueryer) (bool, error) {
	var count int64
	err := queryer.QueryRowContext(
		ctx, "SELECT count(*) FROM sqlite_schema WHERE name = ?", activityTable,
	).Scan(&count)
	return count > 0, err
}

func lookupTableType(ctx context.Context, queryer schemaQueryer) (string, error) {
	var tableType string
	err := queryer.QueryRowContext(
		ctx, "SELECT type FROM sqlite_schema WHERE name = ?", activityTable,
	).Scan(&tableType)
	return tableType, err
}

func compareColumns(ctx context.Context, queryer schemaQueryer) error {
	rows, err := queryer.QueryContext(ctx, "PRAGMA table_info(activity)")
	if err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	defer func() { _ = rows.Close() }()
	expected := expectedColumns()
	index := 0
	for rows.Next() {
		var cid, notNull, primaryKey int
		var name, columnType string
		var defaultValue sql.NullString
		if err = rows.Scan(&cid, &name, &columnType, &notNull, &defaultValue, &primaryKey); err != nil {
			return failure(ctx, err, StoreSchemaRefused)
		}
		if index >= len(expected) ||
			!columnMatches(expected[index], name, columnType, notNull, primaryKey, defaultValue) {
			return storeError(StoreSchemaRefused)
		}
		index++
	}
	if err = rows.Err(); err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	if index != len(expected) {
		return storeError(StoreSchemaRefused)
	}
	return nil
}

func columnMatches(
	column journalColumn, name, columnType string, notNull, primaryKey int, defaultValue sql.NullString,
) bool {
	if column.name != name || !strings.EqualFold(column.columnType, columnType) {
		return false
	}
	if column.notNull != (notNull == 1) || column.primaryKey != primaryKey {
		return false
	}
	return sameDefault(column.defaultValue, defaultValue)
}

func sameDefault(want *string, got sql.NullString) bool {
	if want == nil || !got.Valid {
		return want == nil && !got.Valid
	}
	return normalizeDefault(*want) == normalizeDefault(got.String)
}

func normalizeDefault(value string) string {
	return strings.ToLower(strings.Join(strings.Fields(value), ""))
}

func refuseTriggers(ctx context.Context, queryer schemaQueryer) error {
	var count int64
	err := queryer.QueryRowContext(
		ctx, "SELECT count(*) FROM sqlite_schema WHERE type = 'trigger' AND tbl_name = ?", activityTable,
	).Scan(&count)
	if err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	if count > 0 {
		return storeError(StoreSchemaRefused)
	}
	return nil
}

func (s *Store) createSchema(ctx context.Context) error {
	statements := splitSchemaStatements(journalSchemaSQL)
	if len(statements) != schemaStatementCount {
		return storeError(StoreSchemaRefused)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return failure(ctx, err, StoreWriteFailed)
	}
	for _, statement := range statements {
		if _, execErr := tx.ExecContext(ctx, statement); execErr != nil {
			_ = tx.Rollback()
			return failure(ctx, execErr, StoreWriteFailed)
		}
	}
	if err = tx.Commit(); err != nil {
		return failure(ctx, err, StoreWriteFailed)
	}
	return nil
}

func splitSchemaStatements(source string) []string {
	parts := strings.Split(source, ";")
	statements := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			statements = append(statements, trimmed)
		}
	}
	return statements
}
