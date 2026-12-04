package broker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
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
		Roots:      &portalRootProbe{},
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

type portalRootProbe struct {
	active map[string]uint64
	held   bool
	reads  int
}

func (p *portalRootProbe) Activate(alias string, generation uint64, _ string) error {
	if p.active == nil {
		p.active = make(map[string]uint64)
	}
	p.active[alias] = generation
	return nil
}

func (p *portalRootProbe) Deactivate(alias string) error {
	delete(p.active, alias)
	return nil
}

func (p *portalRootProbe) Reader(alias string, generation uint64) (PortalReader, error) {
	if p.active[alias] != generation {
		return nil, errors.New("wrong root generation")
	}
	return p, nil
}

func (p *portalRootProbe) Hold(ctx context.Context, fn func(ReadFunc) error) error {
	p.held = true
	defer func() { p.held = false }()
	return fn(func(context.Context, string) ([]byte, error) {
		p.reads++
		return []byte("content"), ctx.Err()
	})
}

type portalJournalProbe struct {
	inputs      []l1.JournalInput
	root        *portalRootProbe
	badReceipt  bool
	permitErr   error
	txFail      string
	txNoAck     string
	permitCalls int
	permits     int
}

func (j *portalJournalProbe) AppendInputs(_ context.Context, rows []l1.JournalInput) (l1.JournalAck, error) {
	if rows[0].ActionType == j.txFail {
		return l1.JournalAck{}, errors.New("append failed")
	}
	if rows[0].ActionType == j.txNoAck {
		return l1.JournalAck{}, nil
	}
	j.inputs = append(j.inputs, rows...)
	return l1.JournalAck{Rows: len(rows)}, nil
}

func (j *portalJournalProbe) Append(
	_ context.Context, record l1.JournalActivity, op string,
) (l1.AuditReceipt, error) {
	j.permitCalls++
	if !j.root.held {
		return l1.AuditReceipt{}, errors.New("permit outside root lease")
	}
	if j.permitErr != nil {
		return l1.AuditReceipt{}, j.permitErr
	}
	j.permits++
	if j.badReceipt {
		op = "mismatched"
	}
	return l1.AuditReceipt{
		RecordID: record.ID, OperationRef: op, Sequence: int64(j.permits),
		Digest: l1.HashJournalRecord("", record),
	}, nil
}

type managementFixture struct {
	broker  *Broker
	roots   *portalRootProbe
	journal *portalJournalProbe
	now     time.Time
}

func newManagementFixture(t *testing.T, portals []schemas.PortalPermissions) *managementFixture {
	t.Helper()
	f := &managementFixture{roots: &portalRootProbe{}, now: time.Unix(100, 0).UTC()}
	f.journal = &portalJournalProbe{root: f.roots}
	sequence := 0
	if portals == nil {
		portals = []schemas.PortalPermissions{{Alias: "docs", TargetPath: "/private/target"}}
	}
	var err error
	f.broker, err = New(Config{
		InstanceID: "inst-1", Portals: portals, Roots: f.roots, Journal: f.journal, Policy: newReadFixture(t).policy,
		Clock: func() time.Time { return f.now },
		NewID: func() (string, error) {
			sequence++
			return fmt.Sprintf("id-%d", sequence), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func mustPortalReply(t *testing.T, reply Reply) Reply {
	t.Helper()
	if reply.Reason != "" || reply.TraceID == "" {
		t.Fatalf("unexpected portal reply %+v", reply)
	}
	return reply
}

func TestBrokerWithholdsReadOnJournalFailure(t *testing.T) {
	for _, tc := range []struct {
		name      string
		fail      func(*portalJournalProbe)
		wantReads int
	}{
		{"permit failure", func(j *portalJournalProbe) { j.permitErr = errors.New("failure") }, 0},
		{"wrong receipt", func(j *portalJournalProbe) { j.badReceipt = true }, 0},
		{"outcome failure", func(j *portalJournalProbe) { j.txFail = "broker.portal.read.completed" }, 1},
		{"outcome without acknowledgment", func(j *portalJournalProbe) {
			j.txNoAck = "broker.portal.read.completed"
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newManagementFixture(t, nil)
			mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
			grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
			tc.fail(f.journal)
			req := refusalReadRequest()
			req.GrantID = grant.GrantID
			reply := f.broker.Read(t.Context(), 42, req)
			if reply.Reason != "audit_unavailable" || reply.Content != nil ||
				f.roots.reads != tc.wantReads || f.journal.permitCalls != 1 {
				t.Fatalf("got %+v after %d reads and %d permit attempts", reply, f.roots.reads, f.journal.permitCalls)
			}
		})
	}
}

func TestBrokerIssueAndActivateNeedAcknowledgedRow(t *testing.T) {
	f := newManagementFixture(t, nil)
	f.journal.txFail = "broker.portal.activated"
	reply := f.broker.Activate(t.Context(), 42, "docs")
	if reply.Reason != "audit_unavailable" || len(f.roots.active) != 0 {
		t.Fatalf("failed activation: %+v roots=%+v", reply, f.roots.active)
	}
	f.journal.txFail = ""
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	f.journal.txNoAck = "broker.grant.issued"
	reply = f.broker.IssueGrant(t.Context(), 42, "docs", nil)
	if reply.Reason != "audit_unavailable" || reply.GrantID != "" || len(f.broker.grants) != 0 {
		t.Fatalf("unacknowledged grant: %+v grants=%+v", reply, f.broker.grants)
	}
	f.journal.txNoAck = ""
	old := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	f.journal.txNoAck = "broker.portal.activated"
	reply = f.broker.Activate(t.Context(), 42, "docs")
	if reply.Reason != "audit_unavailable" || len(f.roots.active) != 0 {
		t.Fatalf("unacknowledged replacement: %+v roots=%+v", reply, f.roots.active)
	}
	req := refusalReadRequest()
	req.GrantID = old.GrantID
	if got := f.broker.Read(t.Context(), 42, req); got.Reason != "portal_inactive" {
		t.Errorf("read after failed replacement: %+v", got)
	}
}

func TestBrokerEnforcesGrantAndPortalLimits(t *testing.T) {
	portals := make([]schemas.PortalPermissions, 33)
	for i := range portals {
		portals[i] = schemas.PortalPermissions{Alias: fmt.Sprintf("docs-%d", i), TargetPath: "/private/target"}
	}
	f := newManagementFixture(t, portals)
	for i, entry := range portals[:32] {
		reply := mustPortalReply(t, f.broker.Activate(t.Context(), 42, entry.Alias))
		if reply.Generation != uint64(i+1) {
			t.Errorf("activation %d has generation %d", i, reply.Generation)
		}
	}
	if got := f.broker.Activate(t.Context(), 42, portals[32].Alias); got.Reason != "limit_reached" {
		t.Errorf("extra portal: %+v", got)
	}
	alias := portals[0].Alias
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, alias))

	def := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, alias, nil))
	if !def.ExpiresAt.Equal(f.now.Add(5 * time.Minute)) {
		t.Errorf("default expiry %v", def.ExpiresAt)
	}
	limit := int64(3600)
	for range 63 {
		reply := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, alias, &limit))
		if !reply.ExpiresAt.Equal(f.now.Add(time.Hour)) {
			t.Errorf("maximum expiry %v", reply.ExpiresAt)
		}
	}
	if got := f.broker.IssueGrant(t.Context(), 42, alias, nil); got.Reason != "limit_reached" {
		t.Errorf("extra grant: %+v", got)
	}
	f.now = f.now.Add(5 * time.Minute)
	mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, alias, nil))
	if got := f.broker.IssueGrant(t.Context(), 42, alias, nil); got.Reason != "limit_reached" {
		t.Errorf("a second new grant after purge: %+v", got)
	}
	for _, invalid := range []int64{0, 3601, int64(1) << 62} {
		if got := f.broker.IssueGrant(t.Context(), 42, alias, &invalid); got.Reason != "bad_request" {
			t.Errorf("TTL %d: %+v", invalid, got)
		}
	}
}

func TestBrokerRequiresRootAdapter(t *testing.T) {
	f := newManagementFixture(t, nil)
	cfg := f.broker.cfg
	cfg.Roots = nil
	if _, err := New(cfg); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("without roots: %v, want invalid config", err)
	}
}

func TestBrokerChecksExpiryAgainAtPermitLease(t *testing.T) {
	f := newManagementFixture(t, nil)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	firstCheck := true
	f.broker.cfg.Clock = func() time.Time {
		if firstCheck {
			firstCheck = false
			return grant.ExpiresAt.Add(-time.Nanosecond)
		}
		return grant.ExpiresAt
	}
	req := refusalReadRequest()
	req.GrantID = grant.GrantID
	reply := f.broker.Read(t.Context(), 42, req)
	if reply.Reason != "grant_expired" || reply.Content != nil || f.journal.permitCalls != 0 || f.roots.reads != 0 {
		t.Fatalf("got %+v after %d permit attempts and %d reads", reply, f.journal.permitCalls, f.roots.reads)
	}
	if len(f.journal.inputs) != 3 || f.journal.inputs[2].ActionType != "broker.portal.read.denied" {
		t.Fatalf("expected the final authorization to journal a refusal: %+v", f.journal.inputs)
	}
}
