package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// recoveredAdmission is the verified run content of one recovered run.
type recoveredAdmission struct {
	admitted  AdmittedIngress
	directory *l1.RunDirectory
	request   schemas.FactoryRequest
	run       schemas.Run
}

// loadRecoveredAdmission rebuilds one admission from the persisted request and run slots.
func loadRecoveredAdmission(
	ctx context.Context, runs RunDirectoryFactory, runID leaf.RunID,
) (recoveredAdmission, error) {
	directory, err := runs(runID)
	if err != nil {
		return recoveredAdmission{}, err
	}
	source, err := readRevisionSlot(ctx, directory, l1.RunSlotRequest, slotRequestSource)
	if err != nil {
		return recoveredAdmission{}, err
	}
	if len(source) == 0 {
		return recoveredAdmission{}, corruptRunContent()
	}
	if len(source) > schemas.MaxDocumentBytes {
		return recoveredAdmission{}, &l1.RunDirectoryError{Category: l1.RunErrorTooLarge}
	}
	parsed, err := l0.ParseRequestFile(string(source))
	if err != nil {
		return recoveredAdmission{}, corruptRunContent()
	}
	requestRaw, err := readRevisionSlot(ctx, directory, l1.RunSlotRequest, "ingress")
	if err != nil {
		return recoveredAdmission{}, err
	}
	runRaw, err := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return recoveredAdmission{}, err
	}
	request, err := schemas.DecodeFactoryRequest(requestRaw, schemas.DefaultLimits())
	if err != nil {
		return recoveredAdmission{}, corruptRunContent()
	}
	run, err := schemas.DecodeRun(runRaw, schemas.DefaultLimits())
	if err != nil {
		return recoveredAdmission{}, corruptRunContent()
	}
	if run.RunID != runID || request.RequestID != run.RequestID {
		return recoveredAdmission{}, corruptRunContent()
	}
	admitted := AdmittedIngress{
		RunID: runID, RequestID: request.RequestID, TraceID: string(runID),
		RequestSHA256: PlanReplyDigest(source), RequestJSON: requestRaw, RunJSON: runRaw, Parsed: parsed,
	}
	return recoveredAdmission{
		admitted: admitted, directory: directory, request: request, run: run,
	}, nil
}

// RecoverPlanning resumes an interrupted planning run or pending plan revision.
func (c *PlanContinuation) RecoverPlanning(ctx context.Context, runID leaf.RunID) error {
	if c.cfg.Revisions == nil || c.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	states, err := c.cfg.Revisions.PlanRevisions(ctx, runID)
	if err != nil {
		return err
	}
	highest, err := highestPlanRevision(runID, states)
	if err != nil {
		return err
	}
	events, err := c.runEvents(ctx, runID)
	if err != nil {
		return err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return err
	}
	if state != leaf.RunStatePlanning {
		return nil
	}
	pending := highest + 1
	if !planRevisionValid(pending) {
		return corruptRunContent()
	}
	feedback := ""
	if highest > 0 {
		revised, found, readErr := c.cfg.Recovery.PlanRevisedByRun(ctx, runID)
		if readErr != nil {
			return readErr
		}
		if !found || revised.PlanRevision != highest {
			return corruptRunContent()
		}
		feedback = revised.Feedback
	}
	return c.ContinueRevision(ctx, runID, pending, feedback)
}

// RenderPlanView re-renders the derived plan view of one admitted run deterministically and atomically.
func (c *PlanContinuation) RenderPlanView(ctx context.Context, runID leaf.RunID) error {
	if c.cfg.Revisions == nil || c.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	loaded, err := loadRecoveredAdmission(ctx, c.cfg.Runs, runID)
	if err != nil {
		return err
	}
	active, err := resolveActivePlan(ctx, c.cfg.Revisions, loaded.directory, runID)
	if err != nil {
		return recoveryPlanContentError(err)
	}
	plan, err := schemas.DecodePlan(active.raw, schemas.DefaultLimits())
	if err != nil {
		return corruptRunContent()
	}
	createdAt, err := c.cfg.Recovery.PlanRevisionCommittedAt(ctx, runID)
	if err != nil {
		return recoveryPlanContentError(err)
	}
	state := planViewState{
		run: loaded.run, request: loaded.request, parsed: loaded.admitted.Parsed,
		plan: plan, digest: string(active.digest),
	}
	filename, markdown, err := c.renderPlanView(ctx, loaded.admitted, state, createdAt)
	if err == nil {
		err = c.storePlanView(ctx, filename, []byte(markdown))
	}
	if err != nil {
		c.logPlanViewWriteFailed(runID, loaded.admitted.RequestID, err)
		return nil
	}
	c.cfg.Logger.Info(RecordPlanViewWritten, fieldRunID, string(runID),
		fieldRequestID, string(loaded.request.RequestID), fieldPlanDigest, string(active.digest))
	return nil
}

func recoveryPlanContentError(err error) error {
	if _, ok := runContentRefusal(err); ok {
		return err
	}
	if errors.Is(err, errPlanRevisionMissing) || errors.Is(err, errPlanRevisionCorrupt) ||
		planSlotError(err, l1.RunErrorInvalidSlot) {
		return corruptRunContent()
	}
	return err
}

func corruptRunContent() error {
	return &l1.RunDirectoryError{Category: l1.RunErrorCorrupt}
}
