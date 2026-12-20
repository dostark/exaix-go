package main

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const planViewFileSuffix = "_plan.md"

var _ daemon.PlanViewStore = daemonRequestFiles{}

// PublishApproved renders the Plans source, archives an existing Active view, publishes the approved view
// and then removes the source. Every error is a *daemon.PlanViewError.
func (f daemonRequestFiles) PublishApproved(
	ctx context.Context, requestID leaf.RequestID, approvedBy leaf.SubjectID, approvedAt time.Time,
) error {
	return boundedPlanViewError(f.publishApproved(ctx, requestID, approvedBy, approvedAt))
}

func (f daemonRequestFiles) publishApproved(
	ctx context.Context, requestID leaf.RequestID, approvedBy leaf.SubjectID, approvedAt time.Time,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	filename, err := approvedViewName(requestID, approvedBy, approvedAt)
	if err != nil {
		return err
	}
	source, err := readPlanView(ctx, f.plansRoot, filename)
	if err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonSourceUnreadable)
	}
	view, err := l0.RenderApprovedPlanView(source, string(approvedBy), approvedAt)
	if err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonRenderFailed)
	}
	if err := f.archiveActive(ctx, filename, requestID, approvedAt); err != nil {
		return err
	}
	if err := f.publishActive(ctx, filename, view); err != nil {
		return err
	}
	return f.removePlanSource(ctx, filename)
}

// approvedViewName validates the request before any file access and returns the view file name.
func approvedViewName(requestID leaf.RequestID, approvedBy leaf.SubjectID, approvedAt time.Time) (string, error) {
	filename := string(requestID) + planViewFileSuffix
	// The archive name check also refuses an unsafe request ID and a zero approval time.
	_, idErr := l0.ApprovedArchiveName(string(requestID), approvedAt, 0)
	_, subjectErr := leaf.ParseSubjectID(string(approvedBy))
	if idErr != nil || subjectErr != nil || !daemon.ValidRequestFileName(filename) {
		return "", &daemon.PlanViewError{Reason: daemon.PlanViewReasonInvalidRequest}
	}
	return filename, nil
}

// readPlanView reads one regular view within the document bound and refuses every other entry.
func readPlanView(ctx context.Context, root *os.Root, filename string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return platform.ReadBoundedRequestFile(ctx, root, filename, schemas.MaxDocumentBytes)
}

// archiveActive moves an existing Active view to the first free archive name.
func (f daemonRequestFiles) archiveActive(
	ctx context.Context, filename string, requestID leaf.RequestID, approvedAt time.Time,
) error {
	previous, err := readPlanView(ctx, f.activeRoot, filename)
	if failed, ok := errors.AsType[*platform.FileReadError](err); ok && failed.Kind == platform.FileReadMissing {
		return nil
	}
	if err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonArchiveFailed)
	}
	archived, err := f.linkArchive(ctx, previous, requestID, approvedAt)
	if err != nil {
		return err
	}
	if err = f.activeRoot.Remove(filename); err != nil {
		_ = f.archiveRoot.Remove(archived)
		return planViewStageError(ctx, daemon.PlanViewReasonArchiveFailed)
	}
	return nil
}

// linkArchive publishes data under a free archive name without replacing an entry and returns that name.
func (f daemonRequestFiles) linkArchive(
	ctx context.Context, data []byte, requestID leaf.RequestID, approvedAt time.Time,
) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	temp, err := writePlanViewTemp(f.archiveRoot, data)
	if err != nil {
		return "", planViewStageError(ctx, daemon.PlanViewReasonArchiveFailed)
	}
	defer func() { _ = f.archiveRoot.Remove(temp) }()
	for collision := 0; collision <= l0.PlanArchiveMaxCollision; collision++ {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		name, nameErr := l0.ApprovedArchiveName(string(requestID), approvedAt, collision)
		if nameErr != nil {
			break
		}
		err = f.archiveRoot.Link(temp, name)
		if err == nil {
			return name, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	return "", planViewStageError(ctx, daemon.PlanViewReasonArchiveFailed)
}

// publishActive links the approved view into Active without replacing an entry.
func (f daemonRequestFiles) publishActive(ctx context.Context, filename string, view []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	temp, err := writePlanViewTemp(f.activeRoot, view)
	if err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonActiveFailed)
	}
	defer func() { _ = f.activeRoot.Remove(temp) }()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if err = f.activeRoot.Link(temp, filename); err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonActiveFailed)
	}
	return nil
}

// removePlanSource removes the Plans source. A config that points Plans at Active makes the source name
// the published view, which stays.
func (f daemonRequestFiles) removePlanSource(ctx context.Context, filename string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, sourceErr := f.plansRoot.Lstat(filename)
	published, publishedErr := f.activeRoot.Lstat(filename)
	if sourceErr == nil && publishedErr == nil && os.SameFile(source, published) {
		return nil
	}
	if err := f.plansRoot.Remove(filename); err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonSourceRemoveFailed)
	}
	return nil
}

// planViewStageError reports the reason of a failed stage, unless the context ended during the stage.
func planViewStageError(ctx context.Context, reason string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return &daemon.PlanViewError{Reason: reason}
}

// boundedPlanViewError maps one publication error to its bounded reason, so no host text leaves the store.
func boundedPlanViewError(err error) error {
	if err == nil {
		return nil
	}
	if bounded, ok := errors.AsType[*daemon.PlanViewError](err); ok {
		return bounded
	}
	reason := daemon.PlanViewReasonWriteFailed
	switch {
	case errors.Is(err, context.Canceled):
		reason = daemon.PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		reason = daemon.PlanViewReasonDeadline
	}
	return &daemon.PlanViewError{Reason: reason}
}
