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
// and then removes the source. When Plans and Active are one directory, the view replaces the source.
// Every error is a *daemon.PlanViewError.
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
	// A larger view cannot be read back, so no later publication could archive it.
	if err != nil || len(view) > schemas.MaxDocumentBytes {
		return planViewStageError(ctx, daemon.PlanViewReasonRenderFailed)
	}
	// In one shared directory the Active entry is the source, so only the publication may replace it.
	shared, err := samePlanViewDir(f.plansRoot, f.activeRoot)
	if err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonArchiveFailed)
	}
	if err := f.archiveActive(ctx, filename, requestID, approvedAt, shared); err != nil {
		return err
	}
	if err := f.publishActive(ctx, filename, view, shared); err != nil {
		return err
	}
	if shared {
		return nil
	}
	return f.removePlanSource(ctx, filename)
}

// samePlanViewDir reports whether two opened roots name one directory.
// The os.SameFile check compares device and inode only. A FUSE or double mount
// can expose one directory as two identities, so the view store accepts that residual.
func samePlanViewDir(first, second *os.Root) (bool, error) {
	firstInfo, err := first.Stat(".")
	if err != nil {
		return false, err
	}
	secondInfo, err := second.Stat(".")
	if err != nil {
		return false, err
	}
	return os.SameFile(firstInfo, secondInfo), nil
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

// archiveActive archives an existing Active view under the first free name.
// Unless keep is set, it removes Active by name. A crash after the link can leave
// two links. A same-UID replacement can be lost by the name removal. The view is non-authoritative.
func (f daemonRequestFiles) archiveActive(
	ctx context.Context, filename string, requestID leaf.RequestID, approvedAt time.Time, keep bool,
) error {
	previous, err := readPlanView(ctx, f.activeRoot, filename)
	if failed, ok := errors.AsType[*platform.FileReadError](err); ok && failed.Kind == platform.FileReadMissing {
		return nil
	}
	if err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonArchiveFailed)
	}
	archived, err := f.linkArchive(ctx, previous, requestID, approvedAt)
	if err != nil || keep {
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

// publishActive puts the approved view into Active. It replaces an existing entry only when replace is set.
func (f daemonRequestFiles) publishActive(ctx context.Context, filename string, view []byte, replace bool) error {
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
	install := f.activeRoot.Link
	if replace {
		install = f.activeRoot.Rename
	}
	if err = install(temp, filename); err != nil {
		return planViewStageError(ctx, daemon.PlanViewReasonActiveFailed)
	}
	return nil
}

func (f daemonRequestFiles) removePlanSource(ctx context.Context, filename string) error {
	if err := ctx.Err(); err != nil {
		return err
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
