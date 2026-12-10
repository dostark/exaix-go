package journalstore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

const (
	// MaxWaitEvents bounds the number of action types in one wait query.
	MaxWaitEvents = 32
	// The eventFilterArgs constant counts the trace and cursor arguments beside the action types.
	eventFilterArgs = 2

	canonicalStoredTimestamp = "CASE WHEN length(timestamp) = 19 AND substr(timestamp, 11, 1) = ' ' " +
		"THEN substr(timestamp, 1, 10) || 'T' || substr(timestamp, 12) || '.000Z' ELSE timestamp END"
	normalizedStoredTimestamp = "strftime('%Y-%m-%dT%H:%M:%fZ', timestamp, '+0 seconds')"
	timestampCursor           = " AND typeof(timestamp) = 'text' AND " +
		"length(CAST(timestamp AS BLOB)) = length(timestamp) AND " + normalizedStoredTimestamp +
		" = (" + canonicalStoredTimestamp + ") AND " + normalizedStoredTimestamp + " COLLATE BINARY > ?"
)

// EventQuery selects the first matching committed event above an exclusive cursor.
// SinceRowID takes precedence over Since, which uses the canonical UTC millisecond form.
// A non-empty TraceID keeps only the events of that trace.
type EventQuery struct {
	Actions    []string
	SinceRowID *int64
	Since      string
	TraceID    string
}

// FirstEvent returns the earliest committed matching action in rowid order.
func (s *QueryStore) FirstEvent(ctx context.Context, query EventQuery) (action string, found bool, err error) {
	if len(query.Actions) == 0 || len(query.Actions) > MaxWaitEvents {
		return "", false, errors.New("journal event count is out of range")
	}
	if query.SinceRowID == nil && query.Since == "" {
		return "", false, errors.New("journal event query needs a cursor")
	}
	statement, args := firstEventStatement(query)
	err = s.handle.Conn().QueryRowContext(ctx, statement, args...).Scan(&action)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	case err != nil:
		return "", false, s.readFailure(ctx, err)
	default:
		return action, true, nil
	}
}

func firstEventStatement(query EventQuery) (statement string, args []any) {
	marks := strings.Repeat("?,", len(query.Actions)-1) + "?"
	statement = "SELECT action_type FROM activity WHERE action_type IN (" + marks + ")"
	args = make([]any, 0, len(query.Actions)+eventFilterArgs)
	for _, action := range query.Actions {
		args = append(args, action)
	}
	if query.TraceID != "" {
		statement += " AND " + columnTraceID + " = ?"
		args = append(args, query.TraceID)
	}
	switch {
	case query.SinceRowID != nil:
		statement += " AND rowid > ?"
		args = append(args, *query.SinceRowID)
	case strings.HasPrefix(query.Since, "10000-"):
		// A timezone offset can put the cursor past every four-digit stored year.
		statement += " AND 0"
	default:
		statement += timestampCursor
		args = append(args, query.Since)
	}
	return statement + " ORDER BY rowid ASC LIMIT 1", args
}
