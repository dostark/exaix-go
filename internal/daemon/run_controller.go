package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Step 7 journal actions and kept request events.
const (
	// EventFactoryIngressAdmitted records one committed ingress admission.
	EventFactoryIngressAdmitted = "factory.ingress.admitted"
	// EventRequestProcessing records a request that started processing.
	EventRequestProcessing = "request.processing"
	// EventRequestInvalid records a refused request file.
	EventRequestInvalid = "request.invalid"
	// EventRequestSkipped records a request that was not admitted.
	EventRequestSkipped = "request.skipped"
	// EventFrontmatterInvalid records a missing or malformed frontmatter block.
	EventFrontmatterInvalid = "frontmatter.invalid"
	// EventFrontmatterMissingTraceID records a request without a trace id.
	EventFrontmatterMissingTraceID = "frontmatter.missing_trace_id"
	// EventFileParseFailed records a frontmatter block that is not valid YAML.
	EventFileParseFailed = "file.parse_failed"
	// EventFrontmatterScopeMalformed records a stripped malformed scope field.
	EventFrontmatterScopeMalformed = "frontmatter.scope.malformed"
	// EventFrontmatterAcceptanceCriteriaMalformed records a stripped malformed acceptance_criteria field.
	EventFrontmatterAcceptanceCriteriaMalformed = "frontmatter.acceptance_criteria.malformed"
	// EventFrontmatterExpectedOutcomesMalformed records a stripped malformed expected_outcomes field.
	EventFrontmatterExpectedOutcomesMalformed = "frontmatter.expected_outcomes.malformed"
	// EventPlanningToolsSkipped records a skipped planning tool loop.
	EventPlanningToolsSkipped = "planning.tools.skipped"
	// EventBlueprintNotFound records a request whose role has no Blueprint.
	EventBlueprintNotFound = "blueprint.not_found"
	// EventPlanValidationSuccess records a reply that passed plan validation.
	EventPlanValidationSuccess = "plan.validation.success"
	// EventPlanParsed records a parsed plan.
	EventPlanParsed = "plan.parsed"
	// EventPlanValidationRetry records one rejected plan reply and its retry.
	EventPlanValidationRetry = "plan.validation.retry"
	// EventPlanValidationFailed records an exhausted plan-validation retry loop.
	EventPlanValidationFailed = "plan.validation.failed"
	// EventRequestFailed records a run that failed before a plan.
	EventRequestFailed = "request.failed"
	// EventPlanCreated records a stored plan and its rendered view.
	EventPlanCreated = "plan.created"
	// EventRequestPlanned records a completed planning half.
	EventRequestPlanned = "request.planned"
	// EventRequestPortalBound records one acknowledged portal request binding.
	EventRequestPortalBound = "request.portal.bound"
)

const (
	// DefaultRunControllerQueue bounds the detected files waiting for admission.
	DefaultRunControllerQueue = 32
	// RecordRequestControllerDrainTimeout is the log record of a controller that did not stop within the drain limit.
	RecordRequestControllerDrainTimeout = "daemon.request_controller.drain_timeout"
	// RecordRunAdmitted is the log record of one admitted run.
	recordRunAdmitted = "run.admitted"
	// RecordRunState is the log record of one run state change.
	recordRunState = "run.state"
	// RecordRunRefused is the log record of one refused request file.
	recordRunRefused = "run.refused"
	// RecordPlanViewWriteFailed is the log record of a refused plan view write.
	RecordPlanViewWriteFailed = "plan.view.write_failed"
	fieldRunID                = "run_id"
	fieldRequestID            = "request_id"
	fieldIngressKey           = "ingress_key"
	fieldFileSHA256           = "file_sha256"
	fieldReasonCode           = "reason"
	fieldTraceIDValue         = "trace_id"
	fieldItem                 = "item"
	fieldApprovedBy           = "approved_by"
	fieldApprovalGrantID      = "approval_grant_id"
	runDefinitionSlotItem     = "definition"
	slotRequestSource         = "source"
)

var (
	errDuplicateIngress = errors.New("duplicate_ingress")
	// ErrRequestSymlink reports a request file replaced by a symlink after detection.
	ErrRequestSymlink = errors.New("symlink_refused")
)

// AdmittedIngress is the normalized request and run after the admission transaction commits.
type AdmittedIngress struct {
	RunID         leaf.RunID
	RequestID     leaf.RequestID
	TraceID       string
	RequestSHA256 leaf.Digest
	IngressKey    string
	RequestJSON   []byte
	RunJSON       []byte
	Parsed        l0.ParsedRequestFile
}

// RequestFileStore reads one watched request file through a scoped root.
type RequestFileStore interface {
	ReadRequestFile(ctx context.Context, name string) ([]byte, error)
	ListRequestFiles(ctx context.Context) ([]string, error)
}

// RunJournal is the journal contract of the run controller.
type RunJournal interface {
	l1.JournalWriter
	l1.JournalAppender
	IngressAdmissionByRun(ctx context.Context, runID leaf.RunID) (l1.IngressAdmissionState, bool, error)
}

// RunDirectoryFactory opens the immutable store of one run.
type RunDirectoryFactory func(runID leaf.RunID) (*l1.RunDirectory, error)

// RunControllerConfig carries the trusted controller dependencies.
type RunControllerConfig struct {
	Files       RequestFileStore
	Journal     RunJournal
	Runs        RunDirectoryFactory
	Submissions l1.PortalSubmissionReader
	Continue    func(ctx context.Context, admitted AdmittedIngress) error
	Gate        *IntakeGate
	// Replacer replaces a held request file for Clarify; nil refuses every clarify operation.
	Replacer func(ctx context.Context, name string, data []byte, expected leaf.Digest) error
	// OwnerUID is the only peer UID that Clarify serves.
	OwnerUID    uint32
	TenantID    leaf.TenantID
	PrincipalID leaf.SubjectID
	AdapterID   string
	Model       string
	Blueprint   string
	WorkflowVer string
	QueueSize   int
	NewID       func() (string, error)
	Clock       func() time.Time
	Logger      *slog.Logger
}

// RunController admits watched request files into Factory runs.
type RunController struct {
	cfg   RunControllerConfig
	queue chan string
	once  sync.Once
	group sync.WaitGroup
}

// NewRunController validates one controller configuration.
func NewRunController(cfg RunControllerConfig) (*RunController, error) {
	if cfg.Files == nil || cfg.Journal == nil || cfg.Runs == nil || cfg.NewID == nil || cfg.Clock == nil ||
		cfg.Logger == nil || cfg.TenantID == "" || cfg.PrincipalID == "" || cfg.AdapterID == "" {
		return nil, ErrInvalidStartup
	}
	queueSize := cfg.QueueSize
	if queueSize <= 0 {
		queueSize = DefaultRunControllerQueue
	}
	return &RunController{cfg: cfg, queue: make(chan string, queueSize)}, nil
}

// Start drains the bounded queue until the context is cancelled.
func (c *RunController) Start(ctx context.Context) {
	c.once.Do(func() { c.group.Go(func() { c.run(ctx) }) })
}

// Reconcile lists the regular request files already present at startup and queues them from one feeder.
// It returns after the feeder starts, so readiness does not wait for a backlog larger than the queue.
// Admission deduplicates an overlapping live detection by its committed ingress key.
func (c *RunController) Reconcile(ctx context.Context) error {
	names, err := c.cfg.Files.ListRequestFiles(ctx)
	if err != nil {
		return err
	}
	c.group.Go(func() { c.feed(ctx, names) })
	return nil
}

// feed waits for queue space for each name and stops when the context ends.
func (c *RunController) feed(ctx context.Context, names []string) {
	for _, name := range names {
		select {
		case c.queue <- name:
		case <-ctx.Done():
			return
		}
	}
}

// Wait returns nil after the worker and the feeder have exited, or the context error when ctx ends first.
func (c *RunController) Wait(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		c.group.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *RunController) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case name := <-c.queue:
			c.process(ctx, name)
		}
	}
}

// HandleDetected enqueues one stable file and reports a full queue for the watcher retry.
func (c *RunController) HandleDetected(_ context.Context, name string) error {
	select {
	case c.queue <- name:
		return nil
	default:
		return ErrWatchRetry
	}
}

func (c *RunController) process(ctx context.Context, name string) {
	raw, err := c.cfg.Files.ReadRequestFile(ctx, name)
	if err != nil {
		reason := "request_unreadable"
		if errors.Is(err, ErrRequestSymlink) {
			reason = "symlink_refused"
		}
		c.refuse(ctx, name, "", EventRequestInvalid, reason)
		return
	}
	if len(raw) > schemas.MaxDocumentBytes {
		c.refuse(ctx, name, "", EventRequestInvalid, "request_too_large")
		return
	}
	c.admitFile(ctx, name, raw)
}

func (c *RunController) admitFile(ctx context.Context, name string, raw []byte) {
	digest := sha256.Sum256(raw)
	parsed, err := l0.ParseRequestFile(string(raw))
	if err != nil {
		c.refuse(ctx, name, "", parseRefusalEvent(err), requestFileRefusal(err))
		return
	}
	facts := l0.LocalIngressFacts{
		TenantID: c.cfg.TenantID, PrincipalID: c.cfg.PrincipalID, AdapterID: c.cfg.AdapterID,
		Filename: name, FileSHA256: leaf.Digest(hex.EncodeToString(digest[:])),
		Model: c.cfg.Model, Blueprint: c.cfg.Blueprint, WorkflowVer: c.cfg.WorkflowVer,
	}
	if parsed.Frontmatter.Portal != nil && *parsed.Frontmatter.Portal != "" {
		target := &l0.PortalTarget{Alias: *parsed.Frontmatter.Portal}
		baseSHA, refusal := c.submittedPortalBase(ctx, parsed, name, *parsed.Frontmatter.Portal)
		if refusal != "" {
			c.refuse(ctx, name, parsed.Frontmatter.TraceID, EventRequestInvalid, refusal)
			return
		}
		target.BaseSHA = baseSHA
		facts.Portal = target
	}
	admitted, err := l0.BuildAdmittedRun(parsed, facts)
	if err != nil || c.cfg.Gate == nil {
		for _, warning := range parsed.Warnings {
			c.append(ctx, warning, name, runPayload("", warning))
		}
	}
	if err != nil {
		c.refuse(ctx, name, parsed.Frontmatter.TraceID, EventRequestInvalid, admitReason(err))
		return
	}
	var screened *screenedIntake
	if c.cfg.Gate != nil {
		var proceed bool
		if screened, proceed, _ = c.reuseOrScreen(ctx, admitted, parsed, name, false); !proceed {
			return
		}
	}
	c.admitScreened(ctx, admitted, parsed, name, raw, screened)
}

// submittedPortalBase returns the verified base commit of a portal submission. A missing or
// malformed stamping refuses the request with portal_binding_missing.
func (c *RunController) submittedPortalBase(
	ctx context.Context, parsed l0.ParsedRequestFile, name, alias string,
) (baseSHA, refusal string) {
	if c.cfg.Submissions == nil {
		return "", l0.AdmitReasonPortalBindingMissing
	}
	runID, err := l0.AdmittedRunID(parsed.Frontmatter.TraceID)
	if err != nil {
		return "", l0.AdmitReasonInvalidRequest
	}
	submission, found, err := c.cfg.Submissions.PortalSubmissionByTrace(ctx, string(runID))
	if err != nil || !found {
		return "", l0.AdmitReasonPortalBindingMissing
	}
	requestID := leaf.RequestID(strings.TrimSuffix(name, ".md"))
	if submission.Alias != alias || submission.TraceID != string(runID) ||
		submission.RequestID != string(requestID) || submission.SubmittedBaseSHA == "" {
		return "", l0.AdmitReasonPortalBindingMissing
	}
	return submission.SubmittedBaseSHA, ""
}

// reuseOrScreen returns the stored slots of an attempt whose admission rolled back, or screens the request.
// A nil error with proceed false reports a gate stop: the intake gate did not admit the request. A non-nil
// error reports an infrastructure failure the caller may retry. An external screen that the gate cannot
// assess returns errExternalAssessmentUnavailable and the caller keeps the event retryable.
func (c *RunController) reuseOrScreen(
	ctx context.Context, admitted l0.AdmittedRun, parsed l0.ParsedRequestFile, name string, external bool,
) (*screenedIntake, bool, error) {
	run, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		c.logRefused(admitted.RunID, "run_store_unavailable")
		return nil, false, err
	}
	stored, err := storedIntake(ctx, run, admitted.RequestJSON)
	if err != nil {
		c.logRefused(admitted.RunID, "run_publish_failed")
		return nil, false, err
	}
	if stored != nil {
		return stored, true, nil
	}
	screened, proceed, err := c.screenIntake(ctx, IntakeRequest{
		RequestID: admitted.FactoryRequest.RequestID, TraceID: string(admitted.RunID),
		Body: parsed.Body, FileSHA256: admitted.FileSHA256,
	}, name, parsed.Warnings, external)
	if err != nil {
		if !errors.Is(err, errExternalAssessmentUnavailable) {
			c.logRefused(admitted.RunID, reasonStateUnavailable)
		}
		return nil, false, err
	}
	return screened, proceed, nil
}

func (c *RunController) admitScreened(
	ctx context.Context, admitted l0.AdmittedRun, parsed l0.ParsedRequestFile, name string,
	raw []byte, screened *screenedIntake,
) {
	run, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		c.logRefused(admitted.RunID, "run_store_unavailable")
		return
	}
	if err = c.publish(ctx, run, admitted, raw, screened); err != nil {
		c.logRefused(admitted.RunID, "run_publish_failed")
		return
	}
	if err = c.admit(ctx, admitted, name, admitted.FileSHA256); err != nil {
		if errors.Is(err, errDuplicateIngress) {
			c.append(ctx, EventRequestSkipped, name, runPayload(string(admitted.RunID), "duplicate_ingress"))
			return
		}
		c.logRefused(admitted.RunID, "admission_failed")
		return
	}
	c.cfg.Logger.Info(recordRunAdmitted, fieldRunID, string(admitted.RunID),
		fieldRequestID, string(admitted.FactoryRequest.RequestID), fieldIngressKey, admitted.IngressKey)
	if c.cfg.Continue != nil {
		if err := c.cfg.Continue(ctx, admissionFrom(admitted, parsed)); err != nil {
			c.logRefused(admitted.RunID, "continuation_failed")
		}
	}
}

func (c *RunController) publish(
	ctx context.Context, run *l1.RunDirectory, admitted l0.AdmittedRun, raw []byte, screened *screenedIntake,
) error {
	sourceSlot, err := l1.NewRunSlot(l1.RunSlotRequest, slotRequestSource)
	if err != nil {
		return err
	}
	if _, err = run.PublishRunContent(ctx, sourceSlot, raw); err != nil {
		return err
	}
	requestSlot, err := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	if err != nil {
		return err
	}
	if _, err = run.PublishRunContent(ctx, requestSlot, admitted.RequestJSON); err != nil {
		return err
	}
	runSlot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return err
	}
	if _, err = run.PublishRunContent(ctx, runSlot, admitted.RunJSON); err != nil || screened == nil {
		return err
	}
	if qualityErr := publishQuality(ctx, run, screened.Quality); qualityErr != nil {
		return qualityErr
	}
	if screened.Enrichment == "" {
		return nil
	}
	enrichedSlot, err := l1.NewRunSlot(l1.RunSlotRequest, slotRequestEnriched)
	if err != nil {
		return err
	}
	_, err = run.PublishRunContent(ctx, enrichedSlot, []byte(screened.Enrichment))
	return err
}

func (c *RunController) admit(ctx context.Context, admitted l0.AdmittedRun, name string, fileSHA leaf.Digest) error {
	runDigest := sha256.Sum256(admitted.RunJSON)
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		if err := c.checkDuplicateAdmission(tx, admitted); err != nil {
			return err
		}
		return c.appendAdmission(tx, admitted, name, fileSHA, runDigest)
	})
	return err
}

func (c *RunController) checkDuplicateAdmission(tx l1.JournalTx, admitted l0.AdmittedRun) error {
	seen, err := tx.IngressAdmitted(admitted.IngressKey)
	if err != nil {
		return err
	}
	events, err := tx.RunEvents(admitted.RunID)
	if err != nil {
		return err
	}
	if seen || len(events) > 0 {
		return errDuplicateIngress
	}
	return nil
}

func (c *RunController) appendAdmission(
	tx l1.JournalTx, admitted l0.AdmittedRun, name string, fileSHA leaf.Digest, runDigest [32]byte,
) error {
	event, err := l0.TransitionRunState(admitted.RunID, leaf.Digest(hex.EncodeToString(runDigest[:])),
		nil, leaf.RunStatePlanning)
	if err != nil {
		return err
	}
	entry := l1.FactoryJournalEntry{
		Envelope: l1.JournalEnvelope{
			ID: c.newID(), TraceID: string(admitted.RunID), Actor: daemonActor, Timestamp: c.cfg.Clock(),
		},
		Event: event,
	}
	if appendErr := tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry}); appendErr != nil {
		return appendErr
	}
	ingress, err := c.row(string(admitted.RunID), EventFactoryIngressAdmitted, name, map[string]any{
		fieldIngressKey: admitted.IngressKey, fieldRunID: string(admitted.RunID),
		fieldRequestID: string(admitted.FactoryRequest.RequestID), fieldFileSHA256: string(fileSHA),
	})
	if err != nil {
		return err
	}
	processing, err := c.row(string(admitted.RunID), EventRequestProcessing, name, map[string]any{
		fieldRunID: string(admitted.RunID), fieldRequestID: string(admitted.FactoryRequest.RequestID),
	})
	if err != nil {
		return err
	}
	if appendErr := tx.AppendInputs([]l1.JournalInput{ingress, processing}); appendErr != nil {
		return appendErr
	}
	c.cfg.Logger.Info(recordRunState, fieldRunID, string(admitted.RunID), "from", "queued", "to", "planning")
	return nil
}

func admissionFrom(admitted l0.AdmittedRun, parsed l0.ParsedRequestFile) AdmittedIngress {
	return AdmittedIngress{
		RunID: admitted.RunID, RequestID: admitted.FactoryRequest.RequestID,
		TraceID: string(admitted.RunID), RequestSHA256: admitted.FileSHA256,
		IngressKey: admitted.IngressKey, RequestJSON: admitted.RequestJSON, RunJSON: admitted.RunJSON,
		Parsed: parsed,
	}
}

func (c *RunController) refuse(ctx context.Context, name, traceID, event, reason string) {
	payload := map[string]any{fieldReasonCode: reason}
	if traceID != "" {
		payload[fieldTraceIDValue] = traceID
	}
	c.append(ctx, event, name, payload)
}

func (c *RunController) append(ctx context.Context, event, name string, payload map[string]any) {
	row, err := c.row(appendTrace(payload, name), event, name, payload)
	if err != nil {
		return
	}
	_, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{row})
	if err != nil {
		c.cfg.Logger.Error(recordRunRefused, fieldReasonCode, reasonAuditUnavailable, fieldEvent, event)
	}
}

// appendTrace keeps the request or run trace on a refusal row; a pre-admission warning uses the file name.
func appendTrace(payload map[string]any, fallback string) string {
	if trace, ok := payload[fieldTraceIDValue].(string); ok && trace != "" {
		return trace
	}
	if runID, ok := payload[fieldRunID].(string); ok && runID != "" {
		return runID
	}
	return fallback
}

func (c *RunController) row(traceID, event, target string, payload any) (l1.JournalInput, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return l1.JournalInput{}, err
	}
	return l1.JournalInput{
		ID: c.newID(), TraceID: traceID, Actor: daemonActor, ActionType: event, Target: &target,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}, nil
}

func (c *RunController) logRefused(runID leaf.RunID, reason string) {
	c.cfg.Logger.Error(recordRunRefused, fieldRunID, string(runID), fieldReasonCode, reason)
}

func (c *RunController) newID() string {
	id, err := c.cfg.NewID()
	if err != nil {
		return ""
	}
	return id
}

func parseRefusalEvent(err error) string {
	fileErr, ok := errors.AsType[*l0.RequestFileError](err)
	if !ok {
		return EventFileParseFailed
	}
	switch fileErr.Category {
	case l0.RequestFileErrorMissingTraceID:
		return EventFrontmatterMissingTraceID
	case l0.RequestFileErrorParseFailed:
		return EventFileParseFailed
	default:
		return EventFrontmatterInvalid
	}
}

func requestFileRefusal(err error) string {
	fileErr, ok := errors.AsType[*l0.RequestFileError](err)
	if !ok {
		return "frontmatter_invalid"
	}
	return fileErr.Category
}

func admitReason(err error) string {
	admitErr, ok := errors.AsType[*l0.AdmitError](err)
	if !ok {
		return "frontmatter_invalid"
	}
	return admitErr.Reason
}

func runPayload(runID, reason string) map[string]any {
	payload := map[string]any{fieldReasonCode: reason}
	if runID != "" {
		payload[fieldRunID] = runID
	}
	return payload
}
