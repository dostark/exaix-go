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
	completion, err := h.coordinator.startup.Provider.Complete(ctx, AdmittedCompletion{
		AttemptID: h.run.attemptID, TraceID: h.run.traceID, Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		CallSite: h.run.req.CallSite,
	})

	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.providerRefusal = leaf.ProviderErrorReason
		if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
			h.providerRefusal = refusal.Reason()
		}
		return attempt.ProviderCompletion{}, providerReasonErr(h.providerRefusal)
	}
	artifact, err := attempt.EncodeCompletion(completion)
	if err != nil {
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
	if task == AttemptTaskComplete {
		return attempt.StagingPolicy{
			MaxFiles: 1, MaxTotalBytes: attempt.MaxCompletionFrameBytes,
			MaxFileBytes: attempt.MaxCompletionFrameBytes, MaxDepth: 1,
		}
	}
	return attempt.DefaultStagingPolicy()
}

func checkCompletionResult(
	ctx context.Context,
	ws AttemptWorkspace,
	proof attempt.RemovalProof,
	staging attempt.StagingReport,
	result workerResult,
	resp *AttemptRunResponse,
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
		staging.Entries[0].RelPath != attempt.CompletionFilename || staging.Entries[0].SHA256 != result.digest {
		return false
	}
	completion, err := ws.ReadCompletion(ctx, proof, result.digest)
	if err != nil {
		return false
	}
	resp.Completion = &completion
	return true
}
