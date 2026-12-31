package daemon

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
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
	AttemptID   string      `json:"attempt_id"`
	Mode        string      `json:"mode"`
	ImageDigest string      `json:"image_digest"`
	Task        string      `json:"task"`
	Role        string      `json:"role"`
	Lang        string      `json:"lang"`
	Skills      []string    `json:"skills"`
	AgentSHA256 leaf.Digest `json:"agent_sha256,omitempty"`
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
	attemptID, err := c.cfg.NewID()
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
	if c.cfg.Provider == nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if run.req.Task == AttemptTaskComplete {
		return c.cfg.Provider.Complete(ctx, AdmittedCompletion{
			AttemptID: run.attemptID, TraceID: run.traceID, Mode: attempt.WorkerModeSandboxed,
			Prompt: *run.req.Prompt, CallSite: run.req.CallSite,
			Task: AttemptTaskComplete, Classification: leaf.DataClassificationInternal,
			Restriction: run.req.RouteRestriction,
		})
	}
	if run.req.PlanningTools != nil {
		return c.executeDirectPlanTools(ctx, run)
	}
	return c.cfg.Provider.Complete(ctx, AdmittedCompletion{
		AttemptID: run.attemptID, TraceID: run.traceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: *run.req.Prompt, Task: AttemptTaskPlan, Classification: run.req.Classification,
		Restriction: run.req.RouteRestriction,
	})
}

func (c *AttemptCoordinator) executeDirectPlanTools(
	ctx context.Context, run *attemptRun,
) (attempt.ProviderCompletion, error) {
	spec := run.req.PlanningTools
	cfg := c.cfg
	session, err := NewPlanningToolSession(PlanningToolSessionConfig{
		AttemptID: run.attemptID, TraceID: run.traceID, Role: run.req.Role,
		ProviderSelection: cfg.ProviderSelection, RoutePlan: cfg.RoutePlan,
		Binding: spec.Binding, Loop: spec.Loop, PromptBudget: spec.PromptBudget,
		Classification: run.req.Classification, RouteRestriction: run.req.RouteRestriction,
		ConfigSource: cfg.PlanningConfig, BindingChecker: cfg.BindingChecker,
		Tokenizer: cfg.Tokenizer, Provider: cfg.Provider, Portal: cfg.PortalTools,
		MemorySearch: cfg.MemorySearch,
		Journal:      cfg.Journal, Clock: cfg.Clock, NewID: cfg.NewID, Logger: cfg.Logger,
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
	if attempt.ValidateImageDigest(req.Image) != nil || !ValidAttemptTimeoutMS(req.TimeoutMS) ||
		!req.RouteRestriction.Valid() {
		return false
	}
	switch req.Task {
	case AttemptTaskComplete:
		return validCompleteRequest(req)
	case AttemptTaskPlan:
		return validPlanRequest(req)
	case AttemptTaskProbe:
		return validProbeRequest(req)
	case AttemptTaskExecuteStep:
		return validExecuteStepRequest(req)
	default:
		return false
	}
}

func validExecuteStepRequest(req *AttemptRunRequest) bool {
	if !validExecuteStepFields(req) {
		return false
	}
	if req.Classification != "" && req.Classification != leaf.DataClassificationInternal &&
		req.Classification != leaf.DataClassificationRestricted {
		return false
	}
	if _, err := leaf.ParseRunID(string(req.RunID)); err != nil || req.Step < 1 || req.ExecuteStep == nil {
		return false
	}
	return validExecuteStepSpec(req.RunID, req.Step, *req.ExecuteStep)
}

func validExecuteStepFields(req *AttemptRunRequest) bool {
	return req.Role == "" && req.Lang == "" && req.Prompt == nil && req.CallSite == nil &&
		req.PlanningTools == nil
}

func validExecuteStepSpec(runID leaf.RunID, step int, spec ExecuteStepSpec) bool {
	if spec.RunID != runID || spec.Step != step || spec.Task.RunID != runID || spec.Task.Step != step {
		return false
	}
	if !leaf.ValidPlanningPrompt(spec.Prompt) {
		return false
	}
	_, err := attempt.EncodeExecutionTask(spec.Task)
	return err == nil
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
	coordinator     *AttemptCoordinator
	run             *attemptRun
	workspace       AttemptWorkspace
	mu              sync.Mutex
	report          *attempt.WorkerReport
	reportRejected  bool
	providerRefusal leaf.ProviderReason
	requestedDeps   []string
	denied          int
	executionCall   int
	native          nativeTurns
}

func (h *attemptHandler) Ping(context.Context) error { return nil }

func (h *attemptHandler) ReportResult(_ context.Context, r attempt.WorkerReport) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.report != nil || h.reportRejected {
		return errSecondReport
	}
	if h.run != nil && h.run.req.Task == AttemptTaskExecuteStep {
		if err := validateExecuteStepReport(r, executeStepMaxIterations(h.run.req)); err != nil {
			h.reportRejected = true
			return err
		}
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

func (h *attemptHandler) result() workerResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	return workerResult{
		report: h.report, reportRejected: h.reportRejected, refusal: h.providerRefusal,
		requestedDependencies: slices.Clone(h.requestedDeps),
	}
}

func (h *attemptHandler) noteRequestedDependency(toolchain l0.Toolchain) {
	if h == nil || toolchain == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if !slices.Contains(h.requestedDeps, string(toolchain)) {
		h.requestedDeps = append(h.requestedDeps, string(toolchain))
	}
}

func (h *attemptHandler) clearRequestedDependencies() {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.requestedDeps = nil
}
