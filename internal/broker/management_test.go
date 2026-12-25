package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

type grantAlertJournal struct {
	mu         sync.Mutex
	rows       []l1.JournalChainRow
	inputs     []l1.JournalInput
	failAction string
	onAppend   func(l1.JournalInput)
	sequence   int
}

func (j *grantAlertJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if err := ctx.Err(); err != nil {
		return l1.JournalAck{}, err
	}
	j.mu.Lock()
	hook := j.onAppend
	j.mu.Unlock()
	if hook != nil && len(inputs) > 0 {
		hook(inputs[0])
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(inputs) != 1 {
		return l1.JournalAck{}, errors.New("unexpected batch")
	}
	input := inputs[0]
	if input.ActionType == j.failAction {
		return l1.JournalAck{}, errors.New("append failed")
	}
	j.sequence++
	head := fmt.Sprintf("%064x", j.sequence)
	previous := ""
	if len(j.rows) > 0 && j.rows[len(j.rows)-1].RowHash != nil {
		previous = *j.rows[len(j.rows)-1].RowHash
	}
	j.rows = append(j.rows, l1.JournalChainRow{
		ID: input.ID, TraceID: input.TraceID, Actor: input.Actor,
		ActionType: input.ActionType, Payload: string(input.Payload),
		PrevHash: &previous, RowHash: &head,
	})
	j.inputs = append(j.inputs, input)
	return l1.JournalAck{Rows: 1, HeadHash: head}, nil
}

func (j *grantAlertJournal) appendChainRow(t *testing.T, action, payload string) l1.JournalChainRow {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	j.sequence++
	head := fmt.Sprintf("%064x", j.sequence)
	previous := ""
	if len(j.rows) > 0 && j.rows[len(j.rows)-1].RowHash != nil {
		previous = *j.rows[len(j.rows)-1].RowHash
	}
	row := l1.JournalChainRow{
		Sequence: int64(len(j.rows) + 1), ID: fmt.Sprintf("chain-row-%d", j.sequence),
		TraceID: "chain-trace", Actor: "uid:42", ActionType: action, Payload: payload,
		PrevHash: &previous, RowHash: &head,
	}
	j.rows = append(j.rows, row)
	return row
}

func (j *grantAlertJournal) Append(
	context.Context, l1.JournalActivity, string,
) (l1.AuditReceipt, error) {
	return l1.AuditReceipt{}, errors.New("unexpected permit append")
}

func (j *grantAlertJournal) ChainRows(context.Context) ([]l1.JournalChainRow, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]l1.JournalChainRow(nil), j.rows...), nil
}

func (j *grantAlertJournal) setFail(action string) {
	j.mu.Lock()
	j.failAction = action
	j.mu.Unlock()
}

func (j *grantAlertJournal) lastInput(t *testing.T) l1.JournalInput {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(j.inputs) == 0 {
		t.Fatal("journal has no inputs")
	}
	return j.inputs[len(j.inputs)-1]
}

func (j *grantAlertJournal) countInputs(action string) int {
	j.mu.Lock()
	defer j.mu.Unlock()
	count := 0
	for _, input := range j.inputs {
		if input.ActionType == action {
			count++
		}
	}
	return count
}

type grantAlertFixture struct {
	broker  *Broker
	journal *grantAlertJournal
	now     time.Time
}

func newGrantAlertFixture(t *testing.T, journal *grantAlertJournal) *grantAlertFixture {
	t.Helper()
	if journal == nil {
		journal = &grantAlertJournal{}
	}
	policy, err := l1.LoadTrustedPolicy(SoloPortalPolicy(), "inst-grant", nil)
	if err != nil {
		t.Fatal(err)
	}
	f := &grantAlertFixture{journal: journal, now: time.Unix(100, 0).UTC()}
	var idsMu sync.Mutex
	ids := 0
	f.broker, err = New(Config{
		InstanceID: "inst-grant",
		Portals: []schemas.PortalPermissions{{
			Alias: "docs", TargetPath: "/private/target",
		}},
		Policy:         policy,
		Roots:          &portalRootProbe{},
		Git:            stubPortalGitResolver{},
		IntentVerifier: stubIntentVerifier{},
		Journal:        journal,
		Clock:          func() time.Time { return f.now },
		NewID: func() (string, error) {
			idsMu.Lock()
			defer idsMu.Unlock()
			ids++
			return fmt.Sprintf("id-%d", ids), nil
		},
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	return f
}

func TestGrantIssueRaisesAlert(t *testing.T) {
	f := newGrantAlertFixture(t, nil)
	if f.broker.GrantAlerts() != 0 {
		t.Fatalf("initial alerts = %d, want 0", f.broker.GrantAlerts())
	}
	first := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	if first.GrantID == "" || f.broker.GrantAlerts() != 1 {
		t.Fatalf("first grant = %+v, alerts = %d, want one alert", first, f.broker.GrantAlerts())
	}
	input := f.journal.lastInput(t)
	if input.ActionType != EventGrantIssued {
		t.Fatalf("last input action = %q, want %q", input.ActionType, EventGrantIssued)
	}
	rows, err := f.journal.ChainRows(t.Context())
	if err != nil || len(rows) == 0 || rows[len(rows)-1].RowHash == nil ||
		f.broker.grantAlertHead != *rows[len(rows)-1].RowHash {
		t.Fatalf("grant head = %q, rows = %+v, err = %v", f.broker.grantAlertHead, rows, err)
	}
	f.journal.setFail(EventGrantIssued)
	failed := f.broker.IssueGrant(t.Context(), 42, "docs", nil)
	if failed.Reason != ReasonAuditUnavailable || f.broker.GrantAlerts() != 1 ||
		len(f.broker.grants) != 1 {
		t.Fatalf("failed grant = %+v, alerts = %d, grants = %d",
			failed, f.broker.GrantAlerts(), len(f.broker.grants))
	}
	f.journal.setFail("")
	second := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	if second.GrantID == "" || f.broker.GrantAlerts() != 2 {
		t.Fatalf("second grant = %+v, alerts = %d, want two alerts", second, f.broker.GrantAlerts())
	}
}

//nolint:gocognit,gocyclo // Exercises ack ordering, failure and restart paths in one fixture.
func TestAcknowledgeJournalsBeforeReset(t *testing.T) {
	f := newGrantAlertFixture(t, nil)
	first := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	second := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	rows, err := f.journal.ChainRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	covered := *rows[len(rows)-1].RowHash
	ack := f.broker.AcknowledgeGrantAlerts(t.Context(), 42)
	if ack.Reason != "" || f.broker.GrantAlerts() != 0 {
		t.Fatalf("ack = %+v, alerts = %d, want success and zero", ack, f.broker.GrantAlerts())
	}
	input := f.journal.lastInput(t)
	if input.ActionType != EventGrantAlertAcknowledged {
		t.Fatalf("ack row action = %q", input.ActionType)
	}
	var payload grantAlertAckPayload
	if err := json.Unmarshal(input.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 2 || payload.Actor != "uid:42" || payload.CoveredHead != covered {
		t.Fatalf("ack payload = %+v, want count 2 actor uid:42 covered %q", payload, covered)
	}
	if first.GrantID == second.GrantID {
		t.Fatal("grant IDs must differ")
	}
	third := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	if f.broker.GrantAlerts() != 1 || third.GrantID == "" {
		t.Fatalf("grant after ack = %+v, alerts = %d, want one", third, f.broker.GrantAlerts())
	}
	ackRows := f.journal.countInputs(EventGrantAlertAcknowledged)
	f.journal.setFail(EventGrantAlertAcknowledged)
	failed := f.broker.AcknowledgeGrantAlerts(t.Context(), 42)
	if failed.Reason != ReasonAuditUnavailable || f.broker.GrantAlerts() != 1 ||
		f.journal.countInputs(EventGrantAlertAcknowledged) != ackRows {
		t.Fatalf("failed ack = %+v, alerts = %d, ack rows = %d",
			failed, f.broker.GrantAlerts(), f.journal.countInputs(EventGrantAlertAcknowledged))
	}
	f.journal.setFail("")
	restarted := newGrantAlertFixture(t, f.journal)
	if err := restarted.broker.RebuildGrantAlerts(t.Context()); err != nil ||
		restarted.broker.GrantAlerts() != 1 {
		t.Fatalf("restart after ack failure = (%d, %v), want 1", restarted.broker.GrantAlerts(), err)
	}
	ack = restarted.broker.AcknowledgeGrantAlerts(t.Context(), 42)
	if ack.Reason != "" || restarted.broker.GrantAlerts() != 0 {
		t.Fatalf("second ack = %+v, alerts = %d, want zero", ack, restarted.broker.GrantAlerts())
	}
}

func TestRebuildGrantAlertsRejectsMalformedAck(t *testing.T) {
	t.Parallel()
	nonHex := strings.Repeat("z", 64)
	unmatched := strings.Repeat("f", 64)
	cases := []struct{ name, payload string }{
		{"empty object", `{}`},
		{"negative count", `{"count":-1,"actor":"uid:42","covered_head":"$HEAD"}`},
		{"missing actor", `{"count":1,"covered_head":"$HEAD"}`},
		{"missing covered head", `{"count":1,"actor":"uid:42"}`},
		{"non-string covered head", `{"count":1,"actor":"uid:42","covered_head":123}`},
		{"short covered head", `{"count":1,"actor":"uid:42","covered_head":"abc"}`},
		{"non-hex covered head", `{"count":1,"actor":"uid:42","covered_head":"` + nonHex + `"}`},
		{"unmatched covered head", `{"count":1,"actor":"uid:42","covered_head":"` + unmatched + `"}`},
		{"unknown member", `{"count":1,"actor":"uid:42","covered_head":"$HEAD","extra":true}`},
		{"zero count after grant with empty head", `{"count":0,"actor":"uid:42"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertMalformedGrantAckRejected(t, tc.payload)
		})
	}
	t.Run("valid covered head resets", assertValidGrantAlertAckResets)
}

func assertMalformedGrantAckRejected(t *testing.T, template string) {
	t.Helper()
	f := newGrantAlertFixture(t, nil)
	mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	rows, err := f.journal.ChainRows(t.Context())
	if err != nil || len(rows) == 0 || rows[len(rows)-1].RowHash == nil {
		t.Fatalf("grant rows = %+v, err = %v", rows, err)
	}
	covered := *rows[len(rows)-1].RowHash
	payload := strings.ReplaceAll(template, "$HEAD", covered)
	f.journal.appendChainRow(t, EventGrantAlertAcknowledged, payload)
	if err = f.broker.RebuildGrantAlerts(t.Context()); err == nil {
		t.Fatalf("RebuildGrantAlerts accepted malformed ack payload")
	}
	if f.broker.GrantAlerts() != 1 {
		t.Fatalf("alerts after rejected ack = %d, want 1", f.broker.GrantAlerts())
	}
}

func assertValidGrantAlertAckResets(t *testing.T) {
	t.Helper()
	f := newGrantAlertFixture(t, nil)
	mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	rows, err := f.journal.ChainRows(t.Context())
	if err != nil || len(rows) == 0 || rows[len(rows)-1].RowHash == nil {
		t.Fatalf("grant rows = %+v, err = %v", rows, err)
	}
	covered := *rows[len(rows)-1].RowHash
	payload := `{"count":1,"actor":"uid:42","covered_head":"` + covered + `"}`
	f.journal.appendChainRow(t, EventGrantAlertAcknowledged, payload)
	if err = f.broker.RebuildGrantAlerts(t.Context()); err != nil {
		t.Fatalf("RebuildGrantAlerts valid ack: %v", err)
	}
	if f.broker.GrantAlerts() != 0 || f.broker.grantAlertHead != covered {
		t.Fatalf("valid ack state = alerts %d head %q, want 0 and %q",
			f.broker.GrantAlerts(), f.broker.grantAlertHead, covered)
	}
}

func TestRebuildGrantAlertsReplaysFromCoveredHead(t *testing.T) {
	t.Parallel()
	journal := &grantAlertJournal{}
	_ = newGrantAlertFixture(t, journal)
	first := journal.appendChainRow(t, EventGrantIssued, `{}`)
	_ = journal.appendChainRow(t, EventPortalDeactivated, `{}`)
	second := journal.appendChainRow(t, EventGrantIssued, `{}`)
	ackPayload := `{"count":1,"actor":"uid:42","covered_head":"` + *first.RowHash + `"}`
	journal.appendChainRow(t, EventGrantAlertAcknowledged, ackPayload)
	_ = journal.appendChainRow(t, EventPortalActivated, `{}`)

	restarted := newGrantAlertFixture(t, journal)
	if err := restarted.broker.RebuildGrantAlerts(t.Context()); err != nil {
		t.Fatalf("RebuildGrantAlerts: %v", err)
	}
	if restarted.broker.GrantAlerts() != 1 || restarted.broker.grantAlertHead != *second.RowHash {
		t.Fatalf("replayed state = alerts %d head %q, want 1 and %q",
			restarted.broker.GrantAlerts(), restarted.broker.grantAlertHead, *second.RowHash)
	}
	if ack := restarted.broker.AcknowledgeGrantAlerts(t.Context(), 42); ack.Reason != "" ||
		restarted.broker.GrantAlerts() != 0 {
		t.Fatalf("ack = %+v, alerts = %d; want success and zero", ack, restarted.broker.GrantAlerts())
	}

	afterAck := newGrantAlertFixture(t, journal)
	if err := afterAck.broker.RebuildGrantAlerts(t.Context()); err != nil {
		t.Fatalf("RebuildGrantAlerts after ack: %v", err)
	}
	if afterAck.broker.GrantAlerts() != 0 || afterAck.broker.grantAlertHead != *second.RowHash {
		t.Fatalf("replayed state after ack = alerts %d head %q, want 0 and %q",
			afterAck.broker.GrantAlerts(), afterAck.broker.grantAlertHead, *second.RowHash)
	}
	mustPortalReply(t, afterAck.broker.IssueGrant(t.Context(), 42, "docs", nil))
	rows, err := journal.ChainRows(t.Context())
	if err != nil || len(rows) == 0 || rows[len(rows)-1].RowHash == nil {
		t.Fatalf("rows = %+v, err = %v", rows, err)
	}
	thirdHead := *rows[len(rows)-1].RowHash
	afterRestart := newGrantAlertFixture(t, journal)
	if err = afterRestart.broker.RebuildGrantAlerts(t.Context()); err != nil {
		t.Fatalf("RebuildGrantAlerts after later grant: %v", err)
	}
	if afterRestart.broker.GrantAlerts() != 1 || afterRestart.broker.grantAlertHead != thirdHead {
		t.Fatalf("replayed state after later grant = alerts %d head %q, want 1 and %q",
			afterRestart.broker.GrantAlerts(), afterRestart.broker.grantAlertHead, thirdHead)
	}
}

func TestGrantConcurrentWithAckRemainsVisible(t *testing.T) {
	journal := &grantAlertJournal{}
	f := newGrantAlertFixture(t, journal)
	mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	ackStarted := make(chan struct{})
	releaseAck := make(chan struct{})
	var once sync.Once
	journal.mu.Lock()
	journal.onAppend = func(input l1.JournalInput) {
		if input.ActionType == EventGrantAlertAcknowledged {
			once.Do(func() { close(ackStarted) })
			<-releaseAck
		}
	}
	journal.mu.Unlock()

	ackDone := make(chan Reply, 1)
	go func() { ackDone <- f.broker.AcknowledgeGrantAlerts(t.Context(), 42) }()
	<-ackStarted
	grantStarted := make(chan struct{})
	grantDone := make(chan Reply, 1)
	go func() {
		close(grantStarted)
		grantDone <- f.broker.IssueGrant(t.Context(), 42, "docs", nil)
	}()
	<-grantStarted
	close(releaseAck)
	if ack := <-ackDone; ack.Reason != "" {
		t.Fatalf("ack = %+v", ack)
	}
	if grant := <-grantDone; grant.Reason != "" || grant.GrantID == "" {
		t.Fatalf("grant = %+v", grant)
	}
	if f.broker.GrantAlerts() != 1 {
		t.Fatalf("alerts after concurrent ack and later grant = %d, want 1", f.broker.GrantAlerts())
	}
	journal.mu.Lock()
	journal.onAppend = nil
	journal.mu.Unlock()

	journal.setFail(EventGrantAlertAcknowledged)
	if failed := f.broker.AcknowledgeGrantAlerts(t.Context(), 42); failed.Reason == "" ||
		f.broker.GrantAlerts() != 1 {
		t.Fatalf("failed ack = %+v, alerts = %d", failed, f.broker.GrantAlerts())
	}
	restarted := newGrantAlertFixture(t, journal)
	if err := restarted.broker.RebuildGrantAlerts(t.Context()); err != nil ||
		restarted.broker.GrantAlerts() != 1 {
		t.Fatalf("restart after concurrent ack = (%d, %v), want 1", restarted.broker.GrantAlerts(), err)
	}
}
