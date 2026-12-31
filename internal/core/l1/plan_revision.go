package l1

import (
	"context"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// PlanSlotItemPrefix starts the item name of one immutable plan revision slot.
	PlanSlotItemPrefix = "plan-v"
	// MaxPlanRevisions is the most plan revisions one run stores.
	MaxPlanRevisions = 3
	// MaxPlanFeedbackBytes bounds the feedback of one plan.revised row.
	MaxPlanFeedbackBytes = 2048
	// MaxPlanReasonBytes bounds the optional reason of one plan.rejected row.
	MaxPlanReasonBytes = 512
	// PlanOperationApprove is the operation name of a stale plan digest refusal during approve.
	PlanOperationApprove = "plan.approve"
	// PlanOperationReject is the operation name of a stale plan digest refusal during reject.
	PlanOperationReject = "plan.reject"
	// PlanOperationRevise is the operation name of a stale plan digest refusal during revise.
	PlanOperationRevise = "plan.revise"
)

// PlanSlotItemForRevision returns the slot item name of one plan revision.
func PlanSlotItemForRevision(revision int) (string, error) {
	if !validPlanRevision(revision) {
		return "", &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	return PlanSlotItemPrefix + strconv.Itoa(revision), nil
}

func validPlanRevision(revision int) bool {
	return revision >= 1 && revision <= MaxPlanRevisions
}

func validPlanSlotItem(item string) bool {
	suffix, ok := strings.CutPrefix(item, PlanSlotItemPrefix)
	if !ok || suffix == "" {
		return false
	}
	revision, err := strconv.Atoi(suffix)
	return err == nil && strconv.Itoa(revision) == suffix && validPlanRevision(revision)
}

// PlanRevisionState is the strict payload of one plan.parsed or plan.created row.
type PlanRevisionState struct {
	RunID        leaf.RunID  `json:"run_id"`
	PlanDigest   leaf.Digest `json:"plan_digest"`
	PlanRevision int         `json:"plan_revision"`
}

// DecodePlanRevisionState decodes one plan revision payload under limits and strict keys.
func DecodePlanRevisionState(raw []byte, limits schemas.Limits) (PlanRevisionState, error) {
	var state PlanRevisionState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PlanRevisionState{}, err
	}
	if err := validatePlanRevisionState(state); err != nil {
		return PlanRevisionState{}, err
	}
	return state, nil
}

func validatePlanRevisionState(state PlanRevisionState) error {
	if _, err := leaf.ParseRunID(string(state.RunID)); err != nil {
		return invalidDecodedField("run_id")
	}
	if _, err := leaf.ParseDigest(string(state.PlanDigest)); err != nil {
		return invalidDecodedField("plan_digest")
	}
	if !validPlanRevision(state.PlanRevision) {
		return invalidDecodedField("plan_revision")
	}
	return nil
}

// PlanRejectedState is the strict payload of one plan.rejected row.
type PlanRejectedState struct {
	RunID           leaf.RunID     `json:"run_id"`
	RequestID       leaf.RequestID `json:"request_id"`
	ReplayRequestID string         `json:"replay_request_id"`
	PlanDigest      leaf.Digest    `json:"plan_digest"`
	PlanRevision    int            `json:"plan_revision"`
	RejectedBy      leaf.SubjectID `json:"rejected_by"`
	RejectedAt      string         `json:"rejected_at"`
	Reason          string         `json:"reason,omitempty"`
}

// DecodePlanRejectedState decodes one plan.rejected payload under limits and strict keys.
func DecodePlanRejectedState(raw []byte, limits schemas.Limits) (PlanRejectedState, error) {
	var state PlanRejectedState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PlanRejectedState{}, err
	}
	if err := validatePlanDecisionCommon(state.RunID, state.RequestID, state.ReplayRequestID,
		state.PlanDigest, state.PlanRevision); err != nil {
		return PlanRejectedState{}, err
	}
	if _, err := leaf.ParseSubjectID(string(state.RejectedBy)); err != nil {
		return PlanRejectedState{}, invalidDecodedField("rejected_by")
	}
	if !validPlanDecisionTimestamp(state.RejectedAt) {
		return PlanRejectedState{}, invalidDecodedField("rejected_at")
	}
	if state.Reason != "" && !validPlanText(state.Reason, MaxPlanReasonBytes) {
		return PlanRejectedState{}, invalidDecodedField("reason")
	}
	return state, nil
}

// PlanRevisedState is the strict payload of one plan.revised row.
type PlanRevisedState struct {
	RunID           leaf.RunID     `json:"run_id"`
	RequestID       leaf.RequestID `json:"request_id"`
	ReplayRequestID string         `json:"replay_request_id"`
	PlanDigest      leaf.Digest    `json:"plan_digest"`
	PlanRevision    int            `json:"plan_revision"`
	RevisedBy       leaf.SubjectID `json:"revised_by"`
	RevisedAt       string         `json:"revised_at"`
	Feedback        string         `json:"feedback"`
}

// DecodePlanRevisedState decodes one plan.revised payload under limits and strict keys.
func DecodePlanRevisedState(raw []byte, limits schemas.Limits) (PlanRevisedState, error) {
	var state PlanRevisedState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PlanRevisedState{}, err
	}
	if err := validatePlanDecisionCommon(state.RunID, state.RequestID, state.ReplayRequestID,
		state.PlanDigest, state.PlanRevision); err != nil {
		return PlanRevisedState{}, err
	}
	if _, err := leaf.ParseSubjectID(string(state.RevisedBy)); err != nil {
		return PlanRevisedState{}, invalidDecodedField("revised_by")
	}
	if !validPlanDecisionTimestamp(state.RevisedAt) {
		return PlanRevisedState{}, invalidDecodedField("revised_at")
	}
	if !validPlanText(state.Feedback, MaxPlanFeedbackBytes) {
		return PlanRevisedState{}, invalidDecodedField("feedback")
	}
	return state, nil
}

// PlanDigestStaleState is the strict payload of one plan.digest_stale audit row.
type PlanDigestStaleState struct {
	RunID               leaf.RunID     `json:"run_id"`
	RequestID           leaf.RequestID `json:"request_id"`
	ReplayRequestID     string         `json:"replay_request_id"`
	Operation           string         `json:"operation"`
	PresentedPlanDigest leaf.Digest    `json:"presented_plan_digest"`
	CurrentPlanDigest   leaf.Digest    `json:"current_plan_digest"`
	CurrentPlanRevision int            `json:"current_plan_revision"`
	RefusedAt           string         `json:"refused_at"`
}

// DecodePlanDigestStaleState decodes one plan.digest_stale payload under limits and strict keys.
func DecodePlanDigestStaleState(raw []byte, limits schemas.Limits) (PlanDigestStaleState, error) {
	var state PlanDigestStaleState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return PlanDigestStaleState{}, err
	}
	if err := validatePlanDecisionCommon(state.RunID, state.RequestID, state.ReplayRequestID,
		state.PresentedPlanDigest, state.CurrentPlanRevision); err != nil {
		return PlanDigestStaleState{}, err
	}
	switch state.Operation {
	case PlanOperationApprove, PlanOperationReject, PlanOperationRevise:
	default:
		return PlanDigestStaleState{}, invalidDecodedField("operation")
	}
	if _, err := leaf.ParseDigest(string(state.CurrentPlanDigest)); err != nil {
		return PlanDigestStaleState{}, invalidDecodedField("current_plan_digest")
	}
	if !validPlanDecisionTimestamp(state.RefusedAt) {
		return PlanDigestStaleState{}, invalidDecodedField("refused_at")
	}
	return state, nil
}

func validatePlanDecisionCommon(
	runID leaf.RunID, requestID leaf.RequestID, replayRequestID string,
	planDigest leaf.Digest, revision int,
) error {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return invalidDecodedField("run_id")
	}
	if _, err := leaf.ParseRequestID(string(requestID)); err != nil {
		return invalidDecodedField("request_id")
	}
	if _, err := leaf.ParseRequestID(replayRequestID); err != nil {
		return invalidDecodedField("replay_request_id")
	}
	if _, err := leaf.ParseDigest(string(planDigest)); err != nil {
		return invalidDecodedField("plan_digest")
	}
	if !validPlanRevision(revision) {
		return invalidDecodedField("plan_revision")
	}
	return nil
}

func validPlanDecisionTimestamp(raw string) bool {
	return validPlanApprovalTimestamp(raw)
}

func validPlanText(text string, maxBytes int) bool {
	if text == "" || len(text) > maxBytes || !utf8.ValidString(text) {
		return false
	}
	for _, r := range text {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}

// PlanDecision is one committed plan gate decision row found by replay request id.
type PlanDecision struct {
	Action   string
	Approval PlanApprovalState
	Rejected PlanRejectedState
	Revised  PlanRevisedState
}

// PlanRevisionReader reads committed plan revision rows of one run.
type PlanRevisionReader interface {
	PlanRevisions(ctx context.Context, runID leaf.RunID) ([]PlanRevisionState, error)
}

// PlanRecoveryReader reads plan revision decisions and timing for startup recovery.
type PlanRecoveryReader interface {
	PlanRevisedByRun(ctx context.Context, runID leaf.RunID) (PlanRevisedState, bool, error)
	PlanRevisionCommittedAt(ctx context.Context, runID leaf.RunID) (time.Time, error)
}

// PlanDecisionReader reads one committed plan gate decision by replay request id.
type PlanDecisionReader interface {
	PlanDecisionByRequestID(ctx context.Context, requestID string) (PlanDecision, bool, error)
}
