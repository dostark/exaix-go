package journalstore

import (
	"context"
	"database/sql"
	_ "embed"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

//go:embed journal_schema.sql
var journalSchemaSQL string

const (
	schemaStatementCount = 7
	columnTraceID        = "trace_id"
	columnActor          = "actor"
	definitionQuery      = "SELECT sql FROM sqlite_schema WHERE type = 'table' AND name = ?"
	uniqueIndexQuery     = `SELECT count(*) FROM pragma_index_list(?) WHERE "unique" = 1 AND origin <> 'pk'`
	triggerQuery         = "SELECT count(*) FROM sqlite_schema " +
		"WHERE type = 'trigger' AND tbl_name = ? COLLATE NOCASE"
)

// schemaQueryer is the read surface that a database handle and a transaction share.
type schemaQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// CheckSchema refuses activity whose definition differs from the pinned one, apart from case, spacing
// and comments, or that has a unique index of its own or a trigger.
func (s *Store) CheckSchema(ctx context.Context) error {
	return checkSchema(ctx, s.db)
}

// EnsureSchema creates activity and its indexes when the table is absent, and creates a missing index of
// an existing table. Both need Create. An existing activity table is checked, never migrated. The
// registered_clients table migrates additively on this writable store, independent of Create.
func (s *Store) EnsureSchema(ctx context.Context) error {
	exists, err := activityExists(ctx, s.db)
	if err != nil {
		return failure(ctx, err, StoreNotJournal)
	}
	if !exists && !s.create {
		return storeError(StoreNotJournal)
	}
	if exists {
		if checkErr := checkSchema(ctx, s.db); checkErr != nil {
			return checkErr
		}
	}
	if s.create {
		// Every statement skips an object that exists.
		if createErr := s.createSchema(ctx); createErr != nil {
			return createErr
		}
	}
	if clientsErr := s.ensureClientsSchema(ctx); clientsErr != nil {
		return clientsErr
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
	if definitionErr := compareDefinition(ctx, queryer); definitionErr != nil {
		return definitionErr
	}
	if indexErr := refuseCount(ctx, queryer, uniqueIndexQuery); indexErr != nil {
		return indexErr
	}
	return refuseCount(ctx, queryer, triggerQuery)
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

func expectedActivityColumns() []sqlitefile.TableColumn {
	return []sqlitefile.TableColumn{
		{Name: "id", PK: 1},
		{Name: "trace_id", NotNull: true},
		{Name: "actor", NotNull: true},
		{Name: "actor_type"},
		{Name: "agent_role"},
		{Name: "runner_kind"},
		{Name: "action_type", NotNull: true},
		{Name: "target"},
		{Name: "payload", NotNull: true},
		{Name: "prompt_tokens"},
		{Name: "completion_tokens"},
		{Name: "cost_usd"},
		{Name: "cache_read_tokens"},
		{Name: "cache_creation_tokens"},
		{Name: "timestamp"},
		{Name: "prev_hash"},
		{Name: "row_hash"},
	}
}

func compareDefinition(ctx context.Context, queryer schemaQueryer) error {
	var definition string
	if err := queryer.QueryRowContext(ctx, definitionQuery, activityTable).Scan(&definition); err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	upper := strings.ToUpper(strings.TrimSpace(definition))
	if strings.HasPrefix(upper, "CREATE VIRTUAL TABLE") || strings.Contains(upper, "WITHOUT ROWID") {
		return storeError(StoreSchemaRefused)
	}
	cols, err := sqlitefile.TableColumns(ctx, queryer, activityTable)
	if err != nil {
		return failure(ctx, err, StoreSchemaRefused)
	}
	if !slices.Equal(cols, expectedActivityColumns()) {
		return storeError(StoreSchemaRefused)
	}
	return nil
}

// refuseCount refuses the schema when the query counts at least one object of activity.
func refuseCount(ctx context.Context, queryer schemaQueryer, query string) error {
	var count int64
	if err := queryer.QueryRowContext(ctx, query, activityTable).Scan(&count); err != nil {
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
