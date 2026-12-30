package daemon

import (
	"context"
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const planRevisionFeedbackHeading = "\n\n---\nOperator revision feedback (apply it to the next plan):\n"

// ContinueRevision plans the next revision of one run after a committed plan.revised row.
func (c *PlanContinuation) ContinueRevision(
	ctx context.Context, runID leaf.RunID, revision int, feedback string,
) error {
	if _, err := l1.PlanSlotItemForRevision(revision); err != nil {
		return err
	}
	if c.cfg.Revisions == nil {
		return ErrInvalidStartup
	}
	states, err := c.cfg.Revisions.PlanRevisions(ctx, runID)
	if err != nil {
		return err
	}
	current, err := highestPlanRevision(runID, states)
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
	if current >= revision {
		if state != leaf.RunStateAwaitingPlanApproval {
			return fmt.Errorf("plan revision %d is recorded but run state is %q", revision, state)
		}
		return nil
	}
	if current+1 != revision {
		return fmt.Errorf("plan revision %d does not follow revision %d", revision, current)
	}
	if state != leaf.RunStatePlanning {
		return fmt.Errorf("plan revision requires planning state, got %q", state)
	}
	admitted, err := c.revisionAdmission(ctx, runID)
	if err != nil {
		return err
	}
	return c.continuePlanning(ctx, admitted, revision, feedback)
}

func highestPlanRevision(runID leaf.RunID, states []l1.PlanRevisionState) (int, error) {
	highest := 0
	for _, state := range states {
		if state.RunID != runID || !planRevisionValid(state.PlanRevision) {
			return 0, errors.New("stored plan revision is invalid")
		}
		if state.PlanRevision > highest {
			highest = state.PlanRevision
		}
	}
	return highest, nil
}

func (c *PlanContinuation) revisionAdmission(
	ctx context.Context, runID leaf.RunID,
) (AdmittedIngress, error) {
	directory, err := c.cfg.Runs(runID)
	if err != nil {
		return AdmittedIngress{}, err
	}
	source, err := readRevisionSlot(ctx, directory, l1.RunSlotRequest, slotRequestSource)
	if err != nil {
		return AdmittedIngress{}, err
	}
	requestRaw, err := readRevisionSlot(ctx, directory, l1.RunSlotRequest, "ingress")
	if err != nil {
		return AdmittedIngress{}, err
	}
	runRaw, err := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return AdmittedIngress{}, err
	}
	request, err := schemas.DecodeFactoryRequest(requestRaw, schemas.DefaultLimits())
	if err != nil {
		return AdmittedIngress{}, err
	}
	run, err := schemas.DecodeRun(runRaw, schemas.DefaultLimits())
	if err != nil {
		return AdmittedIngress{}, err
	}
	if run.RunID != runID || request.RequestID != run.RequestID {
		return AdmittedIngress{}, errors.New("stored request or run identity differs")
	}
	parsed, err := l0.ParseRequestFile(string(source))
	if err != nil {
		return AdmittedIngress{}, err
	}
	return AdmittedIngress{
		RunID: runID, RequestID: request.RequestID, TraceID: string(runID),
		RequestSHA256: PlanReplyDigest(source), RequestJSON: requestRaw, RunJSON: runRaw, Parsed: parsed,
	}, nil
}

func readRevisionSlot(
	ctx context.Context, directory *l1.RunDirectory, kind, item string,
) ([]byte, error) {
	slot, err := l1.NewRunSlot(kind, item)
	if err != nil {
		return nil, err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func appendRevisionFeedback(
	base, feedback string, limits l0.PlanFeedbackLimits,
) (string, error) {
	if feedback == "" {
		return base, nil
	}
	prompt := base + planRevisionFeedbackHeading + feedback
	if limits.MaxBytes > 0 && len(prompt) > limits.MaxBytes {
		return "", l0.ErrPlanFeedbackTooLarge
	}
	return prompt, nil
}
