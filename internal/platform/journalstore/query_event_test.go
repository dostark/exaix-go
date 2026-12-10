package journalstore

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestFirstEventFiltersByTrace(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "journal.db")
	writer, err := Open(path, Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = writer.Close() })
	if err = writer.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	inputs := []l1.JournalInput{
		{ID: "a", TraceID: "trace-a", Actor: "test", ActionType: "plan.detected", Timestamp: at},
		{ID: "b", TraceID: "trace-b", Actor: "test", ActionType: "request.created", Timestamp: at},
	}
	if _, err = writer.AppendInputs(ctx, inputs); err != nil {
		t.Fatal(err)
	}
	reader, err := OpenQuery(ctx, path, QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reader.Close() })
	zero := int64(0)
	actions := []string{"plan.detected", "request.created"}
	cases := []struct {
		trace string
		want  string
		found bool
	}{
		{trace: "", want: "plan.detected", found: true},
		{trace: "trace-b", want: "request.created", found: true},
		{trace: "trace-c", found: false},
	}
	for _, tc := range cases {
		query := EventQuery{Actions: actions, SinceRowID: &zero, TraceID: tc.trace}
		action, found, queryErr := reader.FirstEvent(ctx, query)
		if queryErr != nil || found != tc.found || action != tc.want {
			t.Errorf("trace %q: FirstEvent = %q, %v, %v; want %q, %v",
				tc.trace, action, found, queryErr, tc.want, tc.found)
		}
	}
}
