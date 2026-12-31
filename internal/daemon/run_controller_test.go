package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type missingRunFileError struct{}

func (missingRunFileError) Error() string    { return "missing" }
func (missingRunFileError) ReadKind() string { return "missing" }

type memoryRunStore struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (s *memoryRunStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[name]
	if !ok {
		return nil, missingRunFileError{}
	}
	return append([]byte(nil), data...), nil
}

func (s *memoryRunStore) ListRunFiles(_ context.Context, dir string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := []string{}
	for name := range s.files {
		if len(name) > len(dir) && name[:len(dir)] == dir {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s *memoryRunStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = append([]byte(nil), data...)
	return nil
}

func (s *memoryRunStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *memoryRunStore) RemoveRunFile(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[name]; !ok {
		return missingRunFileError{}
	}
	delete(s.files, name)
	return nil
}

// journalRowBuffer holds the rows of one test without blocking the controller.
const journalRowBuffer = 256

type admissionJournal struct {
	mu               sync.Mutex
	inputs           []l1.JournalInput
	events           []l1.FactoryJournalEntry
	admitted         map[string]bool
	skipped          chan struct{}
	planned          chan struct{}
	failed           chan struct{}
	rows             chan l1.JournalInput
	failAppendAction string
	failAdmission    error
	fail             error
}

func newRecordingJournal() *admissionJournal {
	return &admissionJournal{
		admitted: map[string]bool{}, skipped: make(chan struct{}, 1),
		planned: make(chan struct{}, 1), failed: make(chan struct{}, 1),
		rows: make(chan l1.JournalInput, journalRowBuffer),
	}
}

func (j *admissionJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.failAppendAction != "" && slices.ContainsFunc(inputs, func(input l1.JournalInput) bool {
		return input.ActionType == j.failAppendAction
	}) {
		return l1.JournalAck{}, errors.New("journal down")
	}
	j.inputs = append(j.inputs, inputs...)
	j.signal(inputs)
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (j *admissionJournal) IngressAdmissionByRun(
	_ context.Context, runID leaf.RunID,
) (l1.IngressAdmissionState, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return decodeIngressAdmissionRows(j.inputs, runID)
}

func (j *admissionJournal) WithWriteTx(
	_ context.Context, fn func(l1.JournalTx) error,
) (l1.JournalAck, error) {
	if j.fail != nil {
		select {
		case j.failed <- struct{}{}:
		default:
		}
		return l1.JournalAck{}, j.fail
	}
	tx := &admissionTx{journal: j, admitted: map[string]bool{}, events: map[leaf.RunID][]schemas.FactoryEvent{}}
	if err := fn(tx); err != nil {
		return l1.JournalAck{}, err
	}
	if len(tx.entries) > 0 && j.failAdmission != nil {
		return l1.JournalAck{}, j.failAdmission
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.inputs = append(j.inputs, tx.inputs...)
	j.events = append(j.events, tx.entries...)
	for key := range tx.admitted {
		j.admitted[key] = true
	}
	for runID, events := range tx.events {
		_ = runID
		_ = events
	}
	j.signal(tx.inputs)
	return l1.JournalAck{Rows: len(tx.inputs)}, nil
}

func (j *admissionJournal) signal(inputs []l1.JournalInput) {
	for _, input := range inputs {
		select {
		case j.rows <- input:
		default:
		}
		var channel chan struct{}
		switch input.ActionType {
		case daemon.EventRequestSkipped:
			channel = j.skipped
		case daemon.EventRequestPlanned:
			channel = j.planned
		}
		if channel == nil {
			continue
		}
		select {
		case channel <- struct{}{}:
		default:
		}
	}
}

func (j *admissionJournal) runEvents(runID leaf.RunID) []schemas.FactoryEvent {
	j.mu.Lock()
	defer j.mu.Unlock()
	events := make([]schemas.FactoryEvent, 0)
	for _, entry := range j.events {
		if entry.Event.RunID.Value == runID || entry.Event.RecordID == string(runID) {
			events = append(events, entry.Event)
		}
	}
	_ = runID
	return events
}

type admissionTx struct {
	journal  *admissionJournal
	inputs   []l1.JournalInput
	entries  []l1.FactoryJournalEntry
	admitted map[string]bool
	events   map[leaf.RunID][]schemas.FactoryEvent
}

func (tx *admissionTx) RunEvents(runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	return tx.journal.runEvents(runID), nil
}

func (tx *admissionTx) IngressAdmitted(ingressKey string) (bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	return tx.journal.admitted[ingressKey], nil
}

// RequestClarification folds the committed and pending clarification rows of one request trace.
func (tx *admissionTx) RequestClarification(
	requestID leaf.RequestID, traceID leaf.RunID,
) (l1.RequestClarificationState, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	rows := []l1.ClarificationRow{}
	for _, input := range append(slices.Clone(tx.journal.inputs), tx.inputs...) {
		switch input.ActionType {
		case l1.ActionRequestClarificationRequested, l1.ActionRequestClarificationAnswered,
			l1.ActionRequestClarificationExhausted, l1.ActionRequestQualityRejected:
		default:
			continue
		}
		var key struct {
			RequestID leaf.RequestID `json:"request_id"`
		}
		if input.TraceID == string(traceID) && json.Unmarshal(input.Payload, &key) == nil &&
			key.RequestID == requestID {
			rows = append(rows, l1.ClarificationRow{ActionType: input.ActionType, Payload: input.Payload})
		}
	}
	return l1.FoldRequestClarification(rows)
}

func (tx *admissionTx) PlanApprovalByRequestID(string) (l1.PlanApprovalState, bool, error) {
	return l1.PlanApprovalState{}, false, nil
}

func (tx *admissionTx) PlanApprovalByRun(leaf.RunID) (l1.PlanApprovalState, bool, error) {
	return l1.PlanApprovalState{}, false, nil
}

func (tx *admissionTx) PortalSubmissionByTrace(string) (l1.PortalSubmissionState, bool, error) {
	return l1.PortalSubmissionState{}, false, nil
}

func (tx *admissionTx) RunTreeReverifiedByRequestID(string) (l1.RunTreeReverifiedState, bool, error) {
	return l1.RunTreeReverifiedState{}, false, nil
}

func (tx *admissionTx) PlanDecisionByRequestID(string) (l1.PlanDecision, bool, error) {
	return l1.PlanDecision{}, false, nil
}

func (tx *admissionTx) PlanRevisions(leaf.RunID) ([]l1.PlanRevisionState, error) {
	return nil, nil
}

func (tx *admissionTx) AppendInputs(inputs []l1.JournalInput) error {
	for _, input := range inputs {
		if tx.journal.failAppendAction == input.ActionType {
			return errors.New("journal down")
		}
	}
	tx.inputs = append(tx.inputs, inputs...)
	for _, input := range inputs {
		if input.ActionType != daemon.EventFactoryIngressAdmitted {
			continue
		}
		var payload struct {
			IngressKey string `json:"ingress_key"`
		}
		if json.Unmarshal(input.Payload, &payload) == nil {
			tx.admitted[payload.IngressKey] = true
		}
	}
	return nil
}

func (tx *admissionTx) AppendFactoryEvents(_ leaf.RunID, entries []l1.FactoryJournalEntry) error {
	for _, entry := range entries {
		if tx.journal.failAppendAction == string(entry.Event.Type) {
			return errors.New("journal down")
		}
	}
	tx.entries = append(tx.entries, entries...)
	return nil
}

type requestFiles struct{ raw string }

func (f requestFiles) ReadRequestFile(context.Context, string) ([]byte, error) {
	return []byte(f.raw), nil
}

func (requestFiles) ListRequestFiles(context.Context) ([]string, error) { return nil, nil }

type continuationSpy struct {
	admitted chan daemon.AdmittedIngress
}

func (s *continuationSpy) ContinueAdmitted(_ context.Context, admitted daemon.AdmittedIngress) error {
	s.admitted <- admitted
	return nil
}

const controllerRequest = "---\ntrace_id: " + planningTraceID + "\nagent_role: coder\n---\n\nDo it.\n"

func newRunController(
	t *testing.T, journal daemon.RunJournal, spy *continuationSpy, queueSize int,
) *daemon.RunController {
	t.Helper()
	store := &memoryRunStore{files: map[string][]byte{}}
	nextID := 0
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requestFiles{raw: controllerRequest}, Journal: journal,
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		Continue: spy.ContinueAdmitted, TenantID: "solo-local", PrincipalID: "user-1",
		AdapterID: "workspace-request-watcher", Model: "mock/model", Blueprint: "coder",
		WorkflowVer: "1.0.0", QueueSize: queueSize,
		NewID:  func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil },
		Clock:  func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller
}

func TestRunControllerAdmitsOnceBeforeContinuation(t *testing.T) {
	journal := newRecordingJournal()
	spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
	controller := newRunController(t, journal, spy, 4)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controller.Start(ctx)
	if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
		t.Fatal(err)
	}
	var admitted daemon.AdmittedIngress
	select {
	case admitted = <-spy.admitted:
	case <-ctx.Done():
		t.Fatal("no continuation after admission")
	}
	if admitted.RunID != planningTraceID || admitted.RequestID != "request-12345678" {
		t.Fatalf("continuation = %+v", admitted)
	}
	if len(journal.inputs) < 2 || len(journal.events) != 1 {
		t.Fatalf("inputs = %d events = %d", len(journal.inputs), len(journal.events))
	}
	if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-journal.skipped:
	case <-ctx.Done():
		t.Fatal("duplicate admission was not skipped")
	}
	select {
	case <-spy.admitted:
		t.Fatal("a duplicate admitted a second continuation")
	default:
	}
}

func TestRunControllerQueueIsBounded(t *testing.T) {
	journal := newRecordingJournal()
	spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
	controller := newRunController(t, journal, spy, 1)
	if err := controller.HandleDetected(t.Context(), "request-1.md"); err != nil {
		t.Fatal(err)
	}
	if err := controller.HandleDetected(t.Context(), "request-2.md"); !errors.Is(err, daemon.ErrWatchRetry) {
		t.Fatalf("full queue error = %v", err)
	}
}

//nolint:gocognit,gocyclo // The test checks raw bytes, refusal reason and slot absence together.
func TestRunControllerPublishesRawRequestSourceWithinBound(t *testing.T) {
	cases := []struct {
		name     string
		raw      []byte
		oversize bool
	}{
		{name: "raw request persisted", raw: []byte(controllerRequest)},
		{name: "oversized request refused", raw: make([]byte, schemas.MaxDocumentBytes+1), oversize: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := &memoryRunStore{files: map[string][]byte{}}
			journal := newRecordingJournal()
			spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
			nextID := 0
			controller, err := daemon.NewRunController(daemon.RunControllerConfig{
				Files: requestFiles{raw: string(tc.raw)}, Journal: journal,
				Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
					return l1.NewRunDirectory(string(runID), store)
				},
				Continue: spy.ContinueAdmitted, TenantID: "solo-local", PrincipalID: "user-1",
				AdapterID: "workspace-request-watcher", Model: "mock/model", Blueprint: "coder",
				WorkflowVer: "1.0.0", QueueSize: 2,
				NewID:  func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil },
				Clock:  func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
				Logger: slog.New(slog.DiscardHandler),
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			controller.Start(ctx)
			if err = controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
				t.Fatal(err)
			}
			if tc.oversize {
				select {
				case row := <-journal.rows:
					if row.ActionType != daemon.EventRequestInvalid ||
						!json.Valid(row.Payload) || !containsReason(row.Payload, "request_too_large") {
						t.Fatalf("refusal row = %+v, want request_too_large", row)
					}
				case <-ctx.Done():
					t.Fatal("oversized request was not refused")
				}
				select {
				case <-spy.admitted:
					t.Fatal("oversized request reached continuation")
				default:
				}
				directory, dirErr := l1.NewRunDirectory(planningTraceID, store)
				if dirErr != nil {
					t.Fatal(dirErr)
				}
				slot, slotErr := l1.NewRunSlot(l1.RunSlotRequest, "source")
				if slotErr != nil {
					t.Fatal(slotErr)
				}
				if _, readErr := directory.ReadRunContent(t.Context(), slot); readErr == nil {
					t.Fatal("oversized request published a source slot")
				}
				return
			}
			select {
			case <-spy.admitted:
			case <-ctx.Done():
				t.Fatal("request was not admitted")
			}
			directory, err := l1.NewRunDirectory(planningTraceID, store)
			if err != nil {
				t.Fatal(err)
			}
			slot, err := l1.NewRunSlot(l1.RunSlotRequest, "source")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := directory.ReadRunContent(t.Context(), slot)
			if err != nil || !slices.Equal(raw, tc.raw) {
				t.Fatalf("source slot = %q, %v; want raw request bytes", raw, err)
			}
		})
	}
}

func containsReason(payload []byte, reason string) bool {
	var body struct {
		Reason string `json:"reason"`
	}
	if json.Unmarshal(payload, &body) != nil {
		return false
	}
	return body.Reason == reason
}

func TestRunControllerRollbackLaunchesNoContinuation(t *testing.T) {
	journal := newRecordingJournal()
	journal.fail = errors.New("journal unavailable")
	spy := &continuationSpy{admitted: make(chan daemon.AdmittedIngress, 1)}
	controller := newRunController(t, journal, spy, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controller.Start(ctx)
	if err := controller.HandleDetected(ctx, "request-1.md"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-journal.failed:
	case <-ctx.Done():
		t.Fatal("the admission transaction did not fail")
	}
	select {
	case <-spy.admitted:
		t.Fatal("a rolled-back admission launched a continuation")
	default:
	}
}
