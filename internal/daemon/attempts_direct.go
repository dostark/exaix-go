package daemon

import (
	"context"
	"errors"
	"sync"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/leaf"
)

type attemptQualifiedPayload struct {
	ImageDigest  string `json:"image_digest"`
	Backend      string `json:"backend"`
	ProfileClass string `json:"profile_class"`
	Qualified    bool   `json:"qualified"`
	QualifyID    string `json:"qualify_id"`
}

type attemptRefusedPayload struct {
	ImageDigest string `json:"image_digest"`
	Reason      string `json:"reason"`
}

type attemptStartedPayload struct {
	AttemptID   string   `json:"attempt_id"`
	Mode        string   `json:"mode"`
	ImageDigest string   `json:"image_digest"`
	Task        string   `json:"task"`
	Role        string   `json:"role"`
	Lang        string   `json:"lang"`
	Skills      []string `json:"skills"`
}

type attemptIPCDeniedPayload struct {
	AttemptID string `json:"attempt_id"`
	Op        string `json:"op"`
	Reason    string `json:"reason"`
}

type attemptFinishedPayload struct {
	AttemptID            string      `json:"attempt_id"`
	Category             string      `json:"category"`
	ExitCode             int         `json:"exit_code"`
	StagedFiles          int         `json:"staged_files"`
	StagedBytes          int64       `json:"staged_bytes"`
	IPCDenied            int         `json:"ipc_denied"`
	SeccompProfileSHA256 leaf.Digest `json:"seccomp_profile_sha256"`
}

type attemptQuarantinedPayload struct {
	AttemptID  string   `json:"attempt_id"`
	Reason     string   `json:"reason"`
	Violations []string `json:"violations"`
	IPCDenied  int      `json:"ipc_denied"`
}

// runDirectProviderTask runs daemon-side plan and complete tasks directly without spawning an OCI container.
func (c *AttemptCoordinator) runDirectProviderTask(ctx context.Context, run *attemptRun) AttemptRunResponse {
	attemptID, err := c.startup.NewID()
	if err != nil {
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	run.attemptID = attemptID
	if err := c.appendRow(ctx, run, EventAttemptStarted, c.startedPayload(run)); err != nil {
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	runCtx, cancelRun := context.WithTimeout(ctx, run.req.EffectiveTimeout())
	defer cancelRun()
	completion, callErr := c.executeDirectProviderCall(runCtx, run)
	category, reason, reply := classifyDirectProviderOutcome(ctx, runCtx, run.req.Task, completion, callErr)
	resp := run.response(category, reason)
	resp.Completion = reply
	cleanupCtx := context.WithoutCancel(ctx)
	if journalErr := c.appendRow(cleanupCtx, run, EventAttemptFinished, attemptFinishedPayload{
		AttemptID: run.attemptID, Category: category, ExitCode: directExitCode(category),
	}); journalErr != nil {
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	return resp
}

func (c *AttemptCoordinator) executeDirectProviderCall(
	ctx context.Context, run *attemptRun,
) (attempt.ProviderCompletion, error) {
	if c.startup.Provider == nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if run.req.Task == AttemptTaskComplete {
		return c.startup.Provider.Complete(ctx, AdmittedCompletion{
			AttemptID: run.attemptID, TraceID: run.traceID, Mode: attempt.WorkerModeSandboxed,
			Prompt: *run.req.Prompt, CallSite: run.req.CallSite,
			Task: AttemptTaskComplete, Classification: leaf.DataClassificationInternal,
		})
	}
	if run.req.PlanningTools != nil {
		return c.executeDirectPlanTools(ctx, run)
	}
	return c.startup.Provider.Complete(ctx, AdmittedCompletion{
		AttemptID: run.attemptID, TraceID: run.traceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: *run.req.Prompt, Task: AttemptTaskPlan, Classification: run.req.Classification,
	})
}

func (c *AttemptCoordinator) executeDirectPlanTools(
	ctx context.Context, run *attemptRun,
) (attempt.ProviderCompletion, error) {
	spec := run.req.PlanningTools
	startup := c.startup
	session, err := NewPlanningToolSession(PlanningToolSessionConfig{
		AttemptID: run.attemptID, TraceID: run.traceID, Role: run.req.Role,
		ProviderSelection: startup.ProviderSelection,
		Binding:           spec.Binding, Loop: spec.Loop, PromptBudget: spec.PromptBudget,
		Classification: run.req.Classification,
		ConfigSource:   startup.PlanningConfig, BindingChecker: startup.BindingChecker,
		Tokenizer: startup.Tokenizer, Provider: startup.Provider, Portal: startup.PortalTools,
		MemorySearch: startup.MemorySearch,
		Journal:      startup.Journal, Clock: startup.Clock, NewID: startup.NewID, Logger: startup.Logger,
	})
	if err != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	resp, err := session.Run(ctx, run.attemptID)
	if err != nil {
		return attempt.ProviderCompletion{}, err
	}
	return attempt.ProviderCompletion{
		Model: resp.Model, Content: resp.Content, FinishReason: resp.FinishReason,
	}, nil
}

func classifyDirectProviderOutcome(
	parentCtx, runCtx context.Context, task string, completion attempt.ProviderCompletion, callErr error,
) (category, reason string, reply *attempt.ProviderCompletion) {
	if callErr != nil {
		if parentCtx.Err() != nil {
			return AttemptCategoryCancelled, "", nil
		}
		if runCtx.Err() != nil {
			return AttemptCategoryFailed, attempt.OutcomeTimedOut, nil
		}
		if refusal, ok := errors.AsType[*attempt.ProviderError](callErr); ok {
			return AttemptCategoryFailed, string(refusal.Reason()), nil
		}
		return AttemptCategoryFailed, string(leaf.ProviderErrorReason), nil
	}
	if !validTaskReply(task, completion) {
		return AttemptCategoryFailed, string(leaf.ProviderResponseInvalid), nil
	}
	if parentCtx.Err() != nil {
		return AttemptCategoryCancelled, "", nil
	}
	if runCtx.Err() != nil {
		return AttemptCategoryFailed, attempt.OutcomeTimedOut, nil
	}
	return AttemptCategoryCompleted, "", &completion
}

func validTaskReply(task string, completion attempt.ProviderCompletion) bool {
	if task == AttemptTaskPlan {
		return completion.ValidPlan()
	}
	return completion.Valid()
}

func directExitCode(category string) int {
	if category == AttemptCategoryCompleted {
		return 0
	}
	return 1
}

func validAttemptRequest(req *AttemptRunRequest) bool {
	if attempt.ValidateImageDigest(req.Image) != nil || !ValidAttemptTimeoutMS(req.TimeoutMS) {
		return false
	}
	switch req.Task {
	case AttemptTaskComplete:
		return validCompleteRequest(req)
	case AttemptTaskPlan:
		return validPlanRequest(req)
	case AttemptTaskProbe:
		return validProbeRequest(req)
	default:
		return false
	}
}

func validCompleteRequest(req *AttemptRunRequest) bool {
	return req.Role == "" && req.Lang == "" && req.Prompt != nil && leaf.ValidCompletionPrompt(*req.Prompt) &&
		(req.CallSite == nil || req.CallSite.Valid())
}

func validPlanRequest(req *AttemptRunRequest) bool {
	if req.Role == "" || req.Prompt == nil || !leaf.ValidPlanningPrompt(*req.Prompt) || req.CallSite != nil {
		return false
	}
	return req.Classification == leaf.DataClassificationInternal ||
		req.Classification == leaf.DataClassificationRestricted
}

func validProbeRequest(req *AttemptRunRequest) bool {
	if req.Lang != "" {
		if _, ok := attempt.AttemptLanguagePatterns(req.Lang); !ok {
			return false
		}
	}
	return req.Prompt == nil && req.CallSite == nil
}

func assetRefusalReason(err error) string {
	switch {
	case errors.Is(err, attempt.ErrSkillMissing):
		return attempt.ReasonSkillMissing
	case errors.Is(err, attempt.ErrAssetBudgetExceeded):
		return attempt.ReasonAssetBudgetExceeded
	default:
		return attempt.ReasonSkillInvalid
	}
}

// attemptHandler answers one attempt's worker. It keeps the first report and counts every refusal.
type attemptHandler struct {
	coordinator *AttemptCoordinator
	run         *attemptRun
	mu          sync.Mutex
	report      *attempt.WorkerReport
	denied      int
}

func (h *attemptHandler) Ping(context.Context) error { return nil }

func (h *attemptHandler) ReportResult(_ context.Context, r attempt.WorkerReport) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.report != nil {
		return errSecondReport
	}
	h.report = &r
	return nil
}

// Refused journals the first MaxIPCDeniedRows denials of the attempt.
func (h *attemptHandler) Refused(ctx context.Context, r attempt.IPCRefusal) {
	h.mu.Lock()
	h.denied++
	journaled := h.denied <= MaxIPCDeniedRows
	h.mu.Unlock()
	if !journaled {
		return
	}
	h.coordinator.journal(ctx, h.run, EventAttemptIPCDenied, attemptIPCDeniedPayload{
		AttemptID: h.run.attemptID, Op: r.Op, Reason: r.Reason,
	})
}

func (h *attemptHandler) deniedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.denied
}

func (h *attemptHandler) workerReport() *attempt.WorkerReport {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.report
}
