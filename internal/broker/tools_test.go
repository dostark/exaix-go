package broker

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func toolCall(t *testing.T, id, name, path string) l0.ProviderToolCall {
	t.Helper()
	raw, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	return l0.ProviderToolCall{ID: id, Name: name, Input: l0.ToolParams{{Key: "path", Value: raw}}}
}

func toolReadRequest(
	alias string, grant Reply, generation uint64, calls ...l0.ProviderToolCall,
) ReadToolsRequest {
	return ReadToolsRequest{
		TraceID: "trace-tools", Alias: alias, GrantID: grant.GrantID, Generation: generation,
		Limits: readtools.Limits{MaxResultBytes: 1024, GrepMaxResults: 10, CallDeadline: time.Second},
		Calls:  calls,
	}
}

func toolPortals() []schemas.PortalPermissions {
	return []schemas.PortalPermissions{
		{Alias: "docs", TargetPath: "/private/target"},
		{Alias: "other", TargetPath: "/private/target"},
	}
}

func assertReadToolDenied(
	t *testing.T, f *managementFixture, before int, results []l0.ToolCallResult, err error, want Reason,
) {
	t.Helper()
	if results != nil {
		t.Fatalf("results = %v, want nil", results)
	}
	var readErr *ReadError
	if !errors.As(err, &readErr) || readErr.Reason != want {
		t.Fatalf("error = %v, want ReadError %q", err, want)
	}
	if len(f.journal.inputs) != before+1 {
		t.Fatalf("journal rows = %d, want %d", len(f.journal.inputs), before+1)
	}
	row := f.journal.inputs[len(f.journal.inputs)-1]
	if row.ActionType != EventReadDenied || !strings.Contains(string(row.Payload), `"reason":"`+string(want)+`"`) {
		t.Fatalf("denial row = %s %s, want %s reason %q", row.ActionType, row.Payload, EventReadDenied, want)
	}
	if f.roots.reads != 0 || f.roots.listCalls != 0 || f.roots.toolHold != 0 || f.journal.permitCalls != 0 {
		t.Fatalf("refused round opened portal: reads=%d lists=%d holds=%d permits=%d",
			f.roots.reads, f.roots.listCalls, f.roots.toolHold, f.journal.permitCalls)
	}
}

func TestReadToolsRequireGrantAndFenceGeneration(t *testing.T) {
	t.Run("no grant", checkToolsNoGrant)
	t.Run("revoked grant", checkToolsRevokedGrant)
	t.Run("another alias", checkToolsAnotherAlias)
	t.Run("stale requested generation", checkToolsStaleRequestedGeneration)
	t.Run("advanced activation generation", checkToolsAdvancedGeneration)
	t.Run("generation fence under the lease journals failed row", checkToolsGenerationFence)
	t.Run("success journals the permit and completed rows", checkToolsSuccess)
}

func checkToolsNoGrant(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	before := len(f.journal.inputs)
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, ReadToolsRequest{
		TraceID: "trace-tools", Alias: "docs", GrantID: "grant-missing", Generation: 1,
		Calls: []l0.ProviderToolCall{toolCall(t, "c1", string(leaf.ToolReadFile), "guide.md")},
	})
	assertReadToolDenied(t, f, before, results, err, ReasonGrantNotFound)
}

func checkToolsRevokedGrant(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	mustPortalReply(t, f.broker.RevokeGrant(t.Context(), 42, grant.GrantID))
	before := len(f.journal.inputs)
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, grant.Generation,
		toolCall(t, "c1", string(leaf.ToolReadFile), "guide.md")))
	assertReadToolDenied(t, f, before, results, err, ReasonGrantRevoked)
}

func checkToolsAnotherAlias(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	before := len(f.journal.inputs)
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("other", grant, grant.Generation,
		toolCall(t, "c1", string(leaf.ToolReadFile), "guide.md")))
	assertReadToolDenied(t, f, before, results, err, ReasonGrantPortalMismatch)
}

func checkToolsStaleRequestedGeneration(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	before := len(f.journal.inputs)
	results, err := f.broker.ExecuteReadTools(t.Context(), 42,
		toolReadRequest("docs", grant, active.Generation+1,
			toolCall(t, "c1", string(leaf.ToolReadFile), "guide.md")))
	assertReadToolDenied(t, f, before, results, err, ReasonStaleGeneration)
}

func checkToolsAdvancedGeneration(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	before := len(f.journal.inputs)
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, grant.Generation,
		toolCall(t, "c1", string(leaf.ToolReadFile), "guide.md")))
	assertReadToolDenied(t, f, before, results, err, ReasonStaleGeneration)
}

func checkToolsGenerationFence(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	baseNewID := f.broker.cfg.NewID
	changed := false
	f.broker.cfg.NewID = func() (string, error) {
		id, err := baseNewID()
		if err == nil && !changed {
			changed = true
			f.broker.mu.Lock()
			f.broker.active["docs"] = active.Generation + 1
			f.broker.mu.Unlock()
		}
		return id, err
	}
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, grant.Generation,
		toolCall(t, "c1", string(leaf.ToolReadFile), "guide.md")))
	if results != nil {
		t.Fatalf("results = %v, want nil", results)
	}
	var readErr *ReadError
	if !errors.As(err, &readErr) || readErr.Reason != ReasonStaleGeneration {
		t.Fatalf("error = %v, want ReadError stale_generation", err)
	}
	if f.roots.reads != 0 || f.roots.toolHold != 0 || f.journal.permitCalls != 0 {
		t.Fatalf("stale lease opened portal: reads=%d holds=%d permits=%d",
			f.roots.reads, f.roots.toolHold, f.journal.permitCalls)
	}
	row := f.journal.inputs[len(f.journal.inputs)-1]
	if row.ActionType != EventBrokerPortalToolsFailed ||
		!strings.Contains(string(row.Payload), `"reason":"generation_changed"`) {
		t.Fatalf("failed row = %s %s, want generation_changed", row.ActionType, row.Payload)
	}
}

func checkToolsSuccess(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, toolPortals())
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	f.roots.entries = map[string][]PortalEntry{".": {{Name: "sub", IsDir: true}, {Name: "a.md"}}}
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, active.Generation,
		toolCall(t, "r1", string(leaf.ToolReadFile), "guide.md"),
		toolCall(t, "l1", string(leaf.ToolListDirectory), "."),
	))
	if err != nil || len(results) != 2 {
		t.Fatalf("results = %v, error = %v", results, err)
	}
	assertToolSuccess(t, results[0], "r1")
	assertToolSuccess(t, results[1], "l1")
	assertToolPermitRecorded(t, f, grant)
	completed := f.journal.inputs[len(f.journal.inputs)-1]
	if completed.ActionType != EventBrokerPortalToolsCompleted ||
		!strings.Contains(string(completed.Payload), `"calls":2`) ||
		!strings.Contains(string(completed.Payload), `"bytes":`) {
		t.Fatalf("completed row = %s %s", completed.ActionType, completed.Payload)
	}
}

func assertToolPermitRecorded(t *testing.T, f *managementFixture, grant Reply) {
	t.Helper()
	if f.journal.permitCalls != 1 || f.journal.permits != 1 || f.roots.toolHold != 1 ||
		f.roots.reads != 1 {
		t.Fatalf("permit calls=%d permits=%d holds=%d reads=%d",
			f.journal.permitCalls, f.journal.permits, f.roots.toolHold, f.roots.reads)
	}
	if len(f.journal.permitRecords) != 1 {
		t.Fatalf("permit records = %d, want 1", len(f.journal.permitRecords))
	}
	permit := f.journal.permitRecords[0]
	if permit.ActionType != EventBrokerPortalToolsAllowed ||
		!strings.Contains(permit.Payload, `"calls":2`) ||
		!strings.Contains(permit.Payload, `"alias":"docs"`) ||
		!strings.Contains(permit.Payload, `"generation":1`) ||
		!strings.Contains(permit.Payload, `"grant_id":"`+string(grant.GrantID)+`"`) {
		t.Fatalf("permit record = %s %s", permit.ActionType, permit.Payload)
	}
}

func assertToolSuccess(t *testing.T, result l0.ToolCallResult, id string) {
	t.Helper()
	if result.ID != id || !result.Success || result.Error != nil || len(result.Data) == 0 {
		t.Fatalf("result = %+v, want success for %s", result, id)
	}
}

func TestReadToolsWaitForPermitBeforeFirstOpen(t *testing.T) {
	t.Run("permit failure opens nothing", checkPermitFailure)
	t.Run("unacknowledged permit opens nothing", checkUnacknowledgedPermit)
	t.Run("revocation before the lease gives zero reads", checkRevocationBeforeLease)
	t.Run("revocation during the round waits for the lease", checkRevocationDuringRound)
}

func checkPermitFailure(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, nil)
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	before := len(f.journal.inputs)
	f.journal.permitErr = errors.New("permit unavailable")
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, active.Generation,
		toolCall(t, "r1", string(leaf.ToolReadFile), "guide.md")))
	var readErr *ReadError
	if results != nil || !errors.As(err, &readErr) || readErr.Reason != ReasonAuditUnavailable {
		t.Fatalf("results=%v error=%v, want nil and audit_unavailable", results, err)
	}
	if f.roots.reads != 0 || f.roots.listCalls != 0 || f.journal.permitCalls != 1 || f.journal.permits != 0 ||
		len(f.journal.inputs) != before {
		t.Fatalf("reads=%d lists=%d permitCalls=%d permits=%d rows=%d",
			f.roots.reads, f.roots.listCalls, f.journal.permitCalls, f.journal.permits, len(f.journal.inputs))
	}
}

func checkUnacknowledgedPermit(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, nil)
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	f.journal.badReceipt = true
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, active.Generation,
		toolCall(t, "r1", string(leaf.ToolReadFile), "guide.md")))
	var readErr *ReadError
	if results != nil || !errors.As(err, &readErr) || readErr.Reason != ReasonAuditUnavailable {
		t.Fatalf("results=%v error=%v, want nil and audit_unavailable", results, err)
	}
	if f.roots.reads != 0 || f.roots.listCalls != 0 {
		t.Fatalf("unacknowledged permit opened portal: reads=%d lists=%d", f.roots.reads, f.roots.listCalls)
	}
}

func checkRevocationBeforeLease(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, nil)
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	baseNewID := f.broker.cfg.NewID
	triggered := false
	f.broker.cfg.NewID = func() (string, error) {
		id, err := baseNewID()
		if err == nil && !triggered {
			triggered = true
			f.broker.cfg.NewID = baseNewID
			mustPortalReply(t, f.broker.RevokeGrant(t.Context(), 42, grant.GrantID))
		}
		return id, err
	}
	before := len(f.journal.inputs)
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, active.Generation,
		toolCall(t, "r1", string(leaf.ToolReadFile), "guide.md")))
	if results != nil {
		t.Fatalf("results = %v, want nil", results)
	}
	var readErr *ReadError
	if !errors.As(err, &readErr) || readErr.Reason != ReasonGrantRevoked {
		t.Fatalf("error = %v, want grant_revoked", err)
	}
	if f.roots.reads != 0 || f.roots.toolHold != 0 || f.journal.permitCalls != 0 {
		t.Fatalf("revoked round opened portal: reads=%d holds=%d permits=%d",
			f.roots.reads, f.roots.toolHold, f.journal.permitCalls)
	}
	last := f.journal.inputs[len(f.journal.inputs)-1]
	if last.ActionType != EventReadDenied || !strings.Contains(string(last.Payload), `"reason":"grant_revoked"`) {
		t.Fatalf("last row = %s %s, want read.denied grant_revoked", last.ActionType, last.Payload)
	}
	if len(f.journal.inputs) <= before {
		t.Fatal("revocation did not journal a row")
	}
}

func checkRevocationDuringRound(t *testing.T) {
	t.Helper()
	f := newManagementFixture(t, nil)
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	inRead, releaseRead := make(chan struct{}), make(chan struct{})
	f.roots.toolRead = func(ctx context.Context, _ string, _ int) ([]byte, error) {
		close(inRead)
		<-releaseRead
		return []byte("content"), ctx.Err()
	}
	readDone := make(chan error, 1)
	go func() {
		_, readErr := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, active.Generation,
			toolCall(t, "r1", string(leaf.ToolReadFile), "guide.md")))
		readDone <- readErr
	}()
	<-inRead
	changeBegan := make(chan struct{})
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
	idMu.Lock()
	watchChange = true
	idMu.Unlock()
	revokeDone := make(chan Reply, 1)
	go func() { revokeDone <- f.broker.RevokeGrant(t.Context(), 42, grant.GrantID) }()
	<-changeBegan
	select {
	case got := <-revokeDone:
		t.Fatalf("revocation completed during the round: %+v", got)
	default:
	}
	close(releaseRead)
	if readErr := <-readDone; readErr != nil {
		t.Fatalf("in-flight round error = %v", readErr)
	}
	mustPortalReply(t, <-revokeDone)
	assertRevokedNextRound(t, f, grant, active.Generation)
}

func assertRevokedNextRound(t *testing.T, f *managementFixture, grant Reply, generation uint64) {
	t.Helper()
	reads := f.roots.reads
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, generation,
		toolCall(t, "r2", string(leaf.ToolReadFile), "guide.md")))
	if results != nil || err == nil || f.roots.reads != reads {
		t.Fatalf("after revocation: results=%v error=%v reads=%d want unchanged", results, err, reads)
	}
}

func TestReadToolsWithholdResultsWhenCompletionRowFails(t *testing.T) {
	t.Run("append failure", func(t *testing.T) {
		checkWithheldCompletion(t, EventBrokerPortalToolsCompleted, "")
	})
	t.Run("missing ack row", func(t *testing.T) {
		checkWithheldCompletion(t, "", EventBrokerPortalToolsCompleted)
	})
}

func checkWithheldCompletion(t *testing.T, failAction, noAckAction string) {
	t.Helper()
	f := newManagementFixture(t, nil)
	active := mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	grant := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	f.journal.txFail, f.journal.txNoAck = failAction, noAckAction
	results, err := f.broker.ExecuteReadTools(t.Context(), 42, toolReadRequest("docs", grant, active.Generation,
		toolCall(t, "r1", string(leaf.ToolReadFile), "guide.md")))
	var readErr *ReadError
	if results != nil || !errors.As(err, &readErr) || readErr.Reason != ReasonAuditUnavailable {
		t.Fatalf("results=%v error=%v, want nil and audit_unavailable", results, err)
	}
	if f.roots.reads != 1 {
		t.Fatalf("reads = %d, want one read before the completion append", f.roots.reads)
	}
	for _, input := range f.journal.inputs {
		if input.ActionType == EventBrokerPortalToolsCompleted ||
			input.ActionType == EventBrokerPortalToolsFailed {
			t.Fatalf("unexpected outcome row after completion failure: %s", input.ActionType)
		}
	}
}
