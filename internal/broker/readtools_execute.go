package broker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// PathDeniedMessage is the kept generic path-denial result.
	PathDeniedMessage = l0.PathAccessDeniedMessage
	// DeadlineExceededMessage is the bounded refusal of a tool call over its deadline.
	DeadlineExceededMessage = "deadline_exceeded"

	canceledMessage       = "canceled"
	unknownToolFormat     = "Tool '%s' not found"
	fsUnavailableMessage  = "tool file system is unavailable"
	pathRequiredMessage   = "path is required"
	resultTooLargeMessage = "result exceeds byte limit"
)

// PortalFS is the leased read and list view of one activated portal root.
type PortalFS interface {
	Read(ctx context.Context, name string, limit int) ([]byte, error)
	List(ctx context.Context, dir string) ([]PortalEntry, error)
}

// ToolLimits bounds one tool call.
type ToolLimits struct {
	MaxResultBytes  int
	GrepMaxResults  int
	GrepExcludeDirs []string
	CallDeadline    time.Duration
}

// ExecuteTool runs one canonical, confined planning tool call over the leased portal view.
func ExecuteTool(ctx context.Context, fsys PortalFS, call l0.ProviderToolCall, limits ToolLimits) l0.ToolCallResult {
	if fsys == nil {
		return toolFailure(call.ID, fsUnavailableMessage)
	}
	if limits.CallDeadline > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limits.CallDeadline)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return toolFailure(call.ID, contextErrorText(err))
	}
	switch call.Name {
	case string(leaf.ToolReadFile):
		return executeReadFile(ctx, fsys, call, limits.MaxResultBytes)
	case string(leaf.ToolListDirectory):
		return executeListDirectory(ctx, fsys, call, limits.MaxResultBytes)
	case string(leaf.ToolSearchFiles):
		return executeSearchFiles(ctx, fsys, call, limits)
	case string(leaf.ToolGrepSearch):
		return executeSearchText(ctx, fsys, call, limits)
	default:
		return toolFailure(call.ID, fmt.Sprintf(unknownToolFormat, call.Name))
	}
}

func toolFailure(id, message string) l0.ToolCallResult {
	return l0.ToolCallResult{ID: id, Success: false, Error: &message}
}

func contextErrorText(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return DeadlineExceededMessage
	case errors.Is(err, context.Canceled):
		return canceledMessage
	default:
		return err.Error()
	}
}

type readKindError interface {
	error
	ReadKind() string
}

func toolErrorText(label string, err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return contextErrorText(err)
	}
	if readErr, ok := errors.AsType[*ReadError](err); ok {
		switch readErr.Reason {
		case ReasonPathTraversal, ReasonSymlinkRefused, ReasonNotRegular, ReasonUnsupported:
			return PathDeniedMessage
		case ReasonFileMissing:
			return label + " not found"
		case ReasonFileTooLarge:
			return label + " too large"
		default:
		}
	}
	if kindError, ok := errors.AsType[readKindError](err); ok {
		switch kindError.ReadKind() {
		case "invalid_name", "symlink", "not_regular", "not_directory", "unsupported":
			return PathDeniedMessage
		case "missing":
			return label + " not found"
		case "too_large":
			return label + " too large"
		}
	}
	return err.Error()
}
