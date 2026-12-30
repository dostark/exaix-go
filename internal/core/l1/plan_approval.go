package l1

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planApprovalOutcomeApproved      = "approved"
	planApprovalViaCLI               = "cli"
	planApprovalBaseRevisionMaxBytes = 128
	planFieldAlias                   = "alias"
	planFieldTraceID                 = "trace_id"
)

// PlanApprovalState is the durable payload of one committed plan.approved row.
type PlanApprovalState struct {
	RunID            leaf.RunID      `json:"run_id"`
	TraceID          string          `json:"trace_id"`
	ReplayRequestID  string          `json:"replay_request_id"`
	RequestID        leaf.RequestID  `json:"request_id"`
	PlanDigest       leaf.Digest     `json:"plan_digest"`
	ValidationDigest leaf.Digest     `json:"validation_digest"`
	RepositoryID     leaf.ResourceID `json:"repository_id"`
	PortalGeneration uint64          `json:"portal_generation"`
	BaseRevision     string          `json:"base_revision"`
	ApprovalGrantID  leaf.GrantID    `json:"approval_grant_id"`
	ApprovedBy       leaf.SubjectID  `json:"approved_by"`
	ApprovedAt       string          `json:"approved_at"`
	Outcome          string          `json:"outcome"`
	Via              string          `json:"via"`
}

// DecodePlanApprovalState decodes one plan.approved payload under limits and strict keys.
func DecodePlanApprovalState(raw []byte, limits schemas.Limits) (PlanApprovalState, error) {
	var state PlanApprovalState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PlanApprovalState{}, err
	}
	if err := validatePlanApprovalState(state); err != nil {
		return PlanApprovalState{}, err
	}
	return state, nil
}

func validatePlanApprovalState(state PlanApprovalState) error {
	if err := validatePlanApprovalIdentity(state); err != nil {
		return err
	}
	if err := validatePlanApprovalBinding(state); err != nil {
		return err
	}
	return validatePlanApprovalOutcome(state)
}

func validatePlanApprovalIdentity(state PlanApprovalState) error {
	if _, err := leaf.ParseRunID(string(state.RunID)); err != nil {
		return invalidDecodedField("run_id")
	}
	if state.TraceID != string(state.RunID) {
		return invalidDecodedField(planFieldTraceID)
	}
	if _, err := leaf.ParseRequestID(state.ReplayRequestID); err != nil {
		return invalidDecodedField("replay_request_id")
	}
	if _, err := leaf.ParseRequestID(string(state.RequestID)); err != nil {
		return invalidDecodedField("request_id")
	}
	return nil
}

func validatePlanApprovalBinding(state PlanApprovalState) error {
	if _, err := leaf.ParseDigest(string(state.PlanDigest)); err != nil {
		return invalidDecodedField("plan_digest")
	}
	if _, err := leaf.ParseDigest(string(state.ValidationDigest)); err != nil {
		return invalidDecodedField("validation_digest")
	}
	if _, err := leaf.ParseResourceID(string(state.RepositoryID)); err != nil {
		return invalidDecodedField("repository_id")
	}
	if state.PortalGeneration == 0 {
		return invalidDecodedField("portal_generation")
	}
	if state.BaseRevision == "" || len(state.BaseRevision) > planApprovalBaseRevisionMaxBytes {
		return invalidDecodedField("base_revision")
	}
	if _, err := leaf.ParseGrantID(string(state.ApprovalGrantID)); err != nil {
		return invalidDecodedField("approval_grant_id")
	}
	return nil
}

func validatePlanApprovalOutcome(state PlanApprovalState) error {
	if _, err := leaf.ParseSubjectID(string(state.ApprovedBy)); err != nil {
		return invalidDecodedField("approved_by")
	}
	if !validPlanApprovalTimestamp(state.ApprovedAt) {
		return invalidDecodedField("approved_at")
	}
	if state.Outcome != planApprovalOutcomeApproved {
		return invalidDecodedField("outcome")
	}
	if state.Via != planApprovalViaCLI {
		return invalidDecodedField("via")
	}
	return nil
}

func validPlanApprovalTimestamp(raw string) bool {
	parsed, err := time.Parse(journalTimeLayout, raw)
	return err == nil && parsed.UTC().Format(journalTimeLayout) == raw
}

// PortalSubmissionState is the strict payload of one request.portal.bound row.
type PortalSubmissionState struct {
	Alias            string       `json:"alias"`
	Portal           string       `json:"portal,omitempty"`
	Generation       uint64       `json:"generation"`
	GrantID          leaf.GrantID `json:"grant_id"`
	ExpiresAt        time.Time    `json:"expires_at"`
	FileSHA256       leaf.Digest  `json:"file_sha256"`
	Created          string       `json:"created,omitempty"`
	PeerUID          *uint32      `json:"peer_uid,omitempty"`
	RequestID        string       `json:"request_id"`
	TraceID          string       `json:"trace_id"`
	SubmittedBaseSHA string       `json:"submitted_base_sha,omitempty"`
}

// DecodePortalSubmissionState decodes one request.portal.bound payload under limits and strict keys.
func DecodePortalSubmissionState(
	raw []byte, limits schemas.Limits,
) (PortalSubmissionState, error) {
	var state PortalSubmissionState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PortalSubmissionState{}, err
	}
	if err := validatePortalSubmissionState(&state); err != nil {
		return PortalSubmissionState{}, err
	}
	return state, nil
}

func validatePortalSubmissionState(state *PortalSubmissionState) error {
	if err := normalizePortalSubmissionAlias(state); err != nil {
		return err
	}
	if err := validatePortalSubmissionFields(state); err != nil {
		return err
	}
	return validatePortalSubmissionBase(state)
}

func normalizePortalSubmissionAlias(state *PortalSubmissionState) error {
	if state.Alias == "" && state.Portal == "" {
		return invalidDecodedField(planFieldAlias)
	}
	if state.Alias != "" && state.Portal != "" && state.Alias != state.Portal {
		return invalidDecodedField("portal")
	}
	if state.Alias == "" {
		state.Alias = state.Portal
	}
	if !validPortalStateAlias(state.Alias) {
		return invalidDecodedField(planFieldAlias)
	}
	return nil
}

func validatePortalSubmissionFields(state *PortalSubmissionState) error {
	if state.Generation == 0 {
		return invalidDecodedField("generation")
	}
	if _, err := leaf.ParseGrantID(string(state.GrantID)); err != nil {
		return invalidDecodedField("grant_id")
	}
	if state.ExpiresAt.IsZero() {
		return invalidDecodedField("expires_at")
	}
	if _, err := leaf.ParseDigest(string(state.FileSHA256)); err != nil {
		return invalidDecodedField("file_sha256")
	}
	if _, err := leaf.ParseRequestID(state.RequestID); err != nil {
		return invalidDecodedField("request_id")
	}
	if _, err := leaf.ParseRunID(state.TraceID); err != nil {
		return invalidDecodedField(planFieldTraceID)
	}
	return nil
}

func validatePortalSubmissionBase(state *PortalSubmissionState) error {
	if state.SubmittedBaseSHA != "" && !validSubmittedBaseSHA(state.SubmittedBaseSHA) {
		return invalidDecodedField("submitted_base_sha")
	}
	return nil
}

func validSubmittedBaseSHA(raw string) bool {
	if len(raw) != 40 && len(raw) != 64 {
		return false
	}
	zero := strings.Repeat("0", len(raw))
	if raw == zero {
		return false
	}
	for index := range len(raw) {
		c := raw[index]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validPortalStateAlias(alias string) bool {
	_, err := leaf.ParseResourceID(alias)
	return err == nil
}

func invalidDecodedField(field string) error {
	return &schemas.ValidationError{Issues: []schemas.Issue{{
		Path: schemas.Path{}.Append(schemas.KeySeg(field)), Code: schemas.IssueInvalidValue,
		Message: "invalid " + field,
	}}}
}

// ErrStepNotPending reports a step that the persisted progress does not select for a round.
var ErrStepNotPending = errors.New("step_not_pending")

// StepProgress is the durable execution progress of one run.
type StepProgress struct {
	Committed             int
	CommittedRound        int
	Round                 int
	Head                  string
	Tree                  string
	AttemptID             string
	AttemptStep           int
	AttemptRound          int
	TerminalAttemptID     string
	TerminalAttemptAction string
	TerminalAttemptReason string
	HeldAttemptID         string
	HeldAttemptReason     string
	HeldAttemptStep       int
	HeldAttemptRound      int
	PendingStep           int
	PendingRound          int
	RunBase               string // commit of the earliest base export in the run
	ExportedBase          string // commit of the latest base export
	EffectIntent          *schemas.EffectIntent
	EffectStatus          leaf.EffectStatus
	// FixIterations is the folded count of committed execution.step.failed rows of the run.
	FixIterations int
}

// NextRound returns the next effect round of step: 1 for the next uncommitted step and
// progress.Round+1 for the last committed step. Any other step is refused.
func NextRound(progress StepProgress, step int) (int, error) {
	if step < 1 {
		return 0, ErrStepNotPending
	}
	if step == progress.Committed+1 {
		return 1, nil
	}
	if progress.Committed > 0 && step == progress.Committed && progress.Round >= 1 {
		return progress.Round + 1, nil
	}
	return 0, ErrStepNotPending
}

// StepProgressReader reads the durable execution progress of one run.
type StepProgressReader interface {
	RunStepProgress(ctx context.Context, runID leaf.RunID) (StepProgress, error)
}

// RunStateScanner lists runs by folded state and reads their transition events.
type RunStateScanner interface {
	RunStateReader
	// NonTerminalRuns lists runs whose latest folded state is not terminal, in run-ID order.
	NonTerminalRuns(ctx context.Context) ([]leaf.RunID, error)
}

// ApprovalRunScanner lists approved runs whose latest state is awaiting_plan_approval.
type ApprovalRunScanner interface {
	ApprovedUnexecutedRuns(ctx context.Context) ([]leaf.RunID, error)
}

// RunStateReader reads the stored Factory transition events of one run.
type RunStateReader interface {
	RunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error)
}

// ApprovalReader reads committed plan decisions, plan revisions, and plan approvals.
type ApprovalReader interface {
	PlanApprovalByRun(ctx context.Context, runID leaf.RunID) (PlanApprovalState, bool, error)
	PlanApprovalByRequestID(ctx context.Context, requestID string) (PlanApprovalState, bool, error)
	PlanDecisionReader
	PlanRevisionReader
}

// PortalSubmissionReader reads the latest committed request.portal.bound row by trace.
type PortalSubmissionReader interface {
	PortalSubmissionByTrace(ctx context.Context, trace string) (PortalSubmissionState, bool, error)
}

// PlanApprovalReader reads committed run transition events, plan approvals, and portal submissions.
type PlanApprovalReader interface {
	RunStateReader
	ApprovalReader
	PortalSubmissionReader
}
