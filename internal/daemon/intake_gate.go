package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventRequestQualityAssessed records the score that decides intake.
	EventRequestQualityAssessed = "request.quality_assessed"
	// EventRequestQualityGateFailed records an assessment that the provider path could not produce.
	EventRequestQualityGateFailed = "request.quality_gate.failed"
	// EventRequestQualityEnriched records an admitted request whose enrichment was stored.
	EventRequestQualityEnriched = "request.quality.enriched"
	recordRequestHeld           = "request.held"
	recordRequestRejected       = "request.rejected"
	reasonPending               = "clarification_pending"
	reasonRejected              = "quality_rejected"
	reasonExhausted             = "clarification_exhausted"
	reasonStateUnavailable      = "clarification_state_unavailable"
	reasonAssessmentUnavailable = "assessment_unavailable"
	causePromptTooLarge         = "prompt_too_large"
	causePromptInvalid          = "prompt_invalid"
	causeResponseInvalid        = "response_invalid"
	causeProviderError          = "provider_error"
	intakeCallSiteStep          = "intake"
	analysisCallSiteStep        = "request_analysis"
	analysisReviewCallIndex     = 1
	analysisMaxTokens           = int64(1500)
	analysisTemperature         = 0.0
	slotRequestEnriched         = "enriched"
	intakeEnrichmentCallIndex   = 1
)

var errIntakeStateChanged = errors.New("request clarification state changed during assessment")

// errExternalAssessmentUnavailable reports an external screen the gate could not assess.
var errExternalAssessmentUnavailable = errors.New("external intake assessment unavailable")

// IntakeRequest carries the body and the journal identity of one revision.
type IntakeRequest struct {
	RequestID  leaf.RequestID
	TraceID    string
	Body       string
	FileSHA256 leaf.Digest
	Round      int
}

// IntakeResult carries the assessment and its pre-admission decision.
type IntakeResult struct {
	Assessment   schemas.RequestQualityAssessment
	Outcome      l0.GateOutcome
	Questions    []l0.ClarificationQuestion
	Mode         leaf.QualityGateMode
	FailureCause string
	Unavailable  bool
	Exhausted    bool
	// Enrichment is the stored enriched body when the enrichment call succeeded.
	Enrichment string
}

// IntakeGate evaluates one revision before run admission.
type IntakeGate struct {
	cfg      schemas.QualityGateConfig
	provider ProviderBroker
}

// NewIntakeGate builds the configured gate. A disabled gate leaves admission unchanged.
func NewIntakeGate(cfg schemas.QualityGateConfig, provider ProviderBroker) *IntakeGate {
	if !cfg.Enabled {
		return nil
	}
	return &IntakeGate{cfg: cfg, provider: provider}
}

// Evaluate assesses one request revision and returns the pre-admission gate decision.
func (g *IntakeGate) Evaluate(ctx context.Context, in IntakeRequest) (IntakeResult, error) {
	switch g.cfg.Mode {
	case leaf.QualityGateHeuristic:
		return g.decide(ctx, l0.AssessHeuristic(in.Body, g.cfg.Thresholds), in)
	case leaf.QualityGateLLM:
		assessment, cause, ok := g.assess(ctx, in)
		if !ok {
			return g.unavailable(in, cause), nil
		}
		assessment.Metadata.Mode = leaf.QualityGateLLM
		return g.decide(ctx, assessment, in)
	case leaf.QualityGateHybrid:
		heuristic := l0.AssessHeuristic(in.Body, g.cfg.Thresholds)
		if heuristic.Score >= g.cfg.Thresholds.Proceed || heuristic.Score < g.cfg.Thresholds.Minimum {
			return g.decide(ctx, heuristic, in)
		}
		assessment, cause, ok := g.assess(ctx, in)
		if !ok {
			heuristic.Metadata.Mode = leaf.QualityGateLLM
			result, err := g.decide(ctx, heuristic, in)
			result.FailureCause = cause
			return result, err
		}
		assessment.Metadata.Mode = leaf.QualityGateLLM
		return g.decide(ctx, assessment, in)
	default:
		return IntakeResult{}, l0.ErrGateModeUnsupported
	}
}

func (g *IntakeGate) decide(
	ctx context.Context, assessment schemas.RequestQualityAssessment, in IntakeRequest,
) (IntakeResult, error) {
	outcome, err := l0.GateDecision(assessment, g.cfg)
	if err != nil {
		return IntakeResult{}, err
	}
	result := IntakeResult{Outcome: outcome, Assessment: assessment, Mode: g.cfg.Mode}
	if outcome == l0.GateEnrich {
		result.Enrichment = g.enrich(ctx, in, assessment)
	}
	if outcome == l0.GateClarify {
		result.Exhausted = in.Round > g.cfg.MaxClarificationRounds
		if !result.Exhausted {
			result.Questions = l0.ClarificationQuestions(assessment, in.Round)
		}
	}
	return result, nil
}

func (g *IntakeGate) unavailable(in IntakeRequest, cause string) IntakeResult {
	result := IntakeResult{
		Outcome: l0.GateClarify, Mode: g.cfg.Mode, FailureCause: cause, Unavailable: true,
	}
	if in.Round > g.cfg.MaxClarificationRounds {
		result.Exhausted = true
		return result
	}
	result.Questions = l0.ClarificationQuestions(schemas.RequestQualityAssessment{}, in.Round)
	return result
}

// assess makes the admitted quality-assessment call and parses its strict response.
func (g *IntakeGate) assess(
	ctx context.Context, in IntakeRequest,
) (schemas.RequestQualityAssessment, string, bool) {
	prompt := l0.AssessorPrompt(in.Body)
	if !utf8.ValidString(prompt) || prompt == "" {
		return schemas.RequestQualityAssessment{}, causePromptInvalid, false
	}
	if len(prompt) > leaf.MaxPlanningPromptBytes {
		return schemas.RequestQualityAssessment{}, causePromptTooLarge, false
	}
	if g.provider == nil {
		return schemas.RequestQualityAssessment{}, causeProviderError, false
	}
	completion, err := g.provider.Complete(ctx, AdmittedCompletion{
		AttemptID: intakeAttemptID(in),
		TraceID:   in.TraceID, Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		CallSite: &attempt.CallSite{ScenarioID: string(in.RequestID), StepID: intakeCallSiteStep},
		Task:     AttemptTaskQualityAssessment, Classification: leaf.DataClassificationInternal,
	})
	if err != nil {
		return schemas.RequestQualityAssessment{}, providerFailureCause(err), false
	}
	assessment, err := l0.ParseAssessorResponse(completion.Content)
	if err != nil {
		return schemas.RequestQualityAssessment{}, causeResponseInvalid, false
	}
	return assessment, "", true
}

// enrich makes the admitted enrichment call. A refused, empty or oversized result keeps the original request.
func (g *IntakeGate) enrich(
	ctx context.Context, in IntakeRequest, assessment schemas.RequestQualityAssessment,
) string {
	prompt := l0.EnricherPrompt(in.Body, assessment.Issues)
	if !utf8.ValidString(prompt) || prompt == "" || len(prompt) > leaf.MaxPlanningPromptBytes || g.provider == nil {
		return ""
	}
	completion, err := g.provider.Complete(ctx, AdmittedCompletion{
		AttemptID: intakeAttemptID(in),
		TraceID:   in.TraceID, Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		CallSite: &attempt.CallSite{
			ScenarioID: string(in.RequestID), StepID: intakeCallSiteStep, CallIndex: intakeEnrichmentCallIndex,
		},
		Task: AttemptTaskEnrichment, Classification: leaf.DataClassificationInternal,
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(completion.Content)
}

func intakeAttemptID(in IntakeRequest) string {
	return "intake-" + string(in.RequestID) + "-" + strconv.Itoa(in.Round)
}

func providerFailureCause(err error) string {
	if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
		if reason := string(refusal.Reason()); reason != "" {
			return reason
		}
	}
	return causeProviderError
}

func bodyDigest(body string) leaf.Digest {
	sum := sha256.Sum256([]byte(body))
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func lineCount(text string) int {
	trimmed := strings.TrimRight(text, "\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

type assessmentRecord struct {
	RequestID      leaf.RequestID                       `json:"request_id"`
	Score          int                                  `json:"score"`
	Recommendation schemas.RequestQualityRecommendation `json:"recommendation"`
	IssueCount     int                                  `json:"issueCount"`
	Mode           leaf.QualityGateMode                 `json:"mode"`
}

type qualityGateFailure struct {
	RequestID  leaf.RequestID `json:"request_id"`
	FileSHA256 leaf.Digest    `json:"file_sha256"`
	Round      int            `json:"round"`
	Reason     string         `json:"reason"`
	Cause      string         `json:"cause,omitempty"`
}

type enrichmentDiff struct {
	OriginalBytes int `json:"original_bytes"`
	EnrichedBytes int `json:"enriched_bytes"`
	OriginalLines int `json:"original_lines"`
	EnrichedLines int `json:"enriched_lines"`
}

type enrichmentRecord struct {
	RequestID      leaf.RequestID `json:"request_id"`
	FileSHA256     leaf.Digest    `json:"file_sha256"`
	Round          int            `json:"round"`
	OriginalSHA256 leaf.Digest    `json:"original_sha256"`
	EnrichedSHA256 leaf.Digest    `json:"enriched_sha256"`
	Diff           enrichmentDiff `json:"diff"`
}

type skippedRevision struct {
	RequestID  leaf.RequestID `json:"request_id"`
	FileSHA256 leaf.Digest    `json:"file_sha256"`
	Reason     string         `json:"reason"`
}

type intakeState struct {
	admitted      bool
	clarification l1.RequestClarificationState
}

func readIntakeState(tx l1.JournalTx, in IntakeRequest) (intakeState, error) {
	events, err := tx.RunEvents(leaf.RunID(in.TraceID))
	if err != nil || len(events) > 0 {
		return intakeState{admitted: len(events) > 0}, err
	}
	state, err := tx.RequestClarification(in.RequestID, leaf.RunID(in.TraceID))
	return intakeState{clarification: state}, err
}

func (state intakeState) skipReason(digest leaf.Digest) string {
	if state.clarification.Digest != digest {
		return ""
	}
	switch state.clarification.Outcome {
	case l1.ClarificationHeld:
		return reasonPending
	case l1.ClarificationRejected:
		return reasonRejected
	case l1.ClarificationExhausted:
		return reasonExhausted
	default:
		return ""
	}
}

func (c *RunController) intakeSnapshot(ctx context.Context, in IntakeRequest, name string) (intakeState, error) {
	var state intakeState
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		var readErr error
		state, readErr = readIntakeState(tx, in)
		if readErr != nil {
			return readErr
		}
		return c.skipRevision(tx, in, name, state)
	})
	return state, err
}

func (c *RunController) skipRevision(tx l1.JournalTx, in IntakeRequest, name string, state intakeState) error {
	reason := state.skipReason(in.FileSHA256)
	if reason == "" {
		return nil
	}
	row, err := c.row(in.TraceID, EventRequestSkipped, name, skippedRevision{in.RequestID, in.FileSHA256, reason})
	if err != nil {
		return err
	}
	return tx.AppendInputs([]l1.JournalInput{row})
}

// screenedIntake carries the write-once request slots of one admitted run.
type screenedIntake struct {
	Quality    schemas.RequestQualityAssessment
	Enrichment string
}

// screenIntake evaluates outside the writer transaction. The second read prevents a stale hold.
// An external screen that the gate cannot assess commits no row and returns
// errExternalAssessmentUnavailable, so the caller retries the same event.
func (c *RunController) screenIntake(
	ctx context.Context, in IntakeRequest, name string, warnings []string, external bool,
) (*screenedIntake, bool, error) {
	state, err := c.intakeSnapshot(ctx, in, name)
	if err != nil || state.admitted || state.skipReason(in.FileSHA256) != "" {
		return nil, state.admitted, err
	}
	in.Round = state.clarification.AnsweredRounds + 1
	result, err := c.cfg.Gate.Evaluate(ctx, in)
	if err != nil {
		return nil, false, err
	}
	if external && (result.Unavailable || result.FailureCause != "") {
		c.cfg.Logger.Warn(EventRequestQualityGateFailed, fieldRequestID, string(in.RequestID),
			fieldFileSHA256, string(in.FileSHA256), "round", in.Round,
			fieldReasonCode, reasonAssessmentUnavailable, fieldCause, result.FailureCause)
		if result.FailureCause != "" {
			return nil, false, fmt.Errorf("%w: %s", errExternalAssessmentUnavailable, result.FailureCause)
		}
		return nil, false, errExternalAssessmentUnavailable
	}
	result.Assessment.Metadata.AssessedAt = c.cfg.Clock().UTC().Format(time.RFC3339Nano)
	current, err := c.commitAssessment(ctx, in, name, state, result, warnings)
	if err != nil || current.admitted || current.skipReason(in.FileSHA256) != "" {
		return nil, current.admitted, err
	}
	event, reason := result.stop()
	if event == "" {
		return &screenedIntake{Quality: result.Assessment, Enrichment: result.Enrichment}, true, nil
	}
	logger := c.cfg.Logger.With(fieldRequestID, string(in.RequestID), fieldFileSHA256, string(in.FileSHA256),
		"round", in.Round, fieldReasonCode, reason)
	if event == l1.ActionRequestClarificationRequested {
		logger.Info(recordRequestHeld)
	} else {
		logger.Info(recordRequestRejected)
	}
	return nil, false, nil
}

func (c *RunController) commitAssessment(
	ctx context.Context, in IntakeRequest, name string, state intakeState, result IntakeResult, warnings []string,
) (intakeState, error) {
	var current intakeState
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		var readErr error
		current, readErr = readIntakeState(tx, in)
		if readErr != nil || current.admitted {
			return readErr
		}
		if current.skipReason(in.FileSHA256) != "" {
			return c.skipRevision(tx, in, name, current)
		}
		before, after := state.clarification, current.clarification
		if before.Digest != after.Digest || before.AnsweredRounds != after.AnsweredRounds ||
			before.Outcome != after.Outcome {
			return errIntakeStateChanged
		}
		event, _ := result.stop()
		return c.recordAssessment(tx, in, name, result, event, warnings)
	})
	return current, err
}

func (r IntakeResult) stop() (event, reason string) {
	switch {
	case r.Exhausted:
		return l1.ActionRequestClarificationExhausted, reasonExhausted
	case r.Outcome == l0.GateClarify:
		return l1.ActionRequestClarificationRequested, reasonPending
	case r.Outcome == l0.GateBlock:
		return l1.ActionRequestQualityRejected, reasonRejected
	default:
		return "", ""
	}
}

func (c *RunController) recordAssessment(
	tx l1.JournalTx, in IntakeRequest, name string, result IntakeResult, event string, warnings []string,
) error {
	var rows []l1.JournalInput
	if result.FailureCause != "" {
		failure, err := c.row(in.TraceID, EventRequestQualityGateFailed, name, qualityGateFailure{
			RequestID: in.RequestID, FileSHA256: in.FileSHA256, Round: in.Round,
			Reason: reasonAssessmentUnavailable, Cause: result.FailureCause,
		})
		if err != nil {
			return err
		}
		rows = append(rows, failure)
	}
	for _, warning := range warnings {
		warningRow, encodeErr := c.row(in.TraceID, warning, name, runPayload("", warning))
		if encodeErr != nil {
			return encodeErr
		}
		rows = append(rows, warningRow)
	}
	if !result.Unavailable {
		assessment := result.Assessment
		row, err := c.row(in.TraceID, EventRequestQualityAssessed, name, assessmentRecord{
			RequestID: in.RequestID, Score: assessment.Score, Recommendation: assessment.Recommendation,
			IssueCount: len(assessment.Issues), Mode: result.Mode,
		})
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}
	if result.Enrichment != "" {
		enriched, err := c.row(in.TraceID, EventRequestQualityEnriched, name, enrichmentRecord{
			RequestID: in.RequestID, FileSHA256: in.FileSHA256, Round: in.Round,
			OriginalSHA256: bodyDigest(in.Body), EnrichedSHA256: bodyDigest(result.Enrichment),
			Diff: enrichmentDiff{
				OriginalBytes: len(in.Body), EnrichedBytes: len(result.Enrichment),
				OriginalLines: lineCount(in.Body), EnrichedLines: lineCount(result.Enrichment),
			},
		})
		if err != nil {
			return err
		}
		rows = append(rows, enriched)
	}
	if event != "" {
		decision, encodeErr := c.row(in.TraceID, event, name, l1.RequestClarificationRecord{
			RequestID: in.RequestID, FileSHA256: in.FileSHA256, Round: in.Round, Questions: result.Questions,
		})
		if encodeErr != nil {
			return encodeErr
		}
		rows = append(rows, decision)
	}
	return tx.AppendInputs(rows)
}

// storedIntake returns the request slots that an earlier attempt of the same request revision published.
// A nil result means the gate must screen the request.
func storedIntake(ctx context.Context, run *l1.RunDirectory, requestJSON []byte) (*screenedIntake, error) {
	ingress, found, err := readRequestSlot(ctx, run, "ingress")
	if err != nil || !found || !bytes.Equal(ingress, requestJSON) {
		return nil, err
	}
	raw, found, err := readRequestSlot(ctx, run, "quality")
	if err != nil || !found {
		return nil, err
	}
	quality, err := schemas.DecodeRequestQualityAssessment(raw)
	if err != nil {
		return nil, err
	}
	enriched, _, err := readRequestSlot(ctx, run, slotRequestEnriched)
	if err != nil {
		return nil, err
	}
	return &screenedIntake{Quality: quality, Enrichment: string(enriched)}, nil
}

func readRequestSlot(
	ctx context.Context, run *l1.RunDirectory, name string,
) (raw []byte, found bool, err error) {
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, name)
	if err != nil {
		return nil, false, err
	}
	raw, err = run.ReadRunContent(ctx, slot)
	if cause, ok := errors.AsType[*l1.RunDirectoryError](err); ok && cause.Category == l1.RunErrorMissing {
		return nil, false, nil
	}
	return raw, err == nil, err
}

func publishQuality(ctx context.Context, run *l1.RunDirectory, assessment schemas.RequestQualityAssessment) error {
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, "quality")
	if err != nil {
		return err
	}
	raw, err := schemas.EncodeRequestQualityAssessment(assessment)
	if err != nil {
		return err
	}
	_, err = run.PublishRunContent(ctx, slot, raw)
	return err
}
