package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventRequestQualityAssessed records the score that decides intake.
	EventRequestQualityAssessed = "request.quality_assessed"
	recordRequestHeld           = "request.held"
	recordRequestRejected       = "request.rejected"
	reasonPending               = "clarification_pending"
	reasonRejected              = "quality_rejected"
	reasonExhausted             = "clarification_exhausted"
	reasonStateUnavailable      = "clarification_state_unavailable"
)

var errIntakeStateChanged = errors.New("request clarification state changed during assessment")

// IntakeGate evaluates one revision before run admission.
type IntakeGate interface {
	Evaluate(context.Context, IntakeRequest) (IntakeResult, error)
}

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
	Assessment     schemas.RequestQualityAssessment
	Outcome        l0.GateOutcome
	Questions      []l0.ClarificationQuestion
	Mode           leaf.QualityGateMode
	FallbackReason string
	Exhausted      bool
}

type heuristicGate struct{ cfg schemas.QualityGateConfig }

// NewIntakeGate builds the configured gate. A disabled gate leaves admission unchanged.
func NewIntakeGate(cfg schemas.QualityGateConfig) IntakeGate {
	if !cfg.Enabled {
		return nil
	}
	return heuristicGate{cfg: cfg}
}

func (g heuristicGate) Evaluate(_ context.Context, in IntakeRequest) (IntakeResult, error) {
	assessment := l0.AssessHeuristic(in.Body, g.cfg.Thresholds)
	outcome, err := l0.GateDecision(assessment, g.cfg)
	if err != nil {
		return IntakeResult{}, err
	}
	result := IntakeResult{Outcome: outcome, Assessment: assessment, Mode: g.cfg.Mode}
	if g.cfg.Mode != leaf.QualityGateHeuristic {
		result.FallbackReason = "llm_unavailable"
	}
	if outcome == l0.GateClarify {
		result.Exhausted = in.Round > g.cfg.MaxClarificationRounds
		if !result.Exhausted {
			result.Questions = l0.ClarificationQuestions(assessment, in.Round)
		}
	}
	return result, nil
}

type assessmentRecord struct {
	RequestID      leaf.RequestID                       `json:"request_id"`
	Score          int                                  `json:"score"`
	Recommendation schemas.RequestQualityRecommendation `json:"recommendation"`
	IssueCount     int                                  `json:"issueCount"`
	Mode           leaf.QualityGateMode                 `json:"mode"`
	FallbackReason string                               `json:"fallback_reason,omitempty"`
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
	state, err := tx.RequestClarification(in.RequestID)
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

// screenIntake evaluates outside the writer transaction. The second read prevents a stale hold.
func (c *RunController) screenIntake(
	ctx context.Context, in IntakeRequest, name string, warnings []string,
) (*schemas.RequestQualityAssessment, bool, error) {
	state, err := c.intakeSnapshot(ctx, in, name)
	if err != nil || state.admitted || state.skipReason(in.FileSHA256) != "" {
		return nil, state.admitted, err
	}
	in.Round = state.clarification.AnsweredRounds + 1
	result, err := c.cfg.Gate.Evaluate(ctx, in)
	if err != nil {
		return nil, false, err
	}
	result.Assessment.Metadata.AssessedAt = c.cfg.Clock().UTC().Format(time.RFC3339Nano)
	current, err := c.commitAssessment(ctx, in, name, state, result, warnings)
	if err != nil || current.admitted || current.skipReason(in.FileSHA256) != "" {
		return nil, current.admitted, err
	}
	event, reason := result.stop()
	if event == "" {
		return &result.Assessment, true, nil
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
	assessment := result.Assessment
	row, err := c.row(in.TraceID, EventRequestQualityAssessed, name, assessmentRecord{
		in.RequestID, assessment.Score, assessment.Recommendation, len(assessment.Issues),
		result.Mode, result.FallbackReason,
	})
	if err != nil {
		return err
	}
	var rows []l1.JournalInput
	for _, warning := range warnings {
		warningRow, encodeErr := c.row(in.TraceID, warning, name, runPayload("", warning))
		if encodeErr != nil {
			return encodeErr
		}
		rows = append(rows, warningRow)
	}
	rows = append(rows, row)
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

// publishQuality reuses the recorded assessment time if a previous admission rolled back.
// PublishRunContent verifies that all other assessment bytes still match the immutable slot.
func publishQuality(ctx context.Context, run *l1.RunDirectory, assessment schemas.RequestQualityAssessment) error {
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, "quality")
	if err != nil {
		return err
	}
	raw, err := run.ReadRunContent(ctx, slot)
	if err == nil {
		var saved struct {
			Metadata struct {
				AssessedAt string `json:"assessedAt"`
			} `json:"metadata"`
		}
		if decodeErr := json.Unmarshal(raw, &saved); decodeErr != nil {
			return decodeErr
		}
		assessment.Metadata.AssessedAt = saved.Metadata.AssessedAt
	} else if cause, ok := errors.AsType[*l1.RunDirectoryError](err); !ok || cause.Category != l1.RunErrorMissing {
		return err
	}
	raw, err = schemas.EncodeRequestQualityAssessment(assessment)
	if err != nil {
		return err
	}
	_, err = run.PublishRunContent(ctx, slot, raw)
	return err
}
