package journalstore

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"math"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

const (
	// DefaultListLimit is the number of rows listed when the caller uses the CLI default.
	DefaultListLimit = 50
	// MaxListLimit bounds the number of rows that a list query may return.
	MaxListLimit = 1000
	// MaxListBytes bounds the selected text that one list request may materialize.
	MaxListBytes = 16 << 20

	maxActivityTokens   = 1<<53 - 1
	activityListColumns = "SELECT id, trace_id, actor, actor_type, agent_role, runner_kind, " +
		"action_type, target, payload, prompt_tokens, completion_tokens, cost_usd, " +
		"CASE WHEN typeof(timestamp) = 'text' THEN CAST(timestamp AS TEXT) END AS timestamp " +
		"FROM activity"
	activityDisplayColumns = "SELECT trace_id, actor, agent_role, action_type, target, cost_usd, " +
		"CASE WHEN typeof(timestamp) = 'text' THEN CAST(timestamp AS TEXT) END AS timestamp " +
		"FROM activity"
	activityListOrder      = " ORDER BY activity.timestamp DESC, rowid DESC LIMIT ?"
	activitySizeExpression = "COALESCE(length(CAST(id AS BLOB)),0)+COALESCE(length(CAST(trace_id AS BLOB)),0)+" +
		"COALESCE(length(CAST(actor AS BLOB)),0)+COALESCE(length(CAST(actor_type AS BLOB)),0)+" +
		"COALESCE(length(CAST(agent_role AS BLOB)),0)+COALESCE(length(CAST(runner_kind AS BLOB)),0)+" +
		"COALESCE(length(CAST(action_type AS BLOB)),0)+COALESCE(length(CAST(target AS BLOB)),0)+" +
		"COALESCE(length(CAST(payload AS BLOB)),0)+COALESCE(length(CAST(prompt_tokens AS BLOB)),0)+" +
		"COALESCE(length(CAST(completion_tokens AS BLOB)),0)+COALESCE(length(CAST(cost_usd AS BLOB)),0)+" +
		"COALESCE(length(CAST(timestamp AS BLOB)),0)"
	activityDisplaySizeExpression = "COALESCE(length(CAST(trace_id AS BLOB)),0)+" +
		"COALESCE(length(CAST(actor AS BLOB)),0)+COALESCE(length(CAST(agent_role AS BLOB)),0)+" +
		"COALESCE(length(CAST(action_type AS BLOB)),0)+COALESCE(length(CAST(target AS BLOB)),0)+" +
		"COALESCE(length(CAST(cost_usd AS BLOB)),0)+COALESCE(length(CAST(timestamp AS BLOB)),0)"
	activityHiddenValid = "typeof(id) = 'text' AND typeof(payload) = 'text' AND " +
		"typeof(actor_type) IN ('text','null') AND typeof(runner_kind) IN ('text','null') AND " +
		"(prompt_tokens IS NULL OR (typeof(prompt_tokens) = 'integer' AND " +
		"prompt_tokens BETWEEN 0 AND 9007199254740991)) AND " +
		"(completion_tokens IS NULL OR (typeof(completion_tokens) = 'integer' AND " +
		"completion_tokens BETWEEN 0 AND 9007199254740991))"
)

// ErrEmpty reports a database whose schema has no objects. OpenQuery returns it only with AllowEmpty.
var ErrEmpty = errors.New("empty journal database")

// QueryOptions configures a read-only journal connection.
type QueryOptions struct {
	BusyTimeoutMs float64
	AllowEmpty    bool
}

// QueryStore owns the physical connection that passed journal schema admission.
type QueryStore struct {
	handle *sqlitefile.ReadHandle
}

// ActivityFilter selects activity rows by exact values. An empty field selects every value.
// Limit is 1 through MaxListLimit.
type ActivityFilter struct {
	TraceID    string
	ActionType string
	Actor      string
	Target     string
	Limit      int
}

// ActivityRow is one list row in the journal's CLI field order.
// Nullable columns retain SQL NULL. The payload and timestamp retain their stored text.
// A DisplayOnly row validates its hidden fields but leaves ID, Payload, ActorType, RunnerKind
// and both token counts at their zero values.
type ActivityRow struct {
	ID               string   `json:"id"`
	TraceID          string   `json:"trace_id"`
	Actor            *string  `json:"actor"`
	ActorType        *string  `json:"actor_type"`
	AgentRole        *string  `json:"agent_role"`
	RunnerKind       *string  `json:"runner_kind"`
	ActionType       string   `json:"action_type"`
	Target           *string  `json:"target"`
	Payload          string   `json:"payload"`
	PromptTokens     int64    `json:"prompt_tokens"`
	CompletionTokens int64    `json:"completion_tokens"`
	CostUSD          *float64 `json:"cost_usd"`
	Timestamp        string   `json:"timestamp"`
}

// OpenQuery admits one existing journal on a connection that cannot write.
// It does not create, recover or convert the database.
func OpenQuery(ctx context.Context, path string, opts QueryOptions) (*QueryStore, error) {
	handle, err := sqlitefile.OpenReadOnly(ctx, path, sqlitefile.ReadOptions{
		BusyTimeoutMs: opts.BusyTimeoutMs,
		CheckSchema: func(ctx context.Context, conn *sql.Conn) error {
			return admitQuery(ctx, conn, opts.AllowEmpty)
		},
	})
	if err != nil {
		return nil, queryOpenFailure(ctx, err)
	}
	return &QueryStore{handle: handle}, nil
}

func queryOpenFailure(ctx context.Context, err error) error {
	if _, ok := errors.AsType[*sqlitefile.Error](err); ok {
		return journalPathFailure(err)
	}
	if _, ok := errors.AsType[*StoreError](err); ok || errors.Is(err, ErrEmpty) {
		return err
	}
	return queryFailure(ctx, err, StoreOpenFailed)
}

func admitQuery(ctx context.Context, conn *sql.Conn, allowEmpty bool) error {
	var objects int64
	if err := conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&objects); err != nil {
		return queryFailure(ctx, err, StoreNotJournal)
	}
	if objects == 0 {
		if allowEmpty {
			return ErrEmpty
		}
		return storeError(StoreNotJournal)
	}
	return checkSchema(ctx, conn)
}

func queryFailure(ctx context.Context, err error, fallback StoreErrorKind) error {
	if unusableQueryConnection(err) {
		fallback = StoreOpenFailed
	}
	return failure(ctx, err, fallback)
}

func unusableQueryConnection(err error) bool {
	return errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) || accessFailure(err) != nil
}

// Close releases both the admitted connection and its handle.
func (s *QueryStore) Close() error {
	if s == nil || s.handle == nil {
		return nil
	}
	if err := s.handle.Close(); err != nil {
		return storeError(StoreOpenFailed)
	}
	return nil
}

// HeadSequence returns the committed journal head, or zero when it has no rows.
func (s *QueryStore) HeadSequence(ctx context.Context) (int64, error) {
	var head int64
	const headSequence = "SELECT COALESCE(MAX(rowid), 0) FROM activity"
	if err := s.handle.Conn().QueryRowContext(ctx, headSequence).Scan(&head); err != nil {
		return 0, s.readFailure(ctx, err)
	}
	return head, nil
}

// ChainRows returns every stored activity row in rowid order over the admitted read-only connection.
// It matches Store.ChainRows without opening a writable connection or changing the journal.
func (s *QueryStore) ChainRows(ctx context.Context) ([]l1.JournalChainRow, error) {
	rows, err := s.handle.Conn().QueryContext(ctx, chainQuery)
	if err != nil {
		return nil, s.readFailure(ctx, err)
	}
	defer func() { _ = rows.Close() }()
	chain := make([]l1.JournalChainRow, 0)
	for rows.Next() {
		var sequence int64
		var trace, actor, action, payload string
		var id, timestamp, prev, rowHash sql.NullString
		if err = rows.Scan(&sequence, &id, &trace, &actor, &action, &timestamp, &payload, &prev, &rowHash); err != nil {
			return nil, s.readFailure(ctx, err)
		}
		chain = append(chain, l1.JournalChainRow{
			Sequence: sequence, ID: id.String, TraceID: trace, Actor: actor, ActionType: action,
			Timestamp: timestamp.String, Payload: payload,
			PrevHash: nullableText(prev), RowHash: nullableText(rowHash), IDMissing: !id.Valid,
		})
	}
	if err = rows.Err(); err != nil {
		return nil, s.readFailure(ctx, err)
	}
	return chain, nil
}

// ListOptions selects the projection for one list query.
type ListOptions struct {
	// DisplayOnly selects the table fields. The payload, id, actor_type, runner_kind and token
	// counts are validated but not returned.
	DisplayOnly bool
}

// List returns the newest activity rows, using descending rowid to order timestamp ties.
func (s *QueryStore) List(ctx context.Context, filter ActivityFilter, opts ListOptions) ([]ActivityRow, error) {
	if filter.Limit < 1 || filter.Limit > MaxListLimit {
		return nil, errors.New("journal list limit is out of range")
	}
	return s.readActivity(ctx, filter, opts.DisplayOnly)
}

func (s *QueryStore) readFailure(ctx context.Context, err error) error {
	if unusableQueryConnection(err) {
		_ = s.Close()
	}
	return queryFailure(ctx, err, StoreNotJournal)
}

func listWhere(filter ActivityFilter) (where string, args []any) {
	var conditions []string
	for _, field := range []struct{ column, value string }{
		{columnTraceID, filter.TraceID},
		{"action_type", filter.ActionType},
		{columnActor, filter.Actor},
		{"target", filter.Target},
	} {
		if field.value != "" {
			conditions = append(conditions, field.column+" = ?")
			args = append(args, field.value)
		}
	}
	if len(conditions) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(conditions, " AND "), args
}

func listActivitySQL(filter ActivityFilter, displayOnly bool) (query string, args []any) {
	columns := activityListColumns
	if displayOnly {
		columns = activityDisplayColumns
	}
	where, args := listWhere(filter)
	return columns + where + activityListOrder, append(args, filter.Limit)
}

func listSizeSQL(filter ActivityFilter, displayOnly bool) (query string, args []any) {
	columns := activityListColumns
	expression := activitySizeExpression
	if displayOnly {
		columns = activityDisplayColumns
		expression = activityDisplaySizeExpression
	}
	where, args := listWhere(filter)
	inner := columns + where + activityListOrder
	return "SELECT COALESCE(SUM(" + expression + "), 0) FROM (" + inner + ")", append(args, filter.Limit)
}

// readActivity checks the selected text size and reads it in one read transaction.
func (s *QueryStore) readActivity(ctx context.Context, filter ActivityFilter, displayOnly bool) ([]ActivityRow, error) {
	tx, err := s.handle.Conn().BeginTx(ctx, nil)
	if err != nil {
		return nil, s.readFailure(ctx, err)
	}
	if err = checkSelectedRows(ctx, tx, filter, displayOnly); err != nil {
		_ = tx.Rollback()
		if KindOf(err) == StoreResultTooLarge {
			return nil, err
		}
		return nil, s.readFailure(ctx, err)
	}
	rows, err := readActivityRows(ctx, tx, filter, displayOnly)
	if err != nil {
		_ = tx.Rollback()
		return nil, s.readFailure(ctx, err)
	}
	if err = tx.Commit(); err != nil {
		return nil, s.readFailure(ctx, err)
	}
	return rows, nil
}

func checkSelectedRows(ctx context.Context, tx *sql.Tx, filter ActivityFilter, displayOnly bool) error {
	size, err := listBytes(ctx, tx, filter, displayOnly)
	if err != nil {
		return err
	}
	if size > MaxListBytes {
		return storeError(StoreResultTooLarge)
	}
	if displayOnly {
		return checkHiddenFields(ctx, tx, filter)
	}
	return nil
}

func listBytes(ctx context.Context, tx *sql.Tx, filter ActivityFilter, displayOnly bool) (int64, error) {
	query, args := listSizeSQL(filter, displayOnly)
	var size int64
	err := tx.QueryRowContext(ctx, query, args...).Scan(&size)
	return size, err
}

func checkHiddenFields(ctx context.Context, tx *sql.Tx, filter ActivityFilter) error {
	where, args := listWhere(filter)
	query := "SELECT count(*) FROM (SELECT id, payload, actor_type, runner_kind, prompt_tokens, completion_tokens " +
		"FROM activity" + where + activityListOrder + ") WHERE NOT (" + activityHiddenValid + ")"
	var invalid int64
	if err := tx.QueryRowContext(ctx, query, append(args, filter.Limit)...).Scan(&invalid); err != nil {
		return err
	}
	if invalid != 0 {
		return storeError(StoreNotJournal)
	}
	return nil
}

func readActivityRows(
	ctx context.Context, tx *sql.Tx, filter ActivityFilter, displayOnly bool,
) ([]ActivityRow, error) {
	query, args := listActivitySQL(filter, displayOnly)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]ActivityRow, 0)
	for rows.Next() {
		var row ActivityRow
		var scanErr error
		if displayOnly {
			scanErr = row.scanDisplay(rows)
		} else {
			scanErr = row.scan(rows)
		}
		if scanErr != nil {
			return nil, scanErr
		}
		result = append(result, row)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	return result, nil
}

func (r *ActivityRow) scan(rows *sql.Rows) error {
	return rows.Scan(
		activityText(&r.ID), activityText(&r.TraceID),
		nullableActivityText(&r.Actor), nullableActivityText(&r.ActorType),
		nullableActivityText(&r.AgentRole), nullableActivityText(&r.RunnerKind),
		activityText(&r.ActionType), nullableActivityText(&r.Target), activityText(&r.Payload),
		activityTokens(&r.PromptTokens), activityTokens(&r.CompletionTokens), activityCost(&r.CostUSD),
		activityText(&r.Timestamp),
	)
}

func (r *ActivityRow) scanDisplay(rows *sql.Rows) error {
	return rows.Scan(
		activityText(&r.TraceID), nullableActivityText(&r.Actor), nullableActivityText(&r.AgentRole),
		activityText(&r.ActionType), nullableActivityText(&r.Target), activityCost(&r.CostUSD),
		activityText(&r.Timestamp),
	)
}

type activityColumn func(any) error

func (c activityColumn) Scan(src any) error { return c(src) }

func activityText(dest *string) activityColumn {
	return func(src any) error {
		text, ok := src.(string)
		if !ok {
			return storeError(StoreNotJournal)
		}
		*dest = text
		return nil
	}
}

func nullableActivityText(dest **string) activityColumn {
	return func(src any) error {
		if src == nil {
			*dest = nil
			return nil
		}
		var text string
		if err := activityText(&text).Scan(src); err != nil {
			return err
		}
		*dest = new(text)
		return nil
	}
}

func activityTokens(dest *int64) activityColumn {
	return func(src any) error {
		if src == nil {
			*dest = 0
			return nil
		}
		tokens, ok := src.(int64)
		if !ok || tokens < 0 || tokens > maxActivityTokens {
			return storeError(StoreNotJournal)
		}
		*dest = tokens
		return nil
	}
}

func activityCost(dest **float64) activityColumn {
	return func(src any) error {
		switch value := src.(type) {
		case nil:
			*dest = nil
		case float64:
			if value < 0 || math.IsNaN(value) || math.IsInf(value, 0) {
				return storeError(StoreNotJournal)
			}
			*dest = new(value)
		case int64:
			if value < 0 {
				return storeError(StoreNotJournal)
			}
			*dest = new(float64(value))
		default:
			return storeError(StoreNotJournal)
		}
		return nil
	}
}
