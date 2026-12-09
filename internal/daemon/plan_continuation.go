package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// DefaultPlanningContextWindowTokens is the conservative context window of one planning prompt.
	DefaultPlanningContextWindowTokens int64 = 128000
	// PlanSlotItem names the single stored plan of one run.
	PlanSlotItem = "plan-v1"
	// RecordRunGateSkipped is the log record of one skipped config gate.
	RecordRunGateSkipped = "run.gate_skipped"
	// RecordPlanViewWritten is the log record of one rendered plan view.
	RecordPlanViewWritten = "plan.view.written"
	fieldPlanDigest       = "plan_digest"
	fieldGate             = "gate"
)

// PlanAttemptSpec is one controller-internal planning attempt.
type PlanAttemptSpec struct {
	RunID          leaf.RunID
	TraceID        string
	Role           string
	Lang           string
	Image          string
	Prompt         string
	Classification leaf.DataClassification
}

// PlanAttemptResult is the reply of one planning attempt.
type PlanAttemptResult struct {
	Reply     []byte
	ReplySHA  leaf.Digest
	AttemptID string
	Category  string
	Reason    string
}

// PlanAttemptRunner runs one planning attempt in an isolated worker.
type PlanAttemptRunner interface {
	RunPlanAttempt(ctx context.Context, spec PlanAttemptSpec) (PlanAttemptResult, error)
}

// TokenSummaryReader reports the usage of one run trace.
type TokenSummaryReader interface {
	RunTokenSummary(ctx context.Context, traceID string) (*l0.PlanTokenSummary, error)
}

// SkillCatalogReader loads the requested and default skills of one Blueprint.
type SkillCatalogReader interface {
	LoadSkills(ctx context.Context, requested, defaults []string) (*l0.SkillsContext, error)
}

// PlanViewWriter stores the rendered plan view.
type PlanViewWriter interface {
	WritePlanView(ctx context.Context, filename string, data []byte) error
}

// PlanContinuationConfig carries the trusted planning dependencies.
type PlanContinuationConfig struct {
	Journal                RunJournal
	Runs                   RunDirectoryFactory
	Files                  RequestFileReader
	Blueprints             l1.BlueprintSource
	Skills                 SkillCatalogReader
	Attempts               PlanAttemptRunner
	Tokens                 TokenSummaryReader
	Views                  PlanViewWriter
	Image                  string
	Model                  string
	ContextWindow          int64
	PortalContext          string
	RequestAnalysisEnabled bool
	QualityGateEnabled     bool
	PlanningToolsEnabled   bool
	IncludeReasoning       bool
	Clock                  func() time.Time
	NewID                  func() (string, error)
	Logger                 *slog.Logger
}

// PlanContinuation runs the planning half of an admitted run.
type PlanContinuation struct {
	cfg PlanContinuationConfig
}

// NewPlanContinuation validates one continuation configuration.
func NewPlanContinuation(cfg PlanContinuationConfig) (*PlanContinuation, error) {
	if cfg.Journal == nil || cfg.Runs == nil || cfg.Files == nil || cfg.Blueprints == nil || cfg.Skills == nil ||
		cfg.Attempts == nil || cfg.Tokens == nil || cfg.Views == nil || cfg.Image == "" ||
		cfg.Clock == nil || cfg.NewID == nil {
		return nil, ErrInvalidStartup
	}
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = DefaultPlanningContextWindowTokens
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &PlanContinuation{cfg: cfg}, nil
}

// ContinueAdmitted journals the config skips, plans the request and publishes the plan view.
func (c *PlanContinuation) ContinueAdmitted(ctx context.Context, admitted AdmittedIngress) error {
	request, err := schemas.DecodeFactoryRequest(admitted.RequestJSON, schemas.DefaultLimits())
	if err != nil {
		return err
	}
	run, err := schemas.DecodeRun(admitted.RunJSON, schemas.DefaultLimits())
	if err != nil {
		return err
	}
	parsed, err := c.readParsedRequest(ctx, admitted.RequestName)
	if err != nil {
		return err
	}
	c.journalSkips(ctx, admitted)
	if parsed.Frontmatter.Portal != nil && *parsed.Frontmatter.Portal != "" {
		c.append(ctx, EventRequestSkipped, admitted, map[string]any{fieldReasonCode: "portal_binding_missing"})
		return nil
	}
	loaded, err := l1.LoadBlueprint(ctx, c.cfg.Blueprints, run.Agent.Blueprint, c.cfg.Model)
	if err != nil {
		c.append(ctx, EventBlueprintNotFound, admitted, map[string]any{"role": run.Agent.Blueprint})
		return err
	}
	prompt, err := c.buildPrompt(ctx, request, run, loaded, parsed)
	if err != nil {
		return err
	}
	result, err := c.cfg.Attempts.RunPlanAttempt(ctx, PlanAttemptSpec{
		RunID: admitted.RunID, TraceID: admitted.TraceID, Role: run.Agent.Blueprint,
		Image: c.cfg.Image, Prompt: prompt, Classification: leaf.DataClassificationInternal,
	})
	if err != nil {
		return err
	}
	if result.Category != AttemptCategoryCompleted {
		return errors.New("plan attempt did not complete: " + result.Reason)
	}
	envelope := l0.ExtractXMLTags(string(result.Reply))
	plan, err := l0.ParsePlanReply(envelope.Content)
	if err != nil {
		return err
	}
	c.append(ctx, EventPlanValidationSuccess, admitted, map[string]any{})
	digest, err := c.publishPlan(ctx, admitted, plan)
	if err != nil {
		return err
	}
	c.append(ctx, EventPlanParsed, admitted, map[string]any{fieldPlanDigest: digest})
	if err := c.commitPlanState(ctx, admitted, digest); err != nil {
		return err
	}
	if err := c.writeView(ctx, admitted, planViewState{
		run: run, request: request, parsed: parsed, plan: plan, thought: envelope.Thought, digest: digest,
	}); err != nil {
		c.cfg.Logger.Error(RecordPlanViewWriteFailed, fieldRunID, string(admitted.RunID),
			fieldReasonCode, "write_failed")
		return err
	}
	c.append(ctx, EventPlanCreated, admitted, map[string]any{fieldPlanDigest: digest})
	c.append(ctx, EventRequestPlanned, admitted, map[string]any{fieldPlanDigest: digest})
	return nil
}

func (c *PlanContinuation) readParsedRequest(ctx context.Context, name string) (l0.ParsedRequestFile, error) {
	if name == "" {
		return l0.ParsedRequestFile{}, nil
	}
	raw, err := c.cfg.Files.ReadRequestFile(ctx, name)
	if err != nil {
		return l0.ParsedRequestFile{}, err
	}
	return l0.ParseRequestFile(string(raw))
}

func (c *PlanContinuation) journalSkips(ctx context.Context, admitted AdmittedIngress) {
	if c.cfg.RequestAnalysisEnabled {
		c.append(ctx, EventRequestAnalysisSkipped, admitted, map[string]any{
			fieldReasonCode: "analysis_unported", "configured_mode": "enabled",
		})
		c.cfg.Logger.Info(RecordRunGateSkipped, fieldRunID, string(admitted.RunID),
			fieldGate, "request_analysis", fieldReasonCode, "analysis_unported")
	}
	if c.cfg.QualityGateEnabled {
		c.append(ctx, EventRequestQualityGateSkipped, admitted, map[string]any{
			fieldReasonCode: "quality_gate_unported", "configured_mode": "enabled",
		})
		c.cfg.Logger.Info(RecordRunGateSkipped, fieldRunID, string(admitted.RunID),
			fieldGate, "quality_gate", fieldReasonCode, "quality_gate_unported")
	}
	if c.cfg.PlanningToolsEnabled {
		c.append(ctx, EventPlanningToolsSkipped, admitted, map[string]any{
			fieldReasonCode: "tools_unsupported",
		})
		c.cfg.Logger.Info(RecordRunGateSkipped, fieldRunID, string(admitted.RunID),
			fieldGate, "planning_tools", fieldReasonCode, "tools_unsupported")
	}
}

func (c *PlanContinuation) buildPrompt(
	ctx context.Context, request schemas.FactoryRequest, run schemas.Run,
	loaded l1.LoadedBlueprint, parsed l0.ParsedRequestFile,
) (string, error) {
	requested := requestedSkills(parsed.Frontmatter.Skills)
	defaults := loaded.Frontmatter.DefaultSkills.Value
	skills, err := c.cfg.Skills.LoadSkills(ctx, requested, defaults)
	if err != nil {
		return "", err
	}
	model := run.Agent.Model
	if model == "" {
		model = c.cfg.Model
	}
	result, err := l0.AssemblePlanningPrompt(l0.PlanningPromptInput{
		Blueprint: loaded.SystemPrompt, TaskBody: request.Objective, Skills: skills,
		PortalContext: c.cfg.PortalContext, ModelID: model, ContextWindow: c.cfg.ContextWindow,
	})
	if err != nil {
		return "", err
	}
	return result.Prompt, nil
}

func requestedSkills(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var skills []string
	if err := json.Unmarshal(raw, &skills); err != nil {
		return nil
	}
	return skills
}

func (c *PlanContinuation) publishPlan(
	ctx context.Context, admitted AdmittedIngress, plan schemas.Plan,
) (string, error) {
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return "", err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, PlanSlotItem)
	if err != nil {
		return "", err
	}
	encoded, err := schemas.EncodePlan(plan)
	if err != nil {
		return "", err
	}
	published, err := runDir.PublishRunContent(ctx, slot, encoded)
	if err != nil {
		return "", err
	}
	stored, err := runDir.ReadRunContent(ctx, slot)
	if err != nil {
		return "", err
	}
	if _, err = schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		return "", err
	}
	return published.Digest, nil
}

func (c *PlanContinuation) commitPlanState(ctx context.Context, admitted AdmittedIngress, digest string) error {
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, err := tx.RunEvents(admitted.RunID)
		if err != nil {
			return err
		}
		event, err := l0.TransitionRunState(
			admitted.RunID, leaf.Digest(digest), events, leaf.RunStateAwaitingPlanApproval,
		)
		if err != nil {
			return err
		}
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: c.cfg.Clock(),
			},
			Event: event,
		}
		return tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry})
	})
	return err
}

// planViewState carries the parsed plan and trusted facts of one view.
type planViewState struct {
	run     schemas.Run
	request schemas.FactoryRequest
	parsed  l0.ParsedRequestFile
	plan    schemas.Plan
	thought string
	digest  string
}

func (c *PlanContinuation) writeView(
	ctx context.Context, admitted AdmittedIngress, state planViewState,
) error {
	usage, err := c.cfg.Tokens.RunTokenSummary(ctx, admitted.TraceID)
	if err != nil {
		return err
	}
	subject := ""
	if state.plan.Subject.IsSet() {
		subject = state.plan.Subject.Value
	} else if state.parsed.Frontmatter.Subject != nil {
		subject = *state.parsed.Frontmatter.Subject
	}
	targetBranch := state.run.WorkingBranch
	if state.parsed.Frontmatter.TargetBranch != nil && *state.parsed.Frontmatter.TargetBranch != "" {
		targetBranch = *state.parsed.Frontmatter.TargetBranch
	}
	portal := ""
	if admitted.Portal != nil {
		portal = admitted.Portal.Alias
	}
	filename, markdown, err := l0.RenderPlanMarkdown(l0.PlanRenderInput{
		Plan: state.plan, Thought: state.thought, RequestID: string(admitted.RequestID),
		TraceID: admitted.TraceID, AgentRole: state.run.Agent.Blueprint, Model: state.run.Agent.Model,
		Portal: portal, TargetBranch: targetBranch, Subject: subject, CreatedAt: c.cfg.Clock(),
		IncludeReasoning: c.cfg.IncludeReasoning, Usage: usage,
	})
	if err != nil {
		return err
	}
	if err := c.cfg.Views.WritePlanView(ctx, filename, []byte(markdown)); err != nil {
		return err
	}
	c.cfg.Logger.Info(RecordPlanViewWritten, fieldRunID, string(admitted.RunID),
		fieldRequestID, string(state.request.RequestID), fieldPlanDigest, state.digest)
	return nil
}

func (c *PlanContinuation) append(
	ctx context.Context, action string, admitted AdmittedIngress, payload map[string]any,
) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	row := l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
	if _, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{row}); err != nil {
		c.cfg.Logger.Error(recordRunRefused, fieldReasonCode, "audit_unavailable", "event", action)
	}
}

func (c *PlanContinuation) newID() string {
	id, err := c.cfg.NewID()
	if err != nil {
		return ""
	}
	return id
}

// PlanReplyDigest returns the SHA-256 digest of one plan reply.
func PlanReplyDigest(reply []byte) leaf.Digest {
	sum := sha256.Sum256(reply)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

// RequestFileReader reads one watched request file.
type RequestFileReader interface {
	ReadRequestFile(ctx context.Context, name string) ([]byte, error)
}
