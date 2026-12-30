package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Journal actions and log records of plan approval.
const (
	EventPlanApproved        = "plan.approved"
	EventPlanRejected        = "plan.rejected"
	EventPlanRevised         = "plan.revised"
	EventPlanDigestStale     = "plan.digest_stale"
	EventPlanViewWriteFailed = "plan.view.write_failed"
	// RecordPlanApproved is the log record of a committed approval.
	RecordPlanApproved = EventPlanApproved
	// RecordPlanRejected is the log record of a committed rejection.
	RecordPlanRejected = EventPlanRejected
	// RecordPlanRevised is the log record of a committed revision.
	RecordPlanRevised = EventPlanRevised
	// RecordPlanControlRefused is the log record of a refused plan control request.
	RecordPlanControlRefused = "plan.control.refused"
	// RecordPlanGrantSlotCleanupFailed is the log record of a grant slot that could not be removed.
	RecordPlanGrantSlotCleanupFailed     = "plan.grant_slot_cleanup_failed"
	recordPlanRevisionContinuationFailed = "plan.revision.continuation_failed"
	fieldPlanRevision                    = "plan_revision"
	fieldRejectedBy                      = "rejected_by"
	fieldRevisedBy                       = "revised_by"
	fieldOp                              = "op"
	planControlOpLogMaxBytes             = 64
)

// Plan control refusal reasons.
const (
	PlanReasonNotFound                 = "not_found"
	PlanReasonStateConflict            = "STATE_CONFLICT"
	PlanReasonStaleDigest              = "plan_digest_stale"
	PlanReasonRevisionLimitReached     = "revision_limit_reached"
	PlanReasonJournalBusy              = "journal_busy"
	PlanReasonRunContentUnrecoverable  = "run_content_unrecoverable"
	PlanReasonUnsupportedRepository    = "unsupported_repository"
	PlanReasonApprovalBindingMissing   = "approval_binding_missing"
	PlanReasonUnsupportedExecutionPlan = l0.PlanApprovalReasonUnsupportedExecutionPlan
	PlanReasonUnsupportedExecutionTool = l0.PlanApprovalReasonUnsupportedExecutionTool
	PlanReasonInvalidWriteAction       = l0.PlanApprovalReasonInvalidWriteAction
	PlanReasonUnauthorized             = ControlReasonUnauthorized
	PlanReasonBadRequest               = ControlReasonBadRequest
	PlanReasonStoreError               = "store_error"
)

// PlanResult is the plan view of one run that the control channel returns.
type PlanResult struct {
	RunID            leaf.RunID      `json:"run_id"`
	RequestID        leaf.RequestID  `json:"request_id"`
	State            leaf.RunState   `json:"state"`
	PlanDigest       leaf.Digest     `json:"plan_digest"`
	ValidationDigest leaf.Digest     `json:"validation_digest,omitempty"`
	RepositoryID     leaf.ResourceID `json:"repository_id"`
	PortalGeneration *uint64         `json:"portal_generation,omitempty"`
	BaseRevision     string          `json:"base_revision,omitempty"`
	ApprovalGrantID  leaf.GrantID    `json:"approval_grant_id,omitempty"`
	ApprovedBy       leaf.SubjectID  `json:"approved_by,omitempty"`
	ApprovedAt       string          `json:"approved_at,omitempty"`
	Outcome          string          `json:"outcome,omitempty"`
	Via              string          `json:"via,omitempty"`
}

// PlanControllerConfig carries the trusted plan controller dependencies.
type PlanControllerConfig struct {
	Journal         RunJournal
	Store           l1.PlanApprovalReader
	Runs            RunDirectoryFactory
	PublishApproved func(
		ctx context.Context, requestID leaf.RequestID, approvedBy leaf.SubjectID, approvedAt time.Time,
	) error
	Config   func() PlanningConfigSnapshot
	OwnerUID uint32
	Clock    func() time.Time
	NewID    func() (string, error)
	Logger   *slog.Logger
	// IsBusy reports whether a store error is retryable journal contention.
	IsBusy func(error) bool
	// OnApproved runs after an approval transaction commits, independently of view publication.
	OnApproved func(context.Context, leaf.RunID) error
	// OnRevised runs after a revision transaction commits with the next plan revision and feedback.
	OnRevised func(context.Context, leaf.RunID, int, string) error
}

// PlanController shows and approves the stored plan of one run for the daemon owner.
type PlanController struct {
	cfg PlanControllerConfig
	// approving admits one approval at a time. Grant slot cleanup would otherwise remove the slot that
	// another approval published and has not committed yet.
	approving chan struct{}

	revisionMu      sync.Mutex
	revisionQueue   []revisionTask
	revisionPending map[revisionTaskKey]struct{}
	revisionWake    chan struct{}
	revisionDone    chan struct{}
	revisionCtx     context.Context
	revisionCancel  context.CancelFunc
	closeOnce       sync.Once
}

// revisionTask is one background continuation after a committed plan revision.
type revisionTask struct {
	runID    leaf.RunID
	revision int
	feedback string
}

// revisionTaskKey identifies the one background task of a plan revision.
type revisionTaskKey struct {
	runID    leaf.RunID
	revision int
}

// NewPlanController requires every dependency and returns ErrInvalidStartup without one.
func NewPlanController(cfg PlanControllerConfig) (*PlanController, error) {
	if cfg.Journal == nil || cfg.Store == nil || cfg.Runs == nil ||
		cfg.PublishApproved == nil || cfg.Config == nil || cfg.Clock == nil ||
		cfg.NewID == nil || cfg.Logger == nil {
		return nil, ErrInvalidStartup
	}
	controller := &PlanController{cfg: cfg, approving: make(chan struct{}, 1)}
	if cfg.OnRevised != nil {
		controller.revisionCtx, controller.revisionCancel = context.WithCancel(context.Background())
		controller.revisionPending = make(map[revisionTaskKey]struct{})
		controller.revisionWake = make(chan struct{}, 1)
		controller.revisionDone = make(chan struct{})
		go controller.runRevisionWorker()
	}
	return controller, nil
}

// Close stops the background revision worker and waits for it to exit.
func (c *PlanController) Close() {
	if c == nil || c.revisionCancel == nil {
		return
	}
	c.closeOnce.Do(func() {
		c.revisionCancel()
		<-c.revisionDone
	})
}

// OwnerUID returns the only peer UID that may show or approve a plan.
func (c *PlanController) OwnerUID() uint32 { return c.cfg.OwnerUID }

// Handle authorizes the owner peer and dispatches one plan command.
func (c *PlanController) Handle(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != c.cfg.OwnerUID {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonUnauthorized}
	}
	switch req.Op {
	case ControlOpPlanShow:
		return c.Show(ctx, req)
	case ControlOpPlanApprove:
		return c.Approve(ctx, req)
	case ControlOpPlanReject:
		return c.Reject(ctx, req)
	case ControlOpPlanRevise:
		return c.Revise(ctx, req)
	default:
		c.cfg.Logger.Warn(RecordPlanControlRefused,
			fieldOp, boundedLogText(req.Op, planControlOpLogMaxBytes), fieldReason, PlanReasonBadRequest)
		return c.planResponse(PlanResult{}, refusePlan(PlanReasonBadRequest))
	}
}

// Show returns the stored plan digest, the folded run state and the approval binding of one run.
func (c *PlanController) Show(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != c.cfg.OwnerUID {
		return c.planResponse(PlanResult{}, refusePlan(PlanReasonUnauthorized))
	}
	return c.planResponse(c.show(ctx, req))
}

// planRefusalError is a bounded answer to the operator. Every other error answers store_error.
type planRefusalError struct{ reason, message string }

func (r *planRefusalError) Error() string { return r.reason }

func refusePlan(reason string) error { return &planRefusalError{reason: reason} }

func (c *PlanController) planResponse(result PlanResult, err error) ControlResponse {
	if err == nil {
		return ControlResponse{Version: ControlProtocolVersion, OK: true, Plan: &result}
	}
	refusal := &planRefusalError{reason: PlanReasonStoreError}
	if !errors.As(err, &refusal) && c.cfg.IsBusy != nil && c.cfg.IsBusy(err) {
		refusal = &planRefusalError{reason: PlanReasonJournalBusy}
	}
	return ControlResponse{Version: ControlProtocolVersion, Reason: refusal.reason, Message: refusal.message}
}

func (c *PlanController) show(ctx context.Context, req ControlRequest) (PlanResult, error) {
	runID, err := leaf.ParseRunID(string(req.RunID))
	if err != nil {
		return PlanResult{}, refusePlan(PlanReasonBadRequest)
	}
	stored, err := c.loadPlan(ctx, runID)
	if err != nil {
		return PlanResult{}, err
	}
	if _, err = decodeStoredPlan(stored.planBytes); err != nil {
		return PlanResult{}, err
	}
	events, err := c.cfg.Store.RunEvents(ctx, runID)
	if err != nil {
		return PlanResult{}, err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return PlanResult{}, err
	}
	result := PlanResult{
		RunID: runID, RequestID: stored.run.RequestID, State: state, PlanDigest: stored.digest,
		RepositoryID: stored.run.Repository.ID,
	}
	if isWorkspaceRepository(stored.run.Repository) {
		return result, nil
	}
	alias, ok := portalRepositoryAlias(stored.run.Repository)
	if !ok {
		return PlanResult{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	binding, err := c.bindPortal(ctx, stored.run, alias)
	if err != nil {
		return PlanResult{}, err
	}
	result.ValidationDigest, result.BaseRevision = binding.validation, stored.run.Repository.BaseSHA
	result.PortalGeneration = &binding.submission.Generation
	err = c.showApproval(ctx, stored, &result, policyRevisionOf(binding.generation))
	if err != nil {
		return PlanResult{}, err
	}
	return result, nil
}

// showApproval adds the committed approval. The row and its grant must both match the shown binding.
func (c *PlanController) showApproval(
	ctx context.Context, stored storedPlan, result *PlanResult, policyRevision string,
) error {
	approval, found, err := c.cfg.Store.PlanApprovalByRun(ctx, result.RunID)
	if err != nil || !found {
		return err
	}
	if approval.RunID != result.RunID || approval.RequestID != result.RequestID ||
		approval.PlanDigest != result.PlanDigest || approval.ValidationDigest != result.ValidationDigest ||
		approval.RepositoryID != result.RepositoryID || approval.PortalGeneration != *result.PortalGeneration ||
		approval.BaseRevision != result.BaseRevision {
		return refusePlan(PlanReasonApprovalBindingMissing)
	}
	grant, err := readGrant(ctx, stored.directory, approval.ApprovalGrantID)
	if err != nil {
		return err
	}
	want := approvalScope(stored.run, approvalBinding{
		digest: result.PlanDigest, validation: result.ValidationDigest,
		generation: approval.PortalGeneration, policyRevision: policyRevision,
	})
	if grant.GrantID != approval.ApprovalGrantID || grant.ApproverSubjectID != approval.ApprovedBy ||
		grantScope(grant) != want {
		return refusePlan(PlanReasonApprovalBindingMissing)
	}
	result.ApprovalGrantID, result.ApprovedBy = approval.ApprovalGrantID, approval.ApprovedBy
	result.ApprovedAt, result.Outcome, result.Via = approval.ApprovedAt, approval.Outcome, approval.Via
	return nil
}

func readGrant(ctx context.Context, dir *l1.RunDirectory, id leaf.GrantID) (schemas.ApprovalGrant, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, string(id))
	if err != nil {
		return schemas.ApprovalGrant{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	raw, err := dir.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.ApprovalGrant{}, slotRefusal(err, PlanReasonApprovalBindingMissing)
	}
	grant, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.ApprovalGrant{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	return grant, nil
}
