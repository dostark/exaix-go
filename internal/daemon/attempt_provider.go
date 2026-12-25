package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
)

var errAttemptAck = errors.New("attempt_journal_ack_invalid")

type workerResult struct {
	report  *attempt.WorkerReport
	digest  string
	refusal leaf.ProviderReason
}

// Complete answers the single completion of an admitted attempt.
// The worker echo of the call site must equal the admitted one, and the provider gets the admitted record.
func (h *attemptHandler) Complete(
	ctx context.Context, prompt string, site *attempt.CallSite,
) (attempt.ProviderCompletion, error) {
	if reason := h.claimCompletion(ctx, prompt, site); reason != "" {
		return attempt.ProviderCompletion{}, providerReasonErr(reason)
	}
	return h.providerCall(ctx, AdmittedCompletion{
		AttemptID: h.run.attemptID, TraceID: h.run.traceID, Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		CallSite: h.run.req.CallSite, Task: AttemptTaskComplete, Classification: leaf.DataClassificationInternal,
	})
}

// Plan answers the single planning send of an admitted attempt, or drives the planning tool session.
// The production direct path is AttemptCoordinator.executeDirectProviderCall, which carries the same restriction.
func (h *attemptHandler) Plan(ctx context.Context, promptSHA256 string) (attempt.ProviderCompletion, error) {
	if reason := h.claimPlan(ctx, promptSHA256); reason != "" {
		return attempt.ProviderCompletion{}, providerReasonErr(reason)
	}
	if h.run.req.PlanningTools != nil {
		return h.planTools(ctx)
	}
	return h.providerCall(ctx, AdmittedCompletion{
		AttemptID: h.run.attemptID, TraceID: h.run.traceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: *h.run.req.Prompt, Task: AttemptTaskPlan, Classification: h.run.req.Classification,
		Restriction: h.run.req.RouteRestriction,
	})
}

// planTools drives the planning tool session with the startup route plan and the run restriction.
// AttemptCoordinator.executeDirectPlanTools is the production direct path, with the same carrier fields.
func (h *attemptHandler) planTools(ctx context.Context) (attempt.ProviderCompletion, error) {
	spec := h.run.req.PlanningTools
	startup := h.coordinator.startup
	session, err := NewPlanningToolSession(PlanningToolSessionConfig{
		AttemptID: h.run.attemptID, TraceID: h.run.traceID, Role: h.run.req.Role,
		ProviderSelection: startup.ProviderSelection, RoutePlan: startup.RoutePlan,
		Binding: spec.Binding, Loop: spec.Loop, PromptBudget: spec.PromptBudget,
		Classification: h.run.req.Classification, RouteRestriction: h.run.req.RouteRestriction,
		ConfigSource: startup.PlanningConfig, BindingChecker: startup.BindingChecker,
		Tokenizer: startup.Tokenizer, Provider: startup.Provider, Portal: startup.PortalTools,
		MemorySearch: startup.MemorySearch,
		Journal:      startup.Journal, Clock: startup.Clock, NewID: startup.NewID, Logger: startup.Logger,
	})
	if err != nil {
		return h.recordCompletion(ctx, AttemptTaskPlan, attempt.ProviderCompletion{},
			providerReasonErr(leaf.ProviderScopeDenied))
	}
	resp, err := session.Run(ctx, h.run.attemptID)
	if err != nil {
		return h.recordCompletion(ctx, AttemptTaskPlan, attempt.ProviderCompletion{}, err)
	}
	completion := attempt.ProviderCompletion{
		Model: resp.Model, Content: resp.Content, FinishReason: resp.FinishReason,
	}
	return h.recordCompletion(ctx, AttemptTaskPlan, completion, nil)
}

func (h *attemptHandler) providerCall(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	completion, err := h.coordinator.startup.Provider.Complete(ctx, call)
	return h.recordCompletion(ctx, call.Task, completion, err)
}

func (h *attemptHandler) recordCompletion(
	ctx context.Context, task string, completion attempt.ProviderCompletion, err error,
) (attempt.ProviderCompletion, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.providerRefusal = leaf.ProviderErrorReason
		if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
			h.providerRefusal = refusal.Reason()
		}
		return attempt.ProviderCompletion{}, providerReasonErr(h.providerRefusal)
	}
	artifact, encodeErr := encodeTaskReply(task, completion)
	if encodeErr != nil {
		h.providerRefusal = leaf.ProviderResponseInvalid
		return attempt.ProviderCompletion{}, providerReasonErr(h.providerRefusal)
	}
	if ctx.Err() != nil {
		h.providerRefusal = leaf.ProviderCancelled
		return attempt.ProviderCompletion{}, providerReasonErr(h.providerRefusal)
	}
	digest := sha256.Sum256(artifact)
	h.completionDigest = hex.EncodeToString(digest[:])
	return completion, nil
}

func encodeTaskReply(task string, completion attempt.ProviderCompletion) ([]byte, error) {
	if task == AttemptTaskPlan {
		return attempt.EncodePlanReply(completion)
	}
	return attempt.EncodeCompletion(completion)
}

func (h *attemptHandler) claimPlan(ctx context.Context, promptSHA256 string) leaf.ProviderReason {
	h.mu.Lock()
	defer h.mu.Unlock()
	req := h.run.req
	if req.Task != AttemptTaskPlan || req.Prompt == nil || h.claimed || h.coordinator.startup.Provider == nil {
		return leaf.ProviderScopeDenied
	}
	digest := sha256.Sum256([]byte(*req.Prompt))
	if hex.EncodeToString(digest[:]) != promptSHA256 {
		return leaf.ProviderScopeDenied
	}
	if ctx.Err() != nil {
		return leaf.ProviderCancelled
	}
	h.claimed = true
	return ""
}

func (h *attemptHandler) claimCompletion(
	ctx context.Context, prompt string, site *attempt.CallSite,
) leaf.ProviderReason {
	h.mu.Lock()
	defer h.mu.Unlock()
	req := h.run.req
	if req.Task != AttemptTaskComplete || req.Prompt == nil || *req.Prompt != prompt ||
		!attempt.SameCallSite(req.CallSite, site) ||
		h.claimed || h.coordinator.startup.Provider == nil {
		return leaf.ProviderScopeDenied
	}
	if ctx.Err() != nil {
		return leaf.ProviderCancelled
	}
	h.claimed = true
	return ""
}

func stagingPolicy(task string) attempt.StagingPolicy {
	switch task {
	case AttemptTaskComplete:
		return attempt.StagingPolicy{
			MaxFiles: 1, MaxTotalBytes: attempt.MaxCompletionFrameBytes,
			MaxFileBytes: attempt.MaxCompletionFrameBytes, MaxDepth: 1,
		}
	case AttemptTaskPlan:
		return attempt.PlanStagingPolicy()
	default:
		return attempt.DefaultStagingPolicy()
	}
}

func checkCompletionResult(
	ctx context.Context,
	ws AttemptWorkspace,
	proof attempt.RemovalProof,
	staging attempt.StagingReport,
	result workerResult,
	resp *AttemptRunResponse,
) bool {
	return checkStagedReply(ctx, staging, result, resp, attempt.CompletionFilename,
		func(ctx context.Context, digest string) (attempt.ProviderCompletion, error) {
			return ws.ReadCompletion(ctx, proof, digest)
		})
}

func checkPlanReplyResult(
	ctx context.Context,
	ws AttemptWorkspace,
	proof attempt.RemovalProof,
	staging attempt.StagingReport,
	result workerResult,
	resp *AttemptRunResponse,
) bool {
	return checkStagedReply(ctx, staging, result, resp, attempt.PlanReplyFilename,
		func(ctx context.Context, digest string) (attempt.ProviderCompletion, error) {
			return ws.ReadPlanReply(ctx, proof, digest)
		})
}

func checkStagedReply(
	ctx context.Context,
	staging attempt.StagingReport,
	result workerResult,
	resp *AttemptRunResponse,
	filename string,
	read func(context.Context, string) (attempt.ProviderCompletion, error),
) bool {
	if resp.Category != AttemptCategoryCompleted {
		if len(staging.Entries) != 0 && result.digest == "" {
			return false
		}
		if result.refusal.Valid() && resp.Reason == attempt.OutcomeFailed {
			resp.Reason = string(result.refusal)
		}
		return true
	}
	if result.digest == "" || len(staging.Entries) != 1 ||
		staging.Entries[0].RelPath != filename || staging.Entries[0].SHA256 != result.digest {
		return false
	}
	completion, err := read(ctx, result.digest)
	if err != nil {
		return false
	}
	resp.Completion = &completion
	return true
}
