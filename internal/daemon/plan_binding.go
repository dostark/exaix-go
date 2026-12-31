package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planGrantOperationPrefix  = "plan.approve:"
	localTenantID             = leaf.TenantID("local")
	unavailablePolicyRevision = "config-generation-unavailable"
	workspaceApprovalAlias    = "workspace"
	workspaceApprovalGen      = uint64(1)
)

// storedPlan is the run definition and the active plan revision of one run.
type storedPlan struct {
	directory *l1.RunDirectory
	run       schemas.Run
	planBytes []byte
	digest    leaf.Digest
	revision  int
}

// portalBinding is the portal submission of a run and the configuration that permits it.
type portalBinding struct {
	submission l1.PortalSubmissionState
	generation string
	validation leaf.Digest
}

// approvalBinding holds the grant values that do not come from the run definition.
type approvalBinding struct {
	digest         leaf.Digest
	validation     leaf.Digest
	generation     uint64
	policyRevision string
}

func (c *PlanController) loadPlan(ctx context.Context, runID leaf.RunID) (storedPlan, error) {
	directory, err := c.cfg.Runs(runID)
	if err != nil {
		return storedPlan{}, err
	}
	run, err := readRunDefinition(ctx, directory, runID, storedRunEvents(ctx, c.cfg.Store))
	if err != nil {
		return storedPlan{}, err
	}
	active, err := resolveActivePlan(ctx, c.cfg.Store, directory, runID)
	if err != nil {
		return storedPlan{}, planLoadError(err)
	}
	return storedPlan{
		directory: directory, run: run, planBytes: active.raw,
		digest: active.digest, revision: active.revision,
	}, nil
}

// runEventsSource reads the persisted transition events of one run.
type runEventsSource func(runID leaf.RunID) ([]schemas.FactoryEvent, error)

func storedRunEvents(ctx context.Context, store l1.RunStateReader) runEventsSource {
	return func(runID leaf.RunID) ([]schemas.FactoryEvent, error) {
		return store.RunEvents(ctx, runID)
	}
}

func readRunDefinition(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID, events runEventsSource,
) (schemas.Run, error) {
	raw, err := readPlanningSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return schemas.Run{}, err
	}
	run, err := schemas.DecodeRun(raw, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return schemas.Run{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	committed, err := events(runID)
	if err != nil {
		return schemas.Run{}, err
	}
	if !verifyRunDefinitionDigest(committed, runID, raw) {
		return schemas.Run{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	return run, nil
}

func readPlanningSlot(ctx context.Context, directory *l1.RunDirectory, kind, item string) ([]byte, error) {
	slot, err := l1.NewRunSlot(kind, item)
	if err != nil {
		return nil, err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return nil, slotRefusal(err, PlanReasonNotFound)
	}
	return raw, nil
}

// slotRefusal maps a slot read error. A missing slot takes the given reason, a corrupt slot is a lost
// binding, and every other error stays a store error.
func slotRefusal(err error, missing string) error {
	if runErr, ok := errors.AsType[*l1.RunDirectoryError](err); ok {
		switch runErr.Category {
		case l1.RunErrorMissing:
			return refusePlan(missing)
		case l1.RunErrorCorrupt:
			return refusePlan(PlanReasonApprovalBindingMissing)
		}
	}
	return err
}

func decodeStoredPlan(raw []byte) (schemas.Plan, error) {
	plan, err := schemas.DecodePlan(raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.Plan{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	return plan, nil
}

func validatePlanActions(plan schemas.Plan) error {
	err := l0.ValidateApprovalPlan(plan)
	if refused, ok := errors.AsType[*l0.PlanApprovalError](err); ok {
		return refusePlan(refused.Reason)
	}
	return err
}

func isWorkspaceRepository(repository schemas.RunRepository) bool {
	return string(repository.ID) == leaf.PortalAliasWorkspace && repository.BaseRef == leaf.DefaultNoneValue
}

func portalRepositoryAlias(repository schemas.RunRepository) (string, bool) {
	alias, ok := l0.RepositoryAlias(repository.ID)
	return alias, ok && repository.BaseRef != "" && repository.BaseRef != leaf.DefaultNoneValue
}

// bindPortal requires the portal submission of the run and one permission entry for the alias.
func (c *PlanController) bindPortal(ctx context.Context, run schemas.Run, alias string) (portalBinding, error) {
	submission, found, err := c.cfg.Store.PortalSubmissionByTrace(ctx, string(run.RunID))
	if err != nil {
		return portalBinding{}, err
	}
	if !found || !submissionMatches(submission, run, alias) {
		return portalBinding{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	snapshot := c.cfg.Config()
	validation, err := schemas.ValidationBindingDigest(snapshot.Config.Portals, alias, nil)
	if err != nil {
		return portalBinding{}, refusePlan(PlanReasonApprovalBindingMissing)
	}
	return portalBinding{submission: submission, generation: snapshot.Generation, validation: validation}, nil
}

func submissionMatches(submission l1.PortalSubmissionState, run schemas.Run, alias string) bool {
	return submission.Alias == alias && (submission.Portal == "" || submission.Portal == alias) &&
		submission.Generation > 0 && submission.TraceID == string(run.RunID) &&
		submission.RequestID == string(run.RequestID) &&
		submission.SubmittedBaseSHA != "" && submission.SubmittedBaseSHA == run.Repository.BaseSHA
}

func workspaceApprovalBinding(stored storedPlan, snapshot PlanningConfigSnapshot) portalBinding {
	validation := PlanReplyDigest([]byte("workspace\x00" + string(stored.run.Repository.ID) + "\x00" +
		string(stored.digest)))
	return portalBinding{
		submission: l1.PortalSubmissionState{
			Alias: workspaceApprovalAlias, Generation: workspaceApprovalGen,
			RequestID: string(stored.run.RequestID), TraceID: string(stored.run.RunID),
			SubmittedBaseSHA: stored.run.Repository.BaseSHA,
		},
		generation: snapshot.Generation, validation: validation,
	}
}

func policyRevisionOf(generation string) string {
	if generation == "" {
		return unavailablePolicyRevision
	}
	return generation
}

func approvalTenant(run schemas.Run) leaf.TenantID {
	if run.Requester.Tenant.IsSet() {
		return run.Requester.Tenant.Value
	}
	return localTenantID
}

// approvalScope is the scope that the approval grant of this run must carry.
func approvalScope(run schemas.Run, binding approvalBinding) l0.ExpectedGrantScope {
	return l0.ExpectedGrantScope{
		OperationID: leaf.OperationID(planGrantOperationPrefix + string(run.RunID)),
		TenantID:    approvalTenant(run), ResourceID: run.Repository.ID,
		PolicyRevision: binding.policyRevision, ContentDigest: binding.digest, PlanDigest: binding.digest,
		ValidationDigest: binding.validation, RepositoryID: run.Repository.ID,
		PortalGeneration: binding.generation, BaseRevision: run.Repository.BaseSHA,
	}
}

func grantScope(grant schemas.ApprovalGrant) l0.ExpectedGrantScope {
	return l0.ExpectedGrantScope{
		OperationID: grant.OperationID, TenantID: grant.TenantID, ResourceID: grant.ResourceID,
		PolicyRevision: grant.PolicyRevision, ContentDigest: grant.ContentDigest, PlanDigest: grant.PlanDigest,
		ValidationDigest: grant.ValidationDigest, RepositoryID: grant.RepositoryID,
		PortalGeneration: grant.PortalGeneration, BaseRevision: grant.BaseRevision,
	}
}
