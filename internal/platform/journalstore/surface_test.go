package journalstore

import (
	"context"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"

	"github.com/dostark/exaix-go/internal/core/l1"
)

// scalar reads one pragma value as text on the store connection.
func (s *Store) scalar(query string) (string, error) {
	var value any
	if err := s.db.QueryRowContext(context.Background(), query).Scan(&value); err != nil {
		return "", err
	}
	switch typed := value.(type) {
	case string:
		return typed, nil
	case []byte:
		return string(typed), nil
	case int64:
		return strconv.FormatInt(typed, 10), nil
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64), nil
	case nil:
		return "", nil
	default:
		return "", storeError(StoreOpenFailed)
	}
}

func TestEnsureSchemaCreatesMissingIndexes(t *testing.T) {
	store := createdJournal(t)
	if _, err := store.db.ExecContext(t.Context(), "DROP INDEX idx_activity_trace"); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if plan := queryPlan(t, store, "run-1"); !strings.Contains(plan, "idx_activity_trace") {
		t.Fatalf("query plan %q does not use the trace index", plan)
	}
}

func TestBusyTimeoutRule(t *testing.T) {
	tests := map[string]struct {
		in   float64
		want int64
	}{
		"zero":              {in: 0, want: 5000},
		"negative":          {in: -1, want: 5000},
		"not a number":      {in: math.NaN(), want: 5000},
		"small fraction":    {in: 0.3, want: 1},
		"nearest":           {in: 1234.6, want: 1235},
		"over the maximum":  {in: 1e18, want: 30000},
		"positive infinity": {in: math.Inf(1), want: 30000},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := sqlitefile.BusyTimeoutMs(test.in); got != test.want {
				t.Fatalf("sqlitefile.BusyTimeoutMs(%v) = %d, want %d", test.in, got, test.want)
			}
		})
	}
}

func TestChainRowsLegacyNullColumns(t *testing.T) {
	store := createdJournal(t)
	legacy := []string{"(NULL, 't', 'a', 'x', '{}', '2026-01-01T00:00:00.000Z')", "('r', 't', 'a', 'x', '{}', NULL)"}
	for _, columns := range legacy {
		statement := "INSERT INTO activity (id, trace_id, actor, action_type, payload, timestamp) VALUES " + columns
		if _, err := store.db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := store.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	result := l1.VerifyJournalChain(rows)
	if !result.OK || result.UnhashedPrefix != 2 {
		t.Fatalf("result %+v", result)
	}
}
