package broker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type stubIntentVerifier struct{}

func (stubIntentVerifier) VerifyEffectIntent(context.Context, l1.EffectIntentReceipt) error {
	return nil
}

type refusalJournal struct {
	inputs      []l1.JournalInput
	err         error
	ack         l1.JournalAck
	refuseEnded bool
}

func (j *refusalJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if err := ctx.Err(); j.refuseEnded && err != nil {
		return l1.JournalAck{}, err
	}
	j.inputs = append(j.inputs, inputs...)
	return j.ack, j.err
}

func (j *refusalJournal) Append(context.Context, l1.JournalActivity, string) (l1.AuditReceipt, error) {
	return l1.AuditReceipt{}, errors.New("unexpected permit append")
}

func (j *refusalJournal) ChainRows(context.Context) ([]l1.JournalChainRow, error) {
	return nil, nil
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

func TestBrokerRecordsCanceledDenialUnderEndedContext(t *testing.T) {
	for _, tc := range []struct {
		name   string
		action string
		call   func(ctx context.Context, b *Broker) Reply
	}{
		{"read refusal", "broker.portal.read.denied", func(ctx context.Context, b *Broker) Reply {
			return b.Read(ctx, 42, refusalReadRequest())
		}},
		{"endpoint rejection", "broker.portal.request.denied", func(ctx context.Context, b *Broker) Reply {
			return b.RejectRequest(ctx, 42, "portal.file.read", reasonBadRequest)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log bytes.Buffer
			journal := &refusalJournal{ack: l1.JournalAck{Rows: 1}, refuseEnded: true}
			b := refusalBroker(t, journal, &log)
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			got := tc.call(ctx, b)
			if got.Reason != ReasonCanceled || got.TraceID != "trace-id" {
				t.Fatalf("got %+v, want traced canceled", got)
			}
			if len(journal.inputs) != 1 || journal.inputs[0].ActionType != tc.action {
				t.Fatalf("unexpected rows: %+v", journal.inputs)
			}
			payload := string(journal.inputs[0].Payload)
			if !strings.Contains(payload, `"reason":"canceled"`) || !strings.Contains(payload, `"outcome":"denied"`) {
				t.Fatalf("denial payload %s, want reason canceled and outcome denied", payload)
			}
		})
	}
}

func refusalBroker(t *testing.T, journal *refusalJournal, log *bytes.Buffer) *Broker {
	t.Helper()
	ids := []string{"trace-id", "row-id"}
	b, err := New(Config{
		InstanceID:     "inst-1",
		Portals:        []schemas.PortalPermissions{{Alias: "docs", TargetPath: "/private/target"}},
		Policy:         newReadFixture(t).policy,
		Roots:          &portalRootProbe{},
		Git:            stubPortalGitResolver{},
		IntentVerifier: stubIntentVerifier{},
		Journal:        journal,
		Clock:          func() time.Time { return time.Unix(100, 0) },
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

type stubPortalGitResolver struct{}

func (stubPortalGitResolver) Git(PortalRef) (PortalGit, error) {
	return nil, ErrPortalGitNotActive
}

type portalRootProbe struct {
	active    map[string]uint64
	held      bool
	reads     int
	listCalls int
	onHold    func()
	entries   map[string][]PortalEntry
	toolRead  func(ctx context.Context, name string, limit int) ([]byte, error)
	toolList  func(ctx context.Context, dir string) ([]readtools.Entry, error)
	toolHold  int
}

func (p *portalRootProbe) Activate(alias string, generation uint64, _ leaf.ResourceID, _ string) error {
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

func (p *portalRootProbe) Lister(alias string, generation uint64) (PortalLister, error) {
	if p.active[alias] != generation {
		return nil, errors.New("wrong root generation")
	}
	return p, nil
}

func (p *portalRootProbe) List(_ context.Context, dir string) ([]PortalEntry, error) {
	if p.entries == nil {
		return nil, nil
	}
	return p.entries[dir], nil
}

func (p *portalRootProbe) Hold(ctx context.Context, fn func(ReadFunc) error) error {
	p.held = true
	defer func() { p.held = false }()
	if p.onHold != nil {
		p.onHold()
	}
	return fn(func(context.Context, string) ([]byte, error) {
		p.reads++
		return []byte("content"), ctx.Err()
	})
}

func (p *portalRootProbe) HoldTools(ctx context.Context, fn func(readtools.FS) error) error {
	p.held = true
	p.toolHold++
	defer func() { p.held = false }()
	if p.onHold != nil {
		p.onHold()
	}
	return fn(&portalToolProbe{probe: p, ctx: ctx})
}

type portalToolProbe struct {
	probe *portalRootProbe
	ctx   context.Context
}

func (p *portalToolProbe) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	p.probe.reads++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.probe.toolRead != nil {
		return p.probe.toolRead(ctx, name, limit)
	}
	return []byte("content"), p.ctx.Err()
}

func (p *portalToolProbe) List(ctx context.Context, dir string) ([]readtools.Entry, error) {
	p.probe.listCalls++
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.probe.toolList != nil {
		return p.probe.toolList(ctx, dir)
	}
	entries := p.probe.entries[dir]
	out := make([]readtools.Entry, 0, len(entries))
	for _, entry := range entries {
		out = append(out, readtools.Entry{Name: entry.Name, IsDir: entry.IsDir})
	}
	return out, nil
}

type portalJournalProbe struct {
	mu            sync.Mutex
	inputs        []l1.JournalInput
	root          *portalRootProbe
	badReceipt    bool
	permitErr     error
	txFail        string
	txNoAck       string
	permitCalls   int
	permits       int
	permitRecords []l1.JournalActivity
}

func (j *portalJournalProbe) AppendInputs(_ context.Context, rows []l1.JournalInput) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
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
	j.mu.Lock()
	defer j.mu.Unlock()
	j.permitCalls++
	if !j.root.held {
		return l1.AuditReceipt{}, errors.New("permit outside root lease")
	}
	if j.permitErr != nil {
		return l1.AuditReceipt{}, j.permitErr
	}
	j.permits++
	j.permitRecords = append(j.permitRecords, record)
	if j.badReceipt {
		op = "mismatched"
	}
	return l1.AuditReceipt{
		RecordID: record.ID, OperationRef: op, Sequence: int64(j.permits),
		Digest: l1.HashJournalRecord("", record),
	}, nil
}

func (j *portalJournalProbe) ChainRows(context.Context) ([]l1.JournalChainRow, error) {
	return nil, nil
}

type managementFixture struct {
	broker  *Broker
	roots   *portalRootProbe
	journal *portalJournalProbe
	now     time.Time
	log     bytes.Buffer
}

func newManagementFixture(t *testing.T, portals []schemas.PortalPermissions) *managementFixture {
	t.Helper()
	f := &managementFixture{roots: &portalRootProbe{}, now: time.Unix(100, 0).UTC()}
	f.journal = &portalJournalProbe{root: f.roots}
	var seqMu sync.Mutex
	sequence := 0
	if portals == nil {
		portals = []schemas.PortalPermissions{{Alias: "docs", TargetPath: "/private/target"}}
	}
	var err error
	f.broker, err = New(Config{
		InstanceID: "inst-1", Portals: portals, Roots: f.roots, Git: stubPortalGitResolver{},
		IntentVerifier: stubIntentVerifier{}, Journal: f.journal, Policy: newReadFixture(t).policy,
		Clock: func() time.Time { return f.now },
		NewID: func() (string, error) {
			seqMu.Lock()
			defer seqMu.Unlock()
			sequence++
			return fmt.Sprintf("id-%d", sequence), nil
		},
		Logger: slog.New(slog.NewJSONHandler(&f.log, nil)),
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

func TestBrokerLeaseSerializesAuthorityChanges(t *testing.T) {
	cases := []struct {
		name   string
		change func(context.Context, *Broker, Reply) Reply
		reason Reason
	}{
		{"revoke", func(ctx context.Context, b *Broker, g Reply) Reply {
			return b.RevokeGrant(ctx, 42, g.GrantID)
		}, ReasonGrantRevoked},
		{"deactivate", func(ctx context.Context, b *Broker, _ Reply) Reply {
			return b.Deactivate(ctx, 42, "docs")
		}, ReasonPortalInactive},
		{"reactivate", func(ctx context.Context, b *Broker, _ Reply) Reply {
			return b.Activate(ctx, 42, "docs")
		}, ReasonStaleGeneration},
	}
	for _, tc := range cases {
		t.Run(tc.name+"_before_lease", func(t *testing.T) {
			assertChangeBeforeLeaseRefusesRead(t, tc.change, tc.reason)
		})
		t.Run(tc.name+"_waits_for_inflight_read", func(t *testing.T) {
			assertConcurrentChangeWaitsForRead(t, tc.change, tc.reason)
		})
	}
}

func assertChangeBeforeLeaseRefusesRead(
	t *testing.T, change func(context.Context, *Broker, Reply) Reply, want Reason,
) {
	t.Helper()
	f := newManagementFixture(t, nil)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))

	baseNewID := f.broker.cfg.NewID
	readsSeen := 0
	f.broker.cfg.NewID = func() (string, error) {
		readsSeen++
		if readsSeen == 2 {
			f.broker.cfg.NewID = baseNewID
			mustPortalReply(t, change(t.Context(), f.broker, grant))
		}
		return baseNewID()
	}
	req := refusalReadRequest()
	req.GrantID = grant.GrantID
	reply := f.broker.Read(t.Context(), 42, req)
	if reply.Reason != want || reply.Content != nil || f.journal.permitCalls != 0 || f.roots.reads != 0 {
		t.Fatalf("got %+v, want %q with 0 permits (%d) and 0 reads (%d)",
			reply, want, f.journal.permitCalls, f.roots.reads)
	}
}

func assertConcurrentChangeWaitsForRead(
	t *testing.T, change func(context.Context, *Broker, Reply) Reply, want Reason,
) {
	t.Helper()
	f := newManagementFixture(t, nil)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))

	inHold := make(chan struct{})
	releaseHold := make(chan struct{})
	changeBegan := make(chan struct{})
	changeDone := make(chan Reply, 1)

	f.roots.onHold = func() {
		close(inHold)
		<-releaseHold
	}
	baseNewID := f.broker.cfg.NewID
	var idMu sync.Mutex
	watchChange := false
	f.broker.cfg.NewID = func() (string, error) {
		idMu.Lock()
		notify := watchChange
		watchChange = false
		id, err := baseNewID()
		idMu.Unlock()
		if notify {
			close(changeBegan)
		}
		return id, err
	}

	readDone := make(chan Reply, 1)
	req := refusalReadRequest()
	req.GrantID = grant.GrantID
	go func() { readDone <- f.broker.Read(t.Context(), 42, req) }()
	<-inHold

	idMu.Lock()
	watchChange = true
	idMu.Unlock()
	go func() { changeDone <- change(t.Context(), f.broker, grant) }()
	<-changeBegan

	select {
	case got := <-changeDone:
		t.Fatalf("authority change completed while read held lease: %+v", got)
	default:
	}
	close(releaseHold)

	readReply := <-readDone
	if string(readReply.Content) != "content" || readReply.Reason != "" {
		t.Fatalf("in-flight read failed: %+v", readReply)
	}
	mustPortalReply(t, <-changeDone)
	f.roots.onHold = nil
	after := f.broker.Read(t.Context(), 42, req)
	if after.Reason != want || after.Content != nil || f.roots.reads != 1 {
		t.Fatalf("after change got %+v with %d reads, want %q and 1 total read", after, f.roots.reads, want)
	}
}

func TestBrokerRevokeAndDeactivateTakeEffectWhenJournalFails(t *testing.T) {
	assertRevokePersistsAcrossJournalFailure(t)
	assertDeactivatePersistsAcrossJournalFailure(t)
	assertRevokeAndDeactivateRefusals(t)
}

func assertRevokePersistsAcrossJournalFailure(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, nil)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))

	f.journal.txFail = EventGrantRevoked
	failed := f.broker.RevokeGrant(t.Context(), 42, grant.GrantID)
	if failed.Reason != ReasonAuditUnavailable {
		t.Fatalf("failed revoke journal: got %+v, want audit_unavailable", failed)
	}
	assertLogFields(t, f.log.String(),
		`"msg":"broker.audit.degraded"`, `"action":"broker.grant.revoked"`, `"reason":"audit_unavailable"`,
	)
	f.journal.txFail = ""
	req := refusalReadRequest()
	req.GrantID = grant.GrantID
	denied := f.broker.Read(t.Context(), 42, req)
	if denied.Reason != ReasonGrantRevoked || f.journal.permitCalls != 0 || f.roots.reads != 0 {
		t.Fatalf("read after failed revoke journal: %+v permits=%d reads=%d",
			denied, f.journal.permitCalls, f.roots.reads)
	}
	repeat := mustPortalReply(t, f.broker.RevokeGrant(t.Context(), 42, grant.GrantID))
	if repeat.GrantID != grant.GrantID {
		t.Fatalf("repeat revoke grant ID = %q, want %q", repeat.GrantID, grant.GrantID)
	}
	last := f.journal.inputs[len(f.journal.inputs)-1]
	if last.ActionType != EventGrantRevoked || !bytes.Contains(last.Payload, []byte(`"outcome":"unchanged"`)) {
		t.Fatalf("repeat revoke row: %+v payload=%s", last, last.Payload)
	}
}

func assertDeactivatePersistsAcrossJournalFailure(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, nil)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))

	f.journal.txNoAck = EventPortalDeactivated
	failed := f.broker.Deactivate(t.Context(), 42, "docs")
	if failed.Reason != ReasonAuditUnavailable || len(f.roots.active) != 0 {
		t.Fatalf("unacknowledged deactivate: %+v roots=%+v", failed, f.roots.active)
	}
	assertLogFields(t, f.log.String(),
		`"msg":"broker.audit.degraded"`, `"action":"broker.portal.deactivated"`, `"reason":"audit_unavailable"`,
	)
	f.journal.txNoAck = ""
	req := refusalReadRequest()
	req.GrantID = grant.GrantID
	denied := f.broker.Read(t.Context(), 42, req)
	if denied.Reason != ReasonPortalInactive || f.journal.permitCalls != 0 || f.roots.reads != 0 {
		t.Fatalf("read after deactivate: %+v permits=%d reads=%d", denied, f.journal.permitCalls, f.roots.reads)
	}
	repeat := mustPortalReply(t, f.broker.Deactivate(t.Context(), 42, "docs"))
	if repeat.Portal != "docs" || repeat.Generation != 0 {
		t.Fatalf("repeat deactivate = %+v, want docs generation 0", repeat)
	}
	last := f.journal.inputs[len(f.journal.inputs)-1]
	if last.ActionType != EventPortalDeactivated || !bytes.Contains(last.Payload, []byte(`"outcome":"unchanged"`)) {
		t.Fatalf("repeat deactivate row: %+v payload=%s", last, last.Payload)
	}
}

func assertRevokeAndDeactivateRefusals(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, []schemas.PortalPermissions{
		{Alias: "docs", TargetPath: "/private/target"},
		{
			Alias: "write-only", TargetPath: "/private/target",
			Operations: []leaf.PortalOperation{leaf.PortalOperationWrite},
		},
	})
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	ttl := int64(1)
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", &ttl))

	if got := f.broker.RevokeGrant(t.Context(), 42, "grant-absent"); got.Reason != ReasonGrantNotFound {
		t.Errorf("unknown grant: %+v", got)
	}
	if got := f.broker.RevokeGrant(t.Context(), 99, grant.GrantID); got.Reason != ReasonPrincipalMismatch {
		t.Errorf("wrong peer: %+v", got)
	}
	f.now = f.now.Add(time.Second)
	if got := f.broker.RevokeGrant(t.Context(), 42, grant.GrantID); got.Reason != ReasonGrantExpired {
		t.Errorf("expired grant: %+v", got)
	}
	if got := f.broker.Deactivate(t.Context(), 42, "unknown"); got.Reason != ReasonUnknownPortal {
		t.Errorf("unknown portal: %+v", got)
	}
	if got := f.broker.Deactivate(t.Context(), 42, "write-only"); got.Reason != ReasonPortalIneligible {
		t.Errorf("ineligible portal: %+v", got)
	}
}

func TestActivePortalReportsHeldActivation(t *testing.T) {
	f := newManagementFixture(t, nil)
	inactive := PortalActivation{InstanceID: f.broker.cfg.InstanceID, PolicyRevision: soloPolicyRev}
	check := func(name, alias string, want PortalActivation, active bool) {
		t.Helper()
		rows := len(f.journal.inputs)
		if got, ok := f.broker.ActivePortal(alias); ok != active || got != want {
			t.Errorf("%s: activation = %+v, %v, want %+v, %v", name, got, ok, want, active)
		}
		if len(f.journal.inputs) != rows {
			t.Errorf("%s: the read wrote a row", name)
		}
	}
	check("before", "docs", inactive, false)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	reply := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	want := inactive
	want.Alias, want.RepositoryID, want.Generation = "docs", "portal/docs", reply.Generation
	want.TargetDigest = leaf.Digest(digestPath("/private/target"))
	check("active", "docs", want, true)
	check("unknown", "other", inactive, false)
	mustPortalReply(t, f.broker.Deactivate(t.Context(), 42, "docs"))
	check("after", "docs", inactive, false)
}
