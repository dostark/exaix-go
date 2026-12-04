package broker

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

type refusalJournal struct {
	inputs []l1.JournalInput
	err    error
	ack    l1.JournalAck
}

func (j *refusalJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	j.inputs = append(j.inputs, inputs...)
	return j.ack, j.err
}

func (j *refusalJournal) Append(context.Context, l1.JournalActivity, string) (l1.AuditReceipt, error) {
	return l1.AuditReceipt{}, errors.New("unexpected permit append")
}

func TestBrokerDenialJournalFailureReportsAuditUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"append failure", errors.New("private journal error")},
		{"missing acknowledgment", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			journal := &refusalJournal{err: tc.err}
			b := refusalBroker(t, journal, &log)
			got := b.Read(t.Context(), 42, refusalReadRequest())
			if got.Reason != "audit_unavailable" || got.TraceID != "trace-id" {
				t.Fatalf("got %+v, want traced audit_unavailable", got)
			}
			if len(journal.inputs) != 1 || journal.inputs[0].ActionType != "broker.portal.read.denied" {
				t.Fatalf("unexpected append attempts: %+v", journal.inputs)
			}
			assertLogFields(t, log.String(),
				`"msg":"broker.audit.degraded"`, `"trace_id":"trace-id"`, `"action":"broker.portal.read.denied"`,
				`"reason":"audit_unavailable"`,
			)
			assertRefusalRedacted(t, log.String(), journal.inputs[0].Payload)
		})
	}
}

func TestRecordedPortalRefusalLogsItsTraceAndReason(t *testing.T) {
	var log bytes.Buffer
	journal := &refusalJournal{ack: l1.JournalAck{Rows: 1}}
	b := refusalBroker(t, journal, &log)
	got := b.Read(t.Context(), 42, refusalReadRequest())
	if got.Reason != "grant_not_found" || got.TraceID != "trace-id" {
		t.Fatalf("got %+v, want traced grant_not_found", got)
	}
	assertLogFields(t, log.String(),
		`"level":"WARN"`, `"msg":"broker.request.refused"`, `"trace_id":"trace-id"`,
		`"op":"portal.file.read"`, `"reason":"grant_not_found"`,
	)
}

func refusalBroker(t *testing.T, journal *refusalJournal, log *bytes.Buffer) *Broker {
	t.Helper()
	ids := []string{"trace-id", "row-id"}
	b, err := New(Config{
		InstanceID: "inst-1",
		Portals:    []schemas.PortalPermissions{{Alias: "docs", TargetPath: "/private/target"}},
		Policy:     newReadFixture(t).policy,
		Journal:    journal,
		Clock:      func() time.Time { return time.Unix(100, 0) },
		NewID: func() (string, error) {
			id := ids[0]
			ids = ids[1:]
			return id, nil
		},
		Logger: slog.New(slog.NewJSONHandler(log, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func refusalReadRequest() ReadRequest {
	return ReadRequest{Alias: "docs", Action: "read", GrantID: "incoming-grant", Path: "private-name"}
}

func assertLogFields(t *testing.T, log string, fields ...string) {
	t.Helper()
	for _, field := range fields {
		if !strings.Contains(log, field) {
			t.Errorf("missing %s in %s", field, log)
		}
	}
}

func assertRefusalRedacted(t *testing.T, log string, payload []byte) {
	t.Helper()
	for _, secret := range []string{"private journal error", "private-name", "private/target", "incoming-grant"} {
		if strings.Contains(log, secret) || bytes.Contains(payload, []byte(secret)) {
			t.Errorf("refusal exposed %q", secret)
		}
	}
}
