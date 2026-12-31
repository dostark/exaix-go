package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planRunIDValue   = "11111111-2222-4333-8444-555555555555"
	planRequestID    = "request-11111111"
	planReplayID     = "approve-request-1"
	planOwnerUID     = uint32(1000)
	planSubject      = "uid:1000"
	planAlias        = "app"
	planBaseSHA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	planApprovedAt   = "2026-03-04T05:06:07.891Z"
	planGeneration   = uint64(7)
	planConfigGen    = "config-generation-1"
	planGrantUUIDFmt = "00000000-0000-4000-8000-%012d"
)

func planClockValue() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 891234567, time.UTC) }

// kindedError is a store failure that names its read category, as the platform errors do.
type kindedError struct{ kind string }

func (e kindedError) Error() string { return "run store: " + e.kind }

func (e kindedError) ReadKind() string { return e.kind }

// planRunStore keeps the contract of the platform run root: listed names are the sorted direct children.
type planRunStore struct {
	mu         sync.Mutex
	files      map[string][]byte
	ops        []string
	failRead   func(name string) error
	failWrite  func(name string) error
	failRemove func(name string) error
	failList   error
}

func newPlanRunStore() *planRunStore { return &planRunStore{files: map[string][]byte{}} }

func (s *planRunStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = append(s.ops, "read "+name)
	if s.failRead != nil {
		if err := s.failRead(name); err != nil {
			return nil, err
		}
	}
	data, ok := s.files[name]
	if !ok {
		return nil, kindedError{kind: "missing"}
	}
	return slices.Clone(data), nil
}

func (s *planRunStore) ListRunFiles(_ context.Context, dir string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = append(s.ops, "list "+dir)
	if s.failList != nil {
		return nil, s.failList
	}
	names := []string{}
	for name := range s.files {
		rest, ok := strings.CutPrefix(name, dir+"/")
		if ok && !strings.Contains(rest, "/") {
			names = append(names, rest)
		}
	}
	if len(names) == 0 {
		return nil, kindedError{kind: "missing"}
	}
	slices.Sort(names)
	return names, nil
}

func (s *planRunStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = append(s.ops, "write "+name)
	if s.failWrite != nil {
		if err := s.failWrite(name); err != nil {
			return err
		}
	}
	s.files[name] = slices.Clone(data)
	return nil
}

func (s *planRunStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *planRunStore) RemoveRunFile(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = append(s.ops, "remove "+name)
	if s.failRemove != nil {
		if err := s.failRemove(name); err != nil {
			return err
		}
	}
	if _, ok := s.files[name]; !ok {
		return kindedError{kind: "missing"}
	}
	delete(s.files, name)
	return nil
}

func (s *planRunStore) operations() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.ops)
}

func (s *planRunStore) resetOperations() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ops = nil
}

func (s *planRunStore) names(prefix string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := []string{}
	for name := range s.files {
		if item, ok := strings.CutPrefix(name, prefix); ok {
			names = append(names, item)
		}
	}
	slices.Sort(names)
	return names
}

// planJournal keeps the contract of the journal store: rows pass the real encoders, readers use the strict
// decoders, and one write transaction commits all of its rows or none.
type planJournal struct {
	mu         sync.Mutex
	rows       []l1.JournalInput
	events     []schemas.FactoryEvent
	envelopes  []l1.JournalEnvelope
	reads      []string
	appended   []string
	txCount    int
	beforeTx   func()
	onRead     func(name string)
	failAppend string
	failCommit error
	failReads  map[string]error
}

func (j *planJournal) read(name string) error {
	j.reads = append(j.reads, name)
	if j.onRead != nil {
		j.onRead(name)
	}
	return j.failReads[name]
}

func (j *planJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if err := ctx.Err(); err != nil {
		return l1.JournalAck{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.check(inputs); err != nil {
		return l1.JournalAck{}, err
	}
	j.rows = append(j.rows, inputs...)
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (j *planJournal) check(inputs []l1.JournalInput) error {
	for _, input := range inputs {
		if j.failAppend == input.ActionType {
			return fmt.Errorf("append %s refused", input.ActionType)
		}
		if _, err := l1.EncodeJournalRecord(input, ""); err != nil {
			return err
		}
	}
	return nil
}

func (j *planJournal) WithWriteTx(ctx context.Context, fn func(l1.JournalTx) error) (l1.JournalAck, error) {
	if hook := j.takeHook(); hook != nil {
		hook()
	}
	if err := ctx.Err(); err != nil {
		return l1.JournalAck{}, err
	}
	tx := &planTx{journal: j}
	if err := fn(tx); err != nil {
		return l1.JournalAck{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.txCount++
	if j.failCommit != nil {
		return l1.JournalAck{}, j.failCommit
	}
	firstSequence := int64(len(j.rows)+len(j.events)) + 1
	rows := len(tx.rows) + len(tx.events)
	lastRowID := ""
	if len(tx.ids) > 0 {
		lastRowID = tx.ids[len(tx.ids)-1]
	}
	j.rows = append(j.rows, tx.rows...)
	j.events = append(j.events, tx.events...)
	j.envelopes = append(j.envelopes, tx.envelopes...)
	j.appended = append(j.appended, tx.order...)
	var ack l1.JournalAck
	if rows > 0 {
		ack = l1.JournalAck{
			Rows: rows, FirstSequence: firstSequence,
			LastSequence: firstSequence + int64(rows) - 1,
			LastRowID:    lastRowID, HeadHash: strings.Repeat("c", 64),
		}
	}
	return ack, nil
}

func (j *planJournal) takeHook() func() {
	j.mu.Lock()
	defer j.mu.Unlock()
	hook := j.beforeTx
	j.beforeTx = nil
	return hook
}

func (j *planJournal) RunEvents(_ context.Context, _ leaf.RunID) ([]schemas.FactoryEvent, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("events"); err != nil {
		return nil, err
	}
	return slices.Clone(j.events), nil
}

func decodeIngressAdmissionRows(
	rows []l1.JournalInput, runID leaf.RunID,
) (l1.IngressAdmissionState, bool, error) {
	for _, row := range slices.Backward(rows) {
		if row.ActionType != daemon.EventFactoryIngressAdmitted || row.TraceID != string(runID) {
			continue
		}
		state, err := l1.DecodeIngressAdmissionState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return l1.IngressAdmissionState{}, false, err
		}
		if state.RunID != runID {
			return l1.IngressAdmissionState{}, false, l1.ErrJournalRowMismatch
		}
		if row.Target != nil {
			state.RequestFile = *row.Target
		}
		return state, true, nil
	}
	return l1.IngressAdmissionState{}, false, nil
}

func (j *planJournal) IngressAdmissionByRun(
	_ context.Context, runID leaf.RunID,
) (l1.IngressAdmissionState, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("ingress_admission_by_run"); err != nil {
		return l1.IngressAdmissionState{}, false, err
	}
	return decodeIngressAdmissionRows(j.rows, runID)
}

func (j *planJournal) PlanApprovalByRun(
	_ context.Context, runID leaf.RunID,
) (l1.PlanApprovalState, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("approval_by_run"); err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	return findApproval(j.rows, func(s l1.PlanApprovalState) bool { return s.RunID == runID })
}

func (j *planJournal) PlanApprovalByRequestID(
	_ context.Context, requestID string,
) (l1.PlanApprovalState, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("approval_by_request"); err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	return findApproval(j.rows, func(s l1.PlanApprovalState) bool { return s.ReplayRequestID == requestID })
}

func (j *planJournal) PlanDecisionByRequestID(
	_ context.Context, requestID string,
) (l1.PlanDecision, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("plan_decision_by_request"); err != nil {
		return l1.PlanDecision{}, false, err
	}
	return findDecision(j.rows, requestID)
}

func (j *planJournal) PlanRevisions(
	_ context.Context, runID leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("plan_revisions"); err != nil {
		return nil, err
	}
	return findRevisions(j.rows, runID)
}

func (j *planJournal) PortalSubmissionByTrace(
	_ context.Context, trace string,
) (l1.PortalSubmissionState, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("submission"); err != nil {
		return l1.PortalSubmissionState{}, false, err
	}
	return findSubmission(j.rows, trace)
}

func findDecision(rows []l1.JournalInput, requestID string) (l1.PlanDecision, bool, error) {
	for _, row := range slices.Backward(rows) {
		decision, err := decodeDecisionRow(row)
		if err != nil {
			return l1.PlanDecision{}, false, err
		}
		if decision.Action == "" {
			continue
		}
		if decisionReplayRequestID(decision) == requestID {
			return decision, true, nil
		}
	}
	return l1.PlanDecision{}, false, nil
}

func decodeDecisionRow(row l1.JournalInput) (l1.PlanDecision, error) {
	decision := l1.PlanDecision{Action: row.ActionType}
	var err error
	switch row.ActionType {
	case daemon.EventPlanApproved:
		decision.Approval, err = l1.DecodePlanApprovalState(row.Payload, schemas.DefaultLimits())
	case daemon.EventPlanRejected:
		decision.Rejected, err = l1.DecodePlanRejectedState(row.Payload, schemas.DefaultLimits())
	case daemon.EventPlanRevised:
		decision.Revised, err = l1.DecodePlanRevisedState(row.Payload, schemas.DefaultLimits())
	default:
		decision.Action = ""
		return decision, nil
	}
	return decision, err
}

func decisionReplayRequestID(decision l1.PlanDecision) string {
	switch decision.Action {
	case daemon.EventPlanApproved:
		return decision.Approval.ReplayRequestID
	case daemon.EventPlanRejected:
		return decision.Rejected.ReplayRequestID
	case daemon.EventPlanRevised:
		return decision.Revised.ReplayRequestID
	default:
		return ""
	}
}

func findRevisions(rows []l1.JournalInput, runID leaf.RunID) ([]l1.PlanRevisionState, error) {
	found := []l1.PlanRevisionState{}
	for _, row := range rows {
		if row.ActionType != daemon.EventPlanParsed && row.ActionType != daemon.EventPlanCreated {
			continue
		}
		if row.TraceID != string(runID) {
			continue
		}
		state, err := l1.DecodePlanRevisionState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return nil, err
		}
		if state.RunID != runID {
			return nil, l1.ErrJournalRowMismatch
		}
		found = append(found, state)
	}
	return found, nil
}

func findApproval(
	rows []l1.JournalInput, match func(l1.PlanApprovalState) bool,
) (l1.PlanApprovalState, bool, error) {
	for _, row := range slices.Backward(rows) {
		if row.ActionType != daemon.EventPlanApproved {
			continue
		}
		state, err := l1.DecodePlanApprovalState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return l1.PlanApprovalState{}, false, err
		}
		if match(state) {
			return state, true, nil
		}
	}
	return l1.PlanApprovalState{}, false, nil
}

func findSubmission(rows []l1.JournalInput, trace string) (l1.PortalSubmissionState, bool, error) {
	for _, row := range slices.Backward(rows) {
		if row.ActionType != daemon.EventRequestPortalBound || row.TraceID != trace {
			continue
		}
		state, err := l1.DecodePortalSubmissionState(row.Payload, schemas.DefaultLimits())
		return state, err == nil, err
	}
	return l1.PortalSubmissionState{}, false, nil
}

func (j *planJournal) RunTreeReverifiedByRequestID(
	_ context.Context, requestID string,
) (l1.RunTreeReverifiedState, bool, error) {
	history, err := j.RunTreeReverifiedHistoryByRequestID(requestID)
	if err != nil || len(history) == 0 {
		return l1.RunTreeReverifiedState{}, false, err
	}
	return history[len(history)-1], true, nil
}

func (j *planJournal) RunTreeReverifiedHistoryByRequestID(
	requestID string,
) ([]l1.RunTreeReverifiedState, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("run_tree_reverified"); err != nil {
		return nil, err
	}
	matched := make([]l1.RunTreeReverifiedState, 0)
	for _, row := range j.rows {
		if row.ActionType != daemon.EventRunTreeReverified {
			continue
		}
		state, err := l1.DecodeRunTreeReverifiedState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return nil, err
		}
		if state.RequestID == requestID {
			matched = append(matched, state)
		}
	}
	return matched, nil
}

func (j *planJournal) RunTreeReverifiedByRun(
	ctx context.Context, runID leaf.RunID,
) (l1.RunTreeReverifiedState, bool, error) {
	history, err := j.RunTreeReverifiedHistoryByRun(ctx, runID)
	if err != nil || len(history) == 0 {
		return l1.RunTreeReverifiedState{}, false, err
	}
	return history[len(history)-1], true, nil
}

func (j *planJournal) RunTreeReverifiedHistoryByRun(
	_ context.Context, runID leaf.RunID,
) ([]l1.RunTreeReverifiedState, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if err := j.read("run_tree_reverified"); err != nil {
		return nil, err
	}
	matched := make([]l1.RunTreeReverifiedState, 0)
	for _, row := range j.rows {
		if row.ActionType != daemon.EventRunTreeReverified {
			continue
		}
		state, err := l1.DecodeRunTreeReverifiedState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return nil, err
		}
		if state.RunID == runID {
			matched = append(matched, state)
		}
	}
	return matched, nil
}

func (j *planJournal) rowsOf(action string) []l1.JournalInput {
	j.mu.Lock()
	defer j.mu.Unlock()
	found := []l1.JournalInput{}
	for _, row := range j.rows {
		if row.ActionType == action {
			found = append(found, row)
		}
	}
	return found
}

func (j *planJournal) removeRows(action string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.rows = slices.DeleteFunc(j.rows, func(row l1.JournalInput) bool { return row.ActionType == action })
}

func (j *planJournal) eventsOf(eventType schemas.FactoryEventType) []schemas.FactoryEvent {
	j.mu.Lock()
	defer j.mu.Unlock()
	found := []schemas.FactoryEvent{}
	for _, event := range j.events {
		if event.Type == eventType {
			found = append(found, event)
		}
	}
	return found
}

func (j *planJournal) readNames() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return slices.Clone(j.reads)
}

func (j *planJournal) resetReads() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.reads = nil
}

// planTx is one pending write transaction of planJournal.
type planTx struct {
	journal   *planJournal
	rows      []l1.JournalInput
	events    []schemas.FactoryEvent
	envelopes []l1.JournalEnvelope
	order     []string
	ids       []string
}

func (tx *planTx) pendingRows() []l1.JournalInput {
	return append(slices.Clone(tx.journal.rows), tx.rows...)
}

func (tx *planTx) RunEvents(leaf.RunID) ([]schemas.FactoryEvent, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_events"); err != nil {
		return nil, err
	}
	return append(slices.Clone(tx.journal.events), tx.events...), nil
}

func (tx *planTx) PlanApprovalByRequestID(requestID string) (l1.PlanApprovalState, bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_approval_by_request"); err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	return findApproval(tx.pendingRows(), func(s l1.PlanApprovalState) bool { return s.ReplayRequestID == requestID })
}

func (tx *planTx) PlanApprovalByRun(runID leaf.RunID) (l1.PlanApprovalState, bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_approval_by_run"); err != nil {
		return l1.PlanApprovalState{}, false, err
	}
	return findApproval(tx.pendingRows(), func(s l1.PlanApprovalState) bool { return s.RunID == runID })
}

func (tx *planTx) PlanDecisionByRequestID(requestID string) (l1.PlanDecision, bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_plan_decision_by_request"); err != nil {
		return l1.PlanDecision{}, false, err
	}
	return findDecision(tx.pendingRows(), requestID)
}

func (tx *planTx) PlanRevisions(runID leaf.RunID) ([]l1.PlanRevisionState, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_plan_revisions"); err != nil {
		return nil, err
	}
	return findRevisions(tx.pendingRows(), runID)
}

func (tx *planTx) PortalSubmissionByTrace(trace string) (l1.PortalSubmissionState, bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_submission"); err != nil {
		return l1.PortalSubmissionState{}, false, err
	}
	return findSubmission(tx.pendingRows(), trace)
}

func (tx *planTx) RunTreeReverifiedByRequestID(
	requestID string,
) (l1.RunTreeReverifiedState, bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_run_tree_reverified"); err != nil {
		return l1.RunTreeReverifiedState{}, false, err
	}
	for _, row := range slices.Backward(tx.pendingRows()) {
		if row.ActionType != daemon.EventRunTreeReverified {
			continue
		}
		state, err := l1.DecodeRunTreeReverifiedState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return l1.RunTreeReverifiedState{}, false, err
		}
		if state.RequestID == requestID {
			return state, true, nil
		}
	}
	return l1.RunTreeReverifiedState{}, false, nil
}

func (tx *planTx) RunTreeReverifiedHistoryByRun(
	runID leaf.RunID,
) ([]l1.RunTreeReverifiedState, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.read("tx_run_tree_reverified_history"); err != nil {
		return nil, err
	}
	matched := make([]l1.RunTreeReverifiedState, 0)
	for _, row := range tx.pendingRows() {
		if row.ActionType != daemon.EventRunTreeReverified {
			continue
		}
		state, err := l1.DecodeRunTreeReverifiedState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			return nil, err
		}
		if state.RunID == runID {
			matched = append(matched, state)
		}
	}
	return matched, nil
}

func (tx *planTx) IngressAdmitted(string) (bool, error) { return false, nil }

func (tx *planTx) RequestClarification(leaf.RequestID, leaf.RunID) (l1.RequestClarificationState, error) {
	return l1.RequestClarificationState{}, nil
}

func (tx *planTx) AppendInputs(inputs []l1.JournalInput) error {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	if err := tx.journal.check(inputs); err != nil {
		return err
	}
	for _, input := range inputs {
		tx.order = append(tx.order, input.ActionType)
		tx.ids = append(tx.ids, input.ID)
	}
	tx.rows = append(tx.rows, inputs...)
	return nil
}

func (tx *planTx) AppendFactoryEvents(runID leaf.RunID, entries []l1.FactoryJournalEntry) error {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	for _, entry := range entries {
		if tx.journal.failAppend == string(entry.Event.Type) {
			return fmt.Errorf("append %s refused", entry.Event.Type)
		}
		if entry.Envelope.TraceID != "" && entry.Envelope.TraceID != string(runID) {
			return l1.ErrRunTraceMismatch
		}
		envelope := entry.Envelope
		envelope.TraceID = string(runID)
		if _, err := l1.EncodeFactoryJournalEvent(entry.Event, envelope, ""); err != nil {
			return err
		}
		label := string(entry.Event.Type)
		if entry.Event.GrantState.IsSet() {
			label += " " + string(entry.Event.GrantState.Value)
		}
		tx.order = append(tx.order, label)
		tx.ids = append(tx.ids, entry.Envelope.ID)
		tx.events = append(tx.events, entry.Event)
		tx.envelopes = append(tx.envelopes, envelope)
	}
	return nil
}

type publishedView struct {
	requestID  leaf.RequestID
	approvedBy leaf.SubjectID
	approvedAt time.Time
}

type planViews struct {
	mu      sync.Mutex
	calls   []publishedView
	written []string
	err     error
	during  func()
}

func (v *planViews) WritePlanView(_ context.Context, name string, _ []byte) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.written = append(v.written, name)
	return nil
}

func (v *planViews) PublishApproved(
	_ context.Context, requestID leaf.RequestID, approvedBy leaf.SubjectID, approvedAt time.Time,
) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.calls = append(v.calls, publishedView{requestID: requestID, approvedBy: approvedBy, approvedAt: approvedAt})
	if v.during != nil {
		v.during()
	}
	return v.err
}

type planConfig struct {
	mu       sync.Mutex
	snapshot daemon.PlanningConfigSnapshot
	reads    int
}

func (c *planConfig) Current() daemon.PlanningConfigSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	return c.snapshot
}

func (c *planConfig) set(mutate func(*daemon.PlanningConfigSnapshot)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	mutate(&c.snapshot)
}

type planFixtureSpec struct {
	repository  schemas.RunRepository
	requestID   leaf.RequestID
	tenant      leaf.TenantID
	deliverable leaf.DeliverableKind
	plan        schemas.Plan
	states      []leaf.RunState
}

type planFixture struct {
	t          *testing.T
	journal    *planJournal
	store      *planRunStore
	views      *planViews
	config     *planConfig
	logs       *bytes.Buffer
	run        schemas.Run
	planBytes  []byte
	planDigest leaf.Digest
	ids        []string
	clockReads int
	idFailure  func(call int) (string, error, bool)
	runsErr    error
	controller *daemon.PlanController
}

func planWithTools(tools ...string) schemas.Plan {
	actions := make([]schemas.PlanAction, 0, len(tools))
	for _, tool := range tools {
		actions = append(actions, textParamAction(tool, "path", "src/a.go", "from", "src/a.go", "to", "src/b.go"))
	}
	return schemas.Plan{
		Description: "Change one file.",
		Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "Edit", Description: "Edit the file.", Actions: schemas.Set(actions),
		}}),
	}
}

func portalRepository() schemas.RunRepository {
	return schemas.RunRepository{ID: "portal/" + planAlias, BaseRef: "main", BaseSHA: planBaseSHA}
}

func workspaceRepository() schemas.RunRepository {
	return schemas.RunRepository{ID: "workspace", BaseRef: "none", BaseSHA: planBaseSHA}
}

func awaitingStates() []leaf.RunState {
	return []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval}
}

func newPlanFixture(t *testing.T, edits ...func(*planFixtureSpec)) *planFixture {
	t.Helper()
	spec := planFixtureSpec{
		repository: portalRepository(), requestID: planRequestID,
		deliverable: leaf.DeliverableCodeChange, plan: planWithTools("read_file", "patch_file"),
		states: awaitingStates(),
	}
	for _, edit := range edits {
		edit(&spec)
	}
	f := &planFixture{
		t: t, journal: &planJournal{}, store: newPlanRunStore(), views: &planViews{}, logs: &bytes.Buffer{},
		config: &planConfig{snapshot: daemon.PlanningConfigSnapshot{
			Config:     schemas.Config{Portals: []schemas.PortalPermissions{{Alias: planAlias}}},
			Generation: planConfigGen,
		}},
	}
	f.run = schemas.Run{
		RunID: planRunIDValue, RequestID: spec.requestID, Deliverable: spec.deliverable,
		Requester:  schemas.RunRequesterClaim{Subject: "local-operator"},
		Agent:      schemas.RunAgent{Blueprint: "coder", Model: "mock", Version: "1.0.0"},
		Repository: spec.repository, WorkingBranch: "feat/request-11111111", WorkflowVersion: "1.0.0",
	}
	if spec.tenant != "" {
		f.run.Requester.Tenant = schemas.Set(spec.tenant)
	}
	runBytes := f.encodeRun(f.run)
	f.publish(l1.RunSlotRun, "definition", runBytes)
	runDigest := daemon.PlanReplyDigest(runBytes)
	f.planBytes = f.encodePlan(spec.plan)
	f.planDigest = daemon.PlanReplyDigest(f.planBytes)
	f.publish(l1.RunSlotPlan, daemon.PlanSlotItem, f.planBytes)
	f.appendPlanRevisionRow(daemon.EventPlanParsed, 1, f.planDigest)
	seenPlanning := false
	for _, state := range spec.states {
		digest := f.planDigest
		if state == leaf.RunStatePlanning && !seenPlanning {
			digest = runDigest
			seenPlanning = true
		}
		f.journal.events = append(f.journal.events, f.stateEvent(state, digest))
	}
	f.bindSubmission(nil)
	f.controller = f.newController(f.controllerConfig())
	f.store.resetOperations()
	return f
}

func (f *planFixture) controllerConfig() daemon.PlanControllerConfig {
	return daemon.PlanControllerConfig{
		Journal: f.journal, Store: f.journal,
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			if f.runsErr != nil {
				return nil, f.runsErr
			}
			return l1.NewRunDirectory(string(runID), f.store)
		},
		PublishApproved: f.views.PublishApproved, Config: f.config.Current, OwnerUID: planOwnerUID,
		Clock: func() time.Time {
			f.clockReads++
			return planClockValue()
		},
		NewID:  f.newID,
		Logger: slog.New(slog.NewJSONHandler(f.logs, nil)),
	}
}

func (f *planFixture) newController(cfg daemon.PlanControllerConfig) *daemon.PlanController {
	f.t.Helper()
	controller, err := daemon.NewPlanController(cfg)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(controller.Close)
	return controller
}

func (f *planFixture) newID() (string, error) {
	call := len(f.ids) + 1
	id := fmt.Sprintf(planGrantUUIDFmt, call)
	f.ids = append(f.ids, id)
	if f.idFailure != nil {
		if value, err, ok := f.idFailure(call); ok {
			return value, err
		}
	}
	return id, nil
}

func (f *planFixture) encodeRun(run schemas.Run) []byte {
	f.t.Helper()
	raw, err := schemas.EncodeRun(run)
	if err != nil {
		f.t.Fatal(err)
	}
	return raw
}

func (f *planFixture) encodePlan(plan schemas.Plan) []byte {
	f.t.Helper()
	raw, err := schemas.EncodePlan(plan)
	if err != nil {
		f.t.Fatal(err)
	}
	return raw
}

func (f *planFixture) directory() *l1.RunDirectory {
	f.t.Helper()
	dir, err := l1.NewRunDirectory(planRunIDValue, f.store)
	if err != nil {
		f.t.Fatal(err)
	}
	return dir
}

func (f *planFixture) publish(kind, item string, data []byte) {
	f.t.Helper()
	slot, err := l1.NewRunSlot(kind, item)
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err = f.directory().PublishRunContent(f.t.Context(), slot, data); err != nil {
		f.t.Fatal(err)
	}
}

// appendPlanRevisionRow records one committed plan revision row for the fixture run.
func (f *planFixture) appendPlanRevisionRow(action string, revision int, digest leaf.Digest) {
	f.t.Helper()
	f.appendPlanRevisionForRun(planRunIDValue, action, revision, digest)
}

func (f *planFixture) appendPlanRevisionForRun(
	runID leaf.RunID, action string, revision int, digest leaf.Digest,
) {
	f.t.Helper()
	state := l1.PlanRevisionState{RunID: runID, PlanDigest: digest, PlanRevision: revision}
	raw, err := json.Marshal(state)
	if err != nil {
		f.t.Fatal(err)
	}
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	f.journal.rows = append(f.journal.rows, l1.JournalInput{
		ID: "plan-revision-" + string(runID) + "-" + strconv.Itoa(revision), TraceID: string(runID),
		Actor: "system", ActionType: action, Payload: raw, Timestamp: planClockValue(),
	})
}

// publishPlanRevision publishes one immutable plan revision slot and its committed journal row.
func (f *planFixture) publishPlanRevision(revision int, plan schemas.Plan) leaf.Digest {
	f.t.Helper()
	item, err := l1.PlanSlotItemForRevision(revision)
	if err != nil {
		f.t.Fatal(err)
	}
	raw := f.encodePlan(plan)
	digest := daemon.PlanReplyDigest(raw)
	f.publish(l1.RunSlotPlan, item, raw)
	f.appendPlanRevisionRow(daemon.EventPlanParsed, revision, digest)
	f.planBytes, f.planDigest = raw, digest
	return digest
}

// nextPlanRevision returns the next free plan revision of the fixture run.
func (f *planFixture) nextPlanRevision() int {
	f.t.Helper()
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	highest := 0
	for _, row := range f.journal.rows {
		if row.ActionType != daemon.EventPlanParsed && row.ActionType != daemon.EventPlanCreated {
			continue
		}
		state, err := l1.DecodePlanRevisionState(row.Payload, schemas.DefaultLimits())
		if err == nil && state.RunID == planRunIDValue && state.PlanRevision > highest {
			highest = state.PlanRevision
		}
	}
	return highest + 1
}

// setAwaitingDigest makes the latest run state event name the given plan digest.
func (f *planFixture) setAwaitingDigest(digest leaf.Digest) {
	f.t.Helper()
	for index := len(f.journal.events) - 1; index >= 0; index-- {
		if f.journal.events[index].Type == schemas.FactoryEventRunStateChanged &&
			f.journal.events[index].RecordID == planRunIDValue {
			f.journal.events[index].ContentDigest = digest
			return
		}
	}
	f.t.Fatal("no run state event")
}

func slotName(kind, item string) string {
	return "runs/" + planRunIDValue + "/slots/" + kind + "/" + item
}

func (f *planFixture) dropSlot(kind, item string) {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	delete(f.store.files, slotName(kind, item))
}

func (f *planFixture) replaceSlot(kind, item string, data []byte) {
	f.t.Helper()
	f.dropSlot(kind, item)
	f.publish(kind, item, data)
}

// tamperRunDefinition replaces the run definition slot after admission with an edited run.
func (f *planFixture) tamperRunDefinition(edit func(*schemas.Run)) {
	f.t.Helper()
	run := f.run
	edit(&run)
	f.replaceSlot(l1.RunSlotRun, "definition", f.encodeRun(run))
}

// isZeroBaseSHA reports whether a base SHA is the placeholder or zero object id.
func isZeroBaseSHA(raw string) bool {
	return raw == "" || raw == strings.Repeat("0", len(raw))
}

// approvedPlaceholder approves one run with a valid portal base and then restores its placeholder base in the
// stored approval and grant for executor and verification fixtures that model an already approved run.
func (f *planFixture) approvedPlaceholder() {
	f.t.Helper()
	raw, err := f.directory().ReadRunContent(
		f.t.Context(), l1.RunSlot{Kind: l1.RunSlotRun, Item: "definition"},
	)
	if err != nil {
		f.t.Fatal(err)
	}
	valid := f.run
	valid.Repository.BaseSHA = planBaseSHA
	validRaw := f.encodeRun(valid)
	originalDigest := daemon.PlanReplyDigest(raw)
	f.replaceSlot(l1.RunSlotRun, "definition", validRaw)
	f.setAdmissionDigest(daemon.PlanReplyDigest(validRaw))
	f.journal.removeRows(daemon.EventRequestPortalBound)
	f.bindSubmission(map[string]any{"submitted_base_sha": planBaseSHA})
	f.approved()
	f.replaceSlot(l1.RunSlotRun, "definition", raw)
	f.setAdmissionDigest(originalDigest)
	f.editGrant(f.grantSlots()[0], func(g *schemas.ApprovalGrant) {
		g.BaseRevision = f.run.Repository.BaseSHA
	})
	f.editApprovalRow(func(s *l1.PlanApprovalState) { s.BaseRevision = f.run.Repository.BaseSHA })
}

// setAdmissionDigest rewrites the admission state-event content digest of the fixture journal.
func (f *planFixture) setAdmissionDigest(digest leaf.Digest) {
	f.t.Helper()
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	for index := range f.journal.events {
		event := &f.journal.events[index]
		if event.Type == schemas.FactoryEventRunStateChanged && event.RecordID == planRunIDValue &&
			event.RunState.IsSet() && event.RunState.Value == leaf.RunStatePlanning {
			event.ContentDigest = digest
			return
		}
	}
	f.t.Fatal("no admission state event")
}

func (f *planFixture) rawSlot(kind, item string, descriptor []byte) {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	f.store.files[slotName(kind, item)] = descriptor
}

func (f *planFixture) stateEvent(state leaf.RunState, digest leaf.Digest) schemas.FactoryEvent {
	return schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventRunStateChanged, RecordID: planRunIDValue,
		ContentDigest: digest, RunState: schemas.Set(state),
	}
}

func (f *planFixture) submission() map[string]any {
	payload := map[string]any{
		"alias": planAlias, "generation": planGeneration, "grant_id": "grant-portal-1",
		"expires_at": "2026-03-04T06:00:00Z", "file_sha256": strings.Repeat("a", leaf.DigestHexLength),
		"request_id": string(f.run.RequestID), "trace_id": planRunIDValue,
	}
	if base := f.run.Repository.BaseSHA; !isZeroBaseSHA(base) {
		payload["submitted_base_sha"] = base
	}
	return payload
}

// bindSubmission replaces the portal submission row of the run; a nil map keeps the matching payload.
func (f *planFixture) bindSubmission(changes map[string]any) {
	f.t.Helper()
	payload := f.submission()
	maps.Copy(payload, changes)
	raw, err := json.Marshal(payload)
	if err != nil {
		f.t.Fatal(err)
	}
	f.journal.mu.Lock()
	defer f.journal.mu.Unlock()
	f.journal.rows = append(f.journal.rows, l1.JournalInput{
		ID: "portal-row", TraceID: planRunIDValue, Actor: "local-operator",
		ActionType: daemon.EventRequestPortalBound, Payload: raw, Timestamp: planClockValue(),
	})
}

func (f *planFixture) showRequest() daemon.ControlRequest {
	return daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, RunID: planRunIDValue, Peer: daemon.PeerIdentity{UID: planOwnerUID},
	}
}

func (f *planFixture) approveRequest() daemon.ControlRequest {
	req := f.showRequest()
	req.PlanDigest, req.RequestID = f.planDigest, planReplayID
	return req
}

func (f *planFixture) show() daemon.ControlResponse {
	return f.controller.Show(f.t.Context(), f.showRequest())
}

func (f *planFixture) approve() daemon.ControlResponse {
	return f.controller.Approve(f.t.Context(), f.approveRequest())
}

func (f *planFixture) approved() daemon.PlanResult {
	f.t.Helper()
	resp := f.approve()
	if !resp.OK || resp.Plan == nil {
		f.t.Fatalf("approve = %+v", resp)
	}
	return *resp.Plan
}

func (f *planFixture) grantSlots() []string { return f.store.names(slotName(l1.RunSlotGrant, "")) }

func (f *planFixture) grant(item string) schemas.ApprovalGrant {
	f.t.Helper()
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, item)
	if err != nil {
		f.t.Fatal(err)
	}
	raw, err := f.directory().ReadRunContent(f.t.Context(), slot)
	if err != nil {
		f.t.Fatal(err)
	}
	grant, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil {
		f.t.Fatal(err)
	}
	return grant
}

func (f *planFixture) records(message string) []map[string]any {
	f.t.Helper()
	found := []map[string]any{}
	for line := range strings.SplitSeq(strings.TrimSpace(f.logs.String()), "\n") {
		if line == "" {
			continue
		}
		record := map[string]any{}
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			f.t.Fatal(err)
		}
		if record["msg"] == message {
			found = append(found, record)
		}
	}
	return found
}

// assertNoApproval requires that no approval row, grant event, view or grant slot exists.
func (f *planFixture) assertNoApproval() {
	f.t.Helper()
	if rows := f.journal.rowsOf(daemon.EventPlanApproved); len(rows) != 0 {
		f.t.Errorf("approval rows = %d, want none", len(rows))
	}
	if events := f.journal.eventsOf(schemas.FactoryEventGrantStateChanged); len(events) != 0 {
		f.t.Errorf("grant events = %v, want none", events)
	}
	if len(f.views.calls) != 0 {
		f.t.Errorf("view publications = %v, want none", f.views.calls)
	}
	if slots := f.grantSlots(); len(slots) != 0 {
		f.t.Errorf("grant slots = %v, want none", slots)
	}
}

func assertRefused(t *testing.T, resp daemon.ControlResponse, reason, message string) {
	t.Helper()
	if resp.OK || resp.Plan != nil || resp.Reason != reason || resp.Message != message ||
		resp.Version != daemon.ControlProtocolVersion {
		t.Errorf("response = %+v, want reason %q message %q", resp, reason, message)
	}
}
