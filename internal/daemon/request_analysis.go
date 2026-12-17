package daemon

import (
	"context"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventRequestAnalyzed records one completed request analysis.
	EventRequestAnalyzed = "request.analyzed"
	// RecordRequestAnalysisPersistFailed is the log record of a failed analysis slot write.
	RecordRequestAnalysisPersistFailed = "request.analysis.persist_failed"
	analysisAttemptPrefix              = "analysis-"
	slotRequestAnalysis                = "analysis"
)

func analysisAgentRole(frontmatter l0.RequestFrontmatter) string {
	if frontmatter.AgentRole != nil {
		return *frontmatter.AgentRole
	}
	if frontmatter.Flow != nil {
		return *frontmatter.Flow
	}
	return ""
}

func (c *PlanContinuation) runRequestAnalysis(
	ctx context.Context,
	admitted AdmittedIngress,
	parsed l0.ParsedRequestFile,
	cfg schemas.RequestAnalysisConfig,
	mode leaf.AnalysisMode,
) (schemas.RequestAnalysis, error) {
	text := parsed.Body
	analysisCtx := l0.AnalysisContext{
		AgentRole: analysisAgentRole(parsed.Frontmatter), Priority: parsed.Frontmatter.Priority,
	}
	started := c.cfg.Clock()
	partial := l0.AnalyzeHeuristic(text, analysisCtx)
	var result schemas.RequestAnalysis
	switch mode {
	case leaf.AnalysisModeHeuristic:
		now := c.cfg.Clock()
		result = l0.CompleteAnalysis(partial, text, leaf.AnalysisModeHeuristic, now.Sub(started), now)
	case leaf.AnalysisModeHybrid:
		if partial.ActionabilityScore >= cfg.ActionabilityThreshold || c.cfg.Provider == nil {
			now := c.cfg.Clock()
			result = l0.CompleteAnalysis(partial, text, leaf.AnalysisModeHybrid, now.Sub(started), now)
		} else {
			result = c.completionAnalysis(ctx, admitted, text, analysisCtx, cfg, partial, started)
		}
	case leaf.AnalysisModeLLM:
		if c.cfg.Provider == nil {
			now := c.cfg.Clock()
			result = l0.CompleteAnalysis(partial, text, leaf.AnalysisModeLLM, now.Sub(started), now)
		} else {
			result = c.completionAnalysis(ctx, admitted, text, analysisCtx, cfg, partial, started)
		}
	default:
		now := c.cfg.Clock()
		result = l0.CompleteAnalysis(partial, text, mode, now.Sub(started), now)
	}
	if err := c.appendRequired(ctx, EventRequestAnalyzed, admitted, requestAnalyzedPayload(text, result)); err != nil {
		return result, err
	}
	if cfg.PersistAnalysis {
		c.persistRequestAnalysis(ctx, admitted, result)
	}
	return result, nil
}

func (c *PlanContinuation) completionAnalysis(
	ctx context.Context,
	admitted AdmittedIngress,
	text string,
	analysisCtx l0.AnalysisContext,
	cfg schemas.RequestAnalysisConfig,
	heuristic l0.HeuristicAnalysis,
	started time.Time,
) schemas.RequestAnalysis {
	core, ok := c.callAnalysisProvider(ctx, admitted, text, analysisCtx, cfg)
	now := c.cfg.Clock()
	fallback := l0.AnalysisLLMFallback(text, now)
	fallback.Metadata.DurationMs = analysisElapsedMs(now.Sub(started))
	if ok {
		fallback.RequestAnalysisCore = core
	}
	return l0.MergeAnalysisFileRefs(fallback, heuristic)
}

func (c *PlanContinuation) callAnalysisProvider(
	ctx context.Context,
	admitted AdmittedIngress,
	text string,
	analysisCtx l0.AnalysisContext,
	cfg schemas.RequestAnalysisConfig,
) (schemas.RequestAnalysisCore, bool) {
	prompt := l0.BuildAnalysisPrompt(text, analysisCtx, cfg)
	if !utf8.ValidString(prompt) || prompt == "" || len(prompt) > leaf.MaxPlanningPromptBytes {
		return schemas.RequestAnalysisCore{}, false
	}
	if c.cfg.Provider == nil {
		return schemas.RequestAnalysisCore{}, false
	}
	maxTokens := analysisMaxTokens
	temperature := analysisTemperature
	call := AdmittedCompletion{
		AttemptID: analysisAttemptID(admitted), TraceID: admitted.TraceID,
		Mode: attempt.WorkerModeSandboxed, Prompt: prompt,
		CallSite: &attempt.CallSite{ScenarioID: string(admitted.RequestID), StepID: analysisCallSiteStep},
		Task:     AttemptTaskRequestAnalysis, Classification: leaf.DataClassificationInternal,
		MaxTokens: &maxTokens, Temperature: &temperature,
	}
	completion, err := c.cfg.Provider.Complete(ctx, call)
	if err != nil {
		return schemas.RequestAnalysisCore{}, false
	}
	core, err := l0.ParseAnalysisResponse(completion.Content)
	if err != nil {
		return schemas.RequestAnalysisCore{}, false
	}
	reviewPrompt := l0.BuildAnalysisReviewPrompt(text, core, analysisCtx, cfg)
	if reviewPrompt == "" || !utf8.ValidString(reviewPrompt) || len(reviewPrompt) > leaf.MaxPlanningPromptBytes {
		return core, true
	}
	reviewCall := call
	reviewCall.Prompt = reviewPrompt
	reviewCall.CallSite = &attempt.CallSite{
		ScenarioID: string(admitted.RequestID), StepID: analysisCallSiteStep, CallIndex: analysisReviewCallIndex,
	}
	if completion, err = c.cfg.Provider.Complete(ctx, reviewCall); err != nil {
		return core, true
	}
	if refined, parseErr := l0.ParseAnalysisResponse(completion.Content); parseErr == nil {
		core = refined
	}
	return core, true
}

func analysisAttemptID(admitted AdmittedIngress) string {
	return analysisAttemptPrefix + string(admitted.RequestID)
}

func analysisElapsedMs(elapsed time.Duration) float64 {
	if elapsed < 0 {
		return 0
	}
	return float64(elapsed.Milliseconds())
}

func requestAnalyzedPayload(text string, analysis schemas.RequestAnalysis) map[string]any {
	return map[string]any{
		"mode":               string(analysis.Metadata.Mode),
		"complexity":         string(analysis.Complexity),
		"taskType":           string(analysis.TaskType),
		"actionabilityScore": analysis.ActionabilityScore,
		"durationMs":         analysis.Metadata.DurationMs,
		"requestLength":      len(utf16.Encode([]rune(text))),
	}
}

func (c *PlanContinuation) persistRequestAnalysis(
	ctx context.Context, admitted AdmittedIngress, analysis schemas.RequestAnalysis,
) {
	raw, err := l0.MarshalRequestAnalysis(analysis)
	if err != nil {
		c.cfg.Logger.Warn(RecordRequestAnalysisPersistFailed, fieldRunID, string(admitted.RunID))
		return
	}
	run, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		c.cfg.Logger.Warn(RecordRequestAnalysisPersistFailed, fieldRunID, string(admitted.RunID))
		return
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, slotRequestAnalysis)
	if err != nil {
		c.cfg.Logger.Warn(RecordRequestAnalysisPersistFailed, fieldRunID, string(admitted.RunID))
		return
	}
	if _, err := run.PublishRunContent(ctx, slot, raw); err != nil {
		c.cfg.Logger.Warn(RecordRequestAnalysisPersistFailed, fieldRunID, string(admitted.RunID))
	}
}
