package daemon_test

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func effectTestManifest(format l0.GitObjectFormat, entries ...l0.TreeEntry) l0.TreeManifest {
	sorted := append([]l0.TreeEntry(nil), entries...)
	for index := range sorted {
		for next := index + 1; next < len(sorted); next++ {
			if sorted[next].Path < sorted[index].Path {
				sorted[index], sorted[next] = sorted[next], sorted[index]
			}
		}
	}
	return l0.TreeManifest{ObjectFormat: format, Entries: sorted}
}

func testHexOID(format l0.GitObjectFormat, nibble byte) l0.GitOID {
	length := 40
	if format == l0.GitObjectFormatSHA256 {
		length = 64
	}
	return l0.GitOID(strings.Repeat(string([]byte{nibble}), length))
}

type effectFixtureIntent struct {
	intent   schemas.EffectIntent
	raw      []byte
	digest   leaf.Digest
	effectID leaf.EffectID
}

//nolint:revive,unparam // Test helper keeps explicit scenario inputs.
func makeEffectIntent(
	t *testing.T, runID leaf.RunID, step, round int, grant schemas.ApprovalGrant,
	format l0.GitObjectFormat, baseCommit, candidateTree, expectedOld l0.GitOID,
	pinned string,
) effectFixtureIntent {
	t.Helper()
	effectID, err := l1.EffectID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	operationID, err := l1.OperationID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	treeDigest, err := l0.GitTreeDigest(format, candidateTree)
	if err != nil {
		t.Fatal(err)
	}
	idempotencyKey, err := l0.DeriveIdempotencyKey(
		runID, operationID, leaf.EffectKindRefUpdate, treeDigest,
	)
	if err != nil {
		t.Fatal(err)
	}
	intent := schemas.EffectIntent{
		EffectID: effectID, RunID: runID, OperationID: operationID,
		IdempotencyKey: idempotencyKey, Kind: leaf.EffectKindRefUpdate,
		Preconditions: []schemas.EffectPrecondition{
			{Name: "base_commit", Value: string(baseCommit)},
			{Name: "candidate_tree_oid", Value: string(candidateTree)},
			{Name: "expected_old_ref", Value: string(expectedOld)},
			{Name: "plan_digest", Value: string(grant.PlanDigest)},
			{Name: "portal_generation", Value: strconv.FormatUint(grant.PortalGeneration, 10)},
			{Name: "repository_id", Value: string(grant.RepositoryID)},
			{Name: "target_ref", Value: "refs/heads/factory/" + string(runID)},
		},
		PinnedCommitDate: schemas.Set(pinned),
	}
	raw, err := schemas.EncodeEffectIntent(intent)
	if err != nil {
		t.Fatal(err)
	}
	return effectFixtureIntent{
		intent: intent, raw: raw, digest: daemon.PlanReplyDigest(raw), effectID: effectID,
	}
}

func publishEffectSlotForTest(t *testing.T, f *planFixture, effectID leaf.EffectID, raw []byte) {
	t.Helper()
	f.publish(l1.RunSlotEffect, string(effectID), raw)
}

func popLastFactoryEvent(t *testing.T, f *planFixture) {
	t.Helper()
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	if len(f.journal.events) == 0 {
		t.Fatal("no factory event to remove")
	}
	f.journal.events = f.journal.events[:len(f.journal.events)-1]
	if len(f.journal.envelopes) > 0 {
		f.journal.envelopes = f.journal.envelopes[:len(f.journal.envelopes)-1]
	}
}

func appendFactoryEventForTest(t *testing.T, f *planFixture, event schemas.FactoryEvent) {
	t.Helper()
	id, err := f.newID()
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.journal.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents(planRunIDValue, []l1.FactoryJournalEntry{{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: planRunIDValue, Actor: "system", Timestamp: planClockValue(),
			},
			Event: event,
		}})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func appendEffectIntentAndStatusForTest(
	t *testing.T, f *planFixture, fixture effectFixtureIntent, status leaf.EffectStatus,
) {
	t.Helper()
	appendFactoryEventForTest(t, f, schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectIntended,
		RecordID: string(fixture.effectID), ContentDigest: fixture.digest,
	})
	switch status {
	case leaf.EffectStatusIntended:
	case leaf.EffectStatusOutcomeUnknown:
		appendFactoryEventForTest(t, f, schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectOutcomeUnknown,
			RecordID: string(fixture.effectID), ContentDigest: fixture.digest,
		})
	case leaf.EffectStatusSucceeded:
		appendFactoryEventForTest(t, f, schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectFinished,
			RecordID: string(fixture.effectID), ContentDigest: fixture.digest,
			EffectStatus:   schemas.Set(leaf.EffectStatusSucceeded),
			ObservedResult: schemas.Set("commit-recorded"),
		})
	case leaf.EffectStatusFailed:
		appendFactoryEventForTest(t, f, schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectFinished,
			RecordID: string(fixture.effectID), ContentDigest: fixture.digest,
			EffectStatus:   schemas.Set(leaf.EffectStatusFailed),
			ObservedResult: schemas.Set("failed"),
		})
	}
}

func outcomeForEffectTest(
	t *testing.T, _ *executorFixture, base, candidate l0.TreeManifest,
	workspace *fakeWorkspace, round int, baseCommit l0.GitOID,
) daemon.StepOutcome {
	t.Helper()
	attemptID := "aaaaaaaa-0000-4000-8000-000000000001"
	if workspace == nil {
		workspace = &fakeWorkspace{
			identity:     daemon.AttemptIdentity{AttemptID: attemptID, Task: daemon.AttemptTaskExecuteStep},
			resultDigest: execResultHex, keptDir: "/tmp/exaix-held-" + attemptID,
		}
	}
	if workspace.identity.AttemptID == "" {
		workspace.identity.AttemptID = attemptID
	}
	proof, err := attempt.NewRemovalProof(
		attempt.AttemptOutcome{CleanedUp: true}, workspace.identity.AttemptID,
	)
	if err != nil {
		t.Fatal(err)
	}
	return daemon.StepOutcome{
		Base: l0.BaseExport{
			Commit: baseCommit, ObjectFormat: base.ObjectFormat, Manifest: base,
		},
		Candidate: candidate, Round: round, AttemptID: attemptID,
		Workspace: workspace, Proof: proof,
		Result: attempt.StepResult{SchemaVersion: 1, Outcome: "completed"},
	}
}

type staticApprovalReader struct {
	state l1.PlanApprovalState
	found bool
	err   error
}

func (r *staticApprovalReader) PlanApprovalByRun(
	context.Context, leaf.RunID,
) (l1.PlanApprovalState, bool, error) {
	return r.state, r.found, r.err
}

func (r *staticApprovalReader) PlanApprovalByRequestID(
	context.Context, string,
) (l1.PlanApprovalState, bool, error) {
	return r.state, r.found, r.err
}

func (*staticApprovalReader) PlanDecisionByRequestID(
	context.Context, string,
) (l1.PlanDecision, bool, error) {
	return l1.PlanDecision{}, false, nil
}

func (*staticApprovalReader) PlanRevisions(
	context.Context, leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	return nil, nil
}

type trackingEffectLease struct {
	inside *bool
	calls  int
	err    error
}

func (l *trackingEffectLease) Hold(_ context.Context, fn func() error) error {
	l.calls++
	if l.err != nil {
		return l.err
	}
	if l.inside != nil {
		*l.inside = true
		defer func() { *l.inside = false }()
	}
	return fn()
}

type reconcileTestState struct {
	fixture       *executorFixture
	candidate     l0.TreeManifest
	candidateTree l0.GitOID
	intent        effectFixtureIntent
	baseCommit    l0.GitOID
	expectedOld   l0.GitOID
	previous      l0.GitOID
}

func hexLengthForFormat(format l0.GitObjectFormat) int {
	if format == l0.GitObjectFormatSHA256 {
		return 64
	}
	return 40
}

func newReconcileTestState(
	t *testing.T, status leaf.EffectStatus, round int,
) *reconcileTestState {
	t.Helper()
	return newReconcileStepState(t, status, 1, round)
}

func newReconcileStepState(
	t *testing.T, status leaf.EffectStatus, step, round int,
) *reconcileTestState {
	t.Helper()
	f := newExecutorFixture(t)
	format := f.opts.format
	hexLen := hexLengthForFormat(format)
	candidate := effectTestManifest(format,
		scopeTreeFileEntry(t, format, "src/a.txt", 0o100644, "hello"))
	candidateTree, err := l0.TreeObjectOID(candidate)
	if err != nil {
		t.Fatal(err)
	}
	var baseCommit, expectedOld, previous l0.GitOID
	if step == 1 && round == 1 {
		baseCommit = f.opts.resolved
		expectedOld = l0.ZeroGitOID(format)
	} else {
		previous = l0.GitOID(strings.Repeat("2", hexLen))
		baseCommit = previous
		expectedOld = previous
	}
	intent := makeEffectIntent(
		t, planRunIDValue, step, round, f.grant, format, baseCommit, candidateTree,
		expectedOld, "2026-03-04T05:06:07Z",
	)
	publishEffectSlotForTest(t, f.f, intent.effectID, intent.raw)
	appendEffectIntentAndStatusForTest(t, f.f, intent, status)
	progress := l1.StepProgress{
		PendingStep: step, PendingRound: round,
		EffectIntent: &intent.intent, EffectStatus: status,
	}
	switch {
	case round > 1:
		progress.Committed, progress.Round = step, round
	case step > 1:
		progress.Committed, progress.Round = step-1, 1
	}
	if progress.Committed > 0 {
		progress.Head = string(previous)
		progress.Tree = strings.Repeat("3", hexLen)
	}
	f.prog.progress = progress
	return &reconcileTestState{
		fixture: f, candidate: candidate, candidateTree: candidateTree,
		intent: intent, baseCommit: baseCommit, expectedOld: expectedOld, previous: previous,
	}
}

func completedCommitBroker(
	t *testing.T, commit, tree l0.GitOID,
) func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
	t.Helper()
	return func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		return broker.CommitResult{Commit: commit, TreeOID: tree}, nil
	}
}

func candidateForAction(t *testing.T, format l0.GitObjectFormat, content string) l0.TreeManifest {
	t.Helper()
	return effectTestManifest(format,
		scopeTreeFileEntry(t, format, "src/a.txt", 0o100644, content))
}

func emptyBase(format l0.GitObjectFormat) l0.TreeManifest {
	return l0.TreeManifest{ObjectFormat: format}
}

func workspaceForEffectTest(attemptID string) *fakeWorkspace {
	return &fakeWorkspace{
		identity: daemon.AttemptIdentity{
			AttemptID: attemptID, Task: daemon.AttemptTaskExecuteStep,
		},
		resultDigest: execResultHex,
		keptDir:      "/tmp/exaix-held-" + attemptID,
	}
}

func removalProofForTest(t *testing.T, attemptID string) attempt.RemovalProof {
	t.Helper()
	proof, err := attempt.NewRemovalProof(
		attempt.AttemptOutcome{CleanedUp: true}, attemptID,
	)
	if err != nil {
		t.Fatal(err)
	}
	return proof
}
