package daemon

import (
	"context"
	"errors"
	"slices"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Execution handoff journal actions and log records.
const (
	// RecordExecutionRunStarted is the log record of one run that entered executing.
	RecordExecutionRunStarted = "execution.run.started"
	// RecordExecutionHandoffFailed is the log record of one refused execution handoff.
	RecordExecutionHandoffFailed = "execution.handoff.failed"
	handoffFieldStepCount        = "step_count"
	handoffActor                 = "system"
)

// ExecutionHandoffConfig carries the approved-run handoff dependencies.
type ExecutionHandoffConfig struct {
	ExecutionRuntime
	Approvals l1.ApprovalReader
	Scanner   l1.ApprovalRunScanner
	Notify    func(leaf.RunID)
}

// ExecutionHandoff validates a committed plan approval and transitions the run to executing.
type ExecutionHandoff struct {
	cfg ExecutionHandoffConfig
}

// HandoffRefusal reports one bounded handoff refusal reason.
//
//nolint:errname // The plan contract names this refusal type HandoffRefusal.
type HandoffRefusal struct {
	Reason string
}

// Error returns the bounded refusal reason.
func (e *HandoffRefusal) Error() string { return e.Reason }

// NewExecutionHandoff requires the runtime seams, approvals reader and scanner.
func NewExecutionHandoff(cfg ExecutionHandoffConfig) (*ExecutionHandoff, error) {
	if !cfg.valid(false) || cfg.Approvals == nil || cfg.Scanner == nil {
		return nil, ErrInvalidStartup
	}
	cfg.ExecutionRuntime = cfg.withDefaultLogger()
	return &ExecutionHandoff{cfg: cfg}, nil
}

// StartApprovedRun validates one committed approval and moves an awaiting run to executing once.
func (h *ExecutionHandoff) StartApprovedRun(ctx context.Context, runID leaf.RunID) error {
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	bound, err := h.loadBoundPlan(ctx, runID)
	if err != nil {
		return err
	}
	transitioned, err := h.transitionRun(ctx, bound)
	if err != nil {
		return err
	}
	if !transitioned {
		return nil
	}
	steps := 0
	if bound.plan.Steps.IsSet() {
		steps = len(bound.plan.Steps.Value)
	}
	h.cfg.Logger.Info(RecordExecutionRunStarted,
		fieldRunID, string(runID), fieldRequestID, string(bound.requestID),
		fieldPlanDigest, bound.digest, handoffFieldStepCount, steps)
	if h.cfg.Notify != nil {
		h.cfg.Notify(runID)
	}
	return nil
}

func (h *ExecutionHandoff) transitionRun(
	ctx context.Context, bound boundPlan,
) (bool, error) {
	runID := bound.run.RunID
	transitioned := false
	_, err := h.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		ready, stateErr := checkHandoffState(runID, events, bound.digest)
		if stateErr != nil || !ready {
			return stateErr
		}
		input, inputErr := planGateTransitionInput(
			bound.run, bound.plan, bound.digest, bound.approval.ApprovedBy,
			bound.policyRevision, events,
		)
		if inputErr != nil {
			return &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
		}
		result, transitionErr := l0.StartCodeExecution(input)
		if transitionErr != nil {
			return &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
		}
		if result.Security != nil || len(result.Events) != 2 {
			return &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
		}
		if appendErr := h.appendRunTransition(tx, runID, result.Events...); appendErr != nil {
			return appendErr
		}
		transitioned = true
		return nil
	})
	return transitioned, err
}

func checkHandoffState(
	runID leaf.RunID, events []schemas.FactoryEvent, planDigest leaf.Digest,
) (bool, error) {
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return false, err
	}
	switch state {
	case leaf.RunStateExecuting:
		return false, nil
	case leaf.RunStateAwaitingPlanApproval:
	default:
		return false, &HandoffRefusal{Reason: PlanReasonStateConflict}
	}
	if !latestRunStateDigestEquals(events, runID, planDigest) {
		return false, &HandoffRefusal{Reason: PlanReasonStaleDigest}
	}
	return true, nil
}

func (h *ExecutionHandoff) appendRunTransition(
	tx l1.JournalTx, runID leaf.RunID, events ...schemas.FactoryEvent,
) error {
	entries := make([]l1.FactoryJournalEntry, 0, len(events))
	for _, event := range events {
		id, err := h.cfg.NewID()
		if err != nil {
			return err
		}
		entries = append(entries, l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: h.cfg.Clock(),
			},
			Event: event,
		})
	}
	return tx.AppendFactoryEvents(runID, entries)
}

type boundPlan struct {
	plan           schemas.Plan
	digest         leaf.Digest
	requestID      leaf.RequestID
	run            schemas.Run
	approval       l1.PlanApprovalState
	policyRevision string
}

func (h *ExecutionHandoff) loadBoundPlan(ctx context.Context, runID leaf.RunID) (boundPlan, error) {
	approval, found, err := h.cfg.Approvals.PlanApprovalByRun(ctx, runID)
	if err != nil {
		return boundPlan{}, err
	}
	if !found || approval.RunID != runID || approval.Outcome != "approved" {
		return boundPlan{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	directory, err := h.cfg.Runs(runID)
	if err != nil {
		return boundPlan{}, err
	}
	run, err := h.loadRunDefinition(ctx, directory, runID)
	if err != nil {
		return boundPlan{}, err
	}
	if approval.RequestID != run.RequestID || approval.RepositoryID != run.Repository.ID {
		return boundPlan{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	plan, err := h.loadPlan(ctx, directory, approval)
	if err != nil {
		return boundPlan{}, err
	}
	grant, err := h.loadGrant(ctx, directory, approval)
	if err != nil {
		return boundPlan{}, err
	}
	if !grantMatchesApproval(grant, approval, run, runID) {
		return boundPlan{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	if err := l0.ValidateCoreExecutionPlan(plan); err != nil {
		return boundPlan{}, handoffPlanRefusal(err)
	}
	return boundPlan{
		plan: plan, digest: approval.PlanDigest, requestID: run.RequestID,
		run: run, approval: approval, policyRevision: grant.PolicyRevision,
	}, nil
}

func handoffPlanRefusal(err error) error {
	if errors.Is(err, l0.ErrUnsupportedExecutionTool) {
		return &HandoffRefusal{Reason: PlanReasonUnsupportedExecutionTool}
	}
	if refused, ok := errors.AsType[*l0.PlanApprovalError](err); ok {
		return &HandoffRefusal{Reason: refused.Reason}
	}
	return &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
}

func (h *ExecutionHandoff) loadRunDefinition(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
) (schemas.Run, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return schemas.Run{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		if refusal := handoffSlotRefusal(err); refusal != nil {
			return schemas.Run{}, refusal
		}
		return schemas.Run{}, err
	}
	run, err := schemas.DecodeRun(raw, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return schemas.Run{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	valid, err := verifyRunDefinitionDigestJournal(ctx, h.cfg.Journal, runID, raw)
	if err != nil {
		return schemas.Run{}, err
	}
	if !valid {
		return schemas.Run{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	return run, nil
}

func (h *ExecutionHandoff) loadPlan(
	ctx context.Context, directory *l1.RunDirectory, approval l1.PlanApprovalState,
) (schemas.Plan, error) {
	active, err := resolveActivePlan(ctx, h.cfg.Approvals, directory, approval.RunID)
	if err != nil {
		if planBindingError(err) {
			return schemas.Plan{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
		}
		return schemas.Plan{}, err
	}
	if active.digest != approval.PlanDigest {
		return schemas.Plan{}, &HandoffRefusal{Reason: PlanReasonStaleDigest}
	}
	plan, err := schemas.DecodePlan(active.raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.Plan{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	return plan, nil
}

func (h *ExecutionHandoff) loadGrant(
	ctx context.Context, directory *l1.RunDirectory, approval l1.PlanApprovalState,
) (schemas.ApprovalGrant, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, string(approval.ApprovalGrantID))
	if err != nil {
		return schemas.ApprovalGrant{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		if refusal := handoffSlotRefusal(err); refusal != nil {
			return schemas.ApprovalGrant{}, refusal
		}
		return schemas.ApprovalGrant{}, err
	}
	grant, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil || grant.PlanDigest == "" || grant.ValidationDigest == "" ||
		grant.RepositoryID == "" || grant.PortalGeneration == 0 || grant.BaseRevision == "" ||
		grant.PolicyRevision == "" {
		return schemas.ApprovalGrant{}, &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	}
	return grant, nil
}

func handoffSlotRefusal(err error) error {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	if !ok {
		return nil
	}
	switch runErr.Category {
	case l1.RunErrorMissing, l1.RunErrorCorrupt, l1.RunErrorInvalidSlot:
		return &HandoffRefusal{Reason: PlanReasonApprovalBindingMissing}
	default:
		return nil
	}
}

func grantMatchesApproval(
	grant schemas.ApprovalGrant, approval l1.PlanApprovalState, run schemas.Run, runID leaf.RunID,
) bool {
	if grant.GrantID != approval.ApprovalGrantID || grant.PlanDigest != approval.PlanDigest ||
		grant.ValidationDigest != approval.ValidationDigest || grant.RepositoryID != approval.RepositoryID ||
		grant.PortalGeneration != approval.PortalGeneration || grant.BaseRevision != approval.BaseRevision ||
		grant.ApproverSubjectID != approval.ApprovedBy || grant.PolicyRevision == "" ||
		grant.ContentDigest != approval.PlanDigest {
		return false
	}
	if grant.TenantID != approvalTenant(run) || grant.ResourceID != run.Repository.ID ||
		grant.OperationID != leaf.OperationID(planGrantOperationPrefix+string(runID)) {
		return false
	}
	return grant.BaseRevision == run.Repository.BaseSHA
}

func latestRunStateDigestEquals(
	events []schemas.FactoryEvent, runID leaf.RunID, digest leaf.Digest,
) bool {
	for _, event := range slices.Backward(events) {
		if event.Type != schemas.FactoryEventRunStateChanged || event.RecordID != string(runID) ||
			!event.RunState.IsSet() {
			continue
		}
		return event.ContentDigest == digest
	}
	return false
}

// ReconcileApproved retries approved runs that never entered executing.
func (h *ExecutionHandoff) ReconcileApproved(ctx context.Context) error {
	runs, err := h.cfg.Scanner.ApprovedUnexecutedRuns(ctx)
	if err != nil {
		return err
	}
	for _, runID := range runs {
		err := h.StartApprovedRun(ctx, runID)
		if err == nil {
			continue
		}
		if refusal, ok := errors.AsType[*HandoffRefusal](err); ok {
			h.cfg.Logger.Warn(RecordExecutionHandoffFailed,
				fieldRunID, string(runID), fieldReasonCode, refusal.Reason)
			continue
		}
		return err
	}
	return nil
}
