package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Execution step journal actions.
const (
	// EventExecutionBaseExported records one verified base export into the work tree.
	EventExecutionBaseExported = "execution.base.exported"
	// EventExecutionStepStarted records one launched execute-step attempt.
	EventExecutionStepStarted = "execution.step.started"
	// EventExecutionStepFailed records one bounded execute-step failure.
	EventExecutionStepFailed = "execution.step.failed"
	// RecordExecutionAttemptQuarantined is the warn log record that names the kept directory of a quarantined step.
	RecordExecutionAttemptQuarantined = "execution.attempt.quarantined"
	// RecordExecutionStepProgressFailed is the warn log record of a failed progress read after a park.
	RecordExecutionStepProgressFailed = "execution.step.progress_failed"
	// RecordExecutionPromptTruncated is the log record of the prompt sections that their budget cut.
	RecordExecutionPromptTruncated = "execution.prompt.truncated"
	// RecordExecutionSkillsDropped is the log record of the ordinary skills that did not fit in the prompt.
	RecordExecutionSkillsDropped = "execution.skills.dropped"
	// RecordExecutionSkillsRefused is the warn log record of the cause of a skill_load_failed park.
	RecordExecutionSkillsRefused = "execution.skills.refused"
	// EventHarnessQuotaDetected is the structured slog record emitted when a harness hits a quota wall.
	EventHarnessQuotaDetected = "harness.quota_detected"
	// EventHandoverPacketWritten is the structured slog record emitted after persisting handover-vN.json.
	EventHandoverPacketWritten = "harness.handover_packet_written"
	// EventHandoverEntered is the structured slog record emitted when a run transitions to Handover.
	EventHandoverEntered = "harness.handover_entered"
)

const (
	minExecutionIterations     = 1
	maxExecutionIterations     = 100
	executionMillisPerSec      = 1000
	selectionNone              = ""
	zeroRevisionLength         = 40
	stepResultOutcomeCompleted = "completed"

	// One tool call adds this estimate to the history.
	executionToolCallTokens = 200
	// The prompt shows at most this size of the parameters that are not a path or overwrite.
	maxActionValueBytes = 128 << 10
	// These parameters leave at least this size of the prompt for the history.
	minHistoryBytes     = 64 << 10
	executionPortalRoot = "."
	fieldSections       = "sections"
	fieldCause          = "cause"
	fieldSkills         = "skills"
	fieldSkillCount     = "skill_count"
	fieldDirectory      = "directory"

	// The refusal record names at most this number of skills.
	maxRefusedSkillNames = 16

	// Park reason for a fail-closed SSE secret screening abort.
	parkReasonSSESecretAborted = "sse_secret_aborted" //nolint:gosec // Structured park reason code.
	// Park reason for a Mode B attempt refused because [delegates] enabled=false.
	parkReasonDelegatesDisabled = "delegates_disabled"

	fieldHarnessID     = "harness_id"
	fieldFromHarness   = "from_harness"
	fieldToHarness     = "to_harness"
	fieldHandoverSeq   = "handover_seq"
	fieldFailoverCount = "failover_count"
	fieldSignalSource  = "signal_source"
	fieldSignal        = "signal"
	fieldDigest        = "digest"
	fieldBytes         = "bytes"

	defaultHandoverTier = "default"
	defaultHandoverGoal = "execute step"
)

// The causes of the refusal record. Each cause has its own operator action.
const (
	// The plan has no skills slot. Submit the request again.
	skillsCauseSlotMissing = "slot_missing"
	// The slot has a storage fault or damaged content. Examine the storage and submit the request again.
	skillsCauseSlotUnreadable = "slot_unreadable"
	// A skill is not installed or is not equal. Review it and submit the request again.
	skillsCauseSkillChanged = "skill_changed"
	// The files of a skill do not load. Repair them and submit the request again.
	skillsCauseSkillUnreadable = "skill_unreadable"
)

// ErrExecutionConfig reports a persisted execution configuration that has no valid core task.
var ErrExecutionConfig = errors.New("execution_config_invalid")

var (
	errExecutionSkillsTooLarge = errors.New("a critical skill does not fit in the prompt")
	errApprovedActionsTooLarge = errors.New("the approved actions do not fit in the prompt")
)

// PortalGitResolver returns the trusted Git port of one active portal binding.
type PortalGitResolver interface {
	Git(ref broker.PortalRef) (broker.PortalGit, error)
}

// BrokerPort is the broker base-export and commit contract of the executor.
type BrokerPort interface {
	ExportBase(
		ctx context.Context, ref broker.PortalRef, base l0.GitOID, sink broker.BaseTreeSink,
	) (l0.BaseExport, error)
	ReadRef(ctx context.Context, ref broker.PortalRef, name string) (l0.GitOID, bool, error)
	TreeOIDOfCommit(ctx context.Context, ref broker.PortalRef, commit l0.GitOID) (l0.GitOID, error)
	CommitStep(ctx context.Context, req broker.CommitRequest) (broker.CommitResult, error)
}

// StepOutcome carries the retained workspace of one finished core step attempt.
type StepOutcome struct {
	Base           l0.BaseExport
	Candidate      l0.TreeManifest
	ScopeDecision  l0.ScopeDecision
	Changes        []l0.TreeChange
	Quarantined    bool
	RefusalReason  string
	AttemptID      string
	Round          int
	Held           bool
	Result         attempt.StepResult
	Outcome        schemas.StepOutcomeEnvelope
	Workspace      AttemptWorkspace
	Proof          attempt.RemovalProof
	Classification leaf.DataClassification
	Taint          DependencyTaint
}

// EffectIntentState is the durable effect-intent decision of one accepted step.
type EffectIntentState struct {
	Action         l0.EffectAction
	Intent         schemas.EffectIntent
	Digest         leaf.Digest
	Receipt        *l1.EffectIntentReceipt
	Status         leaf.EffectStatus
	ObservedResult string
	Progress       l1.StepProgress
	Parked         bool
	Reason         string
	Security       *schemas.SecurityEvent
	Portal         broker.PortalRef // the reference that the intent records
}

// CommitStepOutcome carries the effect outcome and progress after one broker commit.
type CommitStepOutcome struct {
	Action         l0.EffectAction
	Commit         l0.GitOID
	Tree           l0.GitOID
	Round          int
	Result         broker.CommitResult
	EffectStatus   leaf.EffectStatus
	ObservedResult string
	Parked         bool
	Reason         string
	ScopeDecision  l0.ScopeDecision
	Changes        []l0.TreeChange
	Progress       l1.StepProgress
	IntentReceipt  l1.EffectIntentReceipt
}

// ReconcileOutcome carries the effect status and progress after one reconciliation pass.
type ReconcileOutcome struct {
	Status   leaf.EffectStatus
	Progress l1.StepProgress
	Parked   bool
	Reason   string
}

// StepExecutor runs one approved core plan step and its durable effect authority.
type StepExecutor interface {
	ExecuteStep(ctx context.Context, run leaf.RunID, step int, grant schemas.ApprovalGrant) (StepOutcome, error)
	CommitAcceptedStep(
		ctx context.Context, run leaf.RunID, step int, grant schemas.ApprovalGrant, outcome StepOutcome,
	) (CommitStepOutcome, error)
	IssueEffectIntent(
		ctx context.Context, run leaf.RunID, step int, grant schemas.ApprovalGrant, outcome StepOutcome,
	) (EffectIntentState, error)
	ReconcilePendingEffect(ctx context.Context, run leaf.RunID) (ReconcileOutcome, error)
}

// HarnessDriver executes one isolated external harness attempt for a plan step.
type HarnessDriver interface {
	Execute(ctx context.Context, req harness.ExecuteRequest) (harness.ExecuteResult, error)
}

// StepExecutorConfig carries the executor dependencies.
type StepExecutorConfig struct {
	ExecutionRuntime
	Parks             *ParkWriter
	Progress          l1.StepProgressReader
	Approvals         l1.ApprovalReader
	Submissions       l1.PortalSubmissionReader
	Portals           l1.RunPortalReader
	Lease             l1.EffectLease
	Git               PortalGitResolver
	Broker            BrokerPort
	IgnoreCheck       l0.IgnoreCheck
	Attempts          *AttemptCoordinator
	Blueprints        l1.BlueprintSource
	Config            func() PlanningConfigSnapshot
	CommandRunner     CommandRunner
	HarnessDriver     HarnessDriver
	HarnessManifest   *schemas.HarnessManifest
	HarnessFallbacks  []schemas.HarnessManifest
	ProviderSelection l0.ProviderSelection
	Image             string
	ContextWindow     int64
	BudgetPolicy      l0.PromptBudgetPolicy
	Skills            SkillCatalogReader
}

type stepExecutor struct {
	cfg StepExecutorConfig
}

// NewStepExecutor validates the startup image, provider selection and dependencies.
func NewStepExecutor(cfg StepExecutorConfig) (*stepExecutor, error) {
	if cfg.Parks == nil || attempt.ValidateImageDigest(cfg.Image) != nil ||
		!SupportsStepExecution(cfg.ProviderSelection.Provider) ||
		!hasExecutionDependencies(cfg) {
		return nil, ErrInvalidStartup
	}
	cfg.ExecutionRuntime = cfg.withDefaultLogger()
	return &stepExecutor{cfg: cfg}, nil
}

// SupportsStepExecution reports whether an approved step can run on the provider.
func SupportsStepExecution(provider leaf.ProviderType) bool {
	return provider == leaf.ProviderMock || provider == leaf.ProviderOpenAIChat
}

func hasExecutionDependencies(cfg StepExecutorConfig) bool {
	return cfg.valid(false) && cfg.Progress != nil && cfg.Approvals != nil &&
		cfg.Submissions != nil && cfg.Portals != nil && cfg.Lease != nil &&
		cfg.Git != nil && cfg.Broker != nil && cfg.IgnoreCheck != nil && cfg.Attempts != nil &&
		cfg.Blueprints != nil && cfg.Config != nil && cfg.ContextWindow > 0 && cfg.Skills != nil
}

type executionBinding struct {
	run       schemas.Run
	plan      schemas.Plan
	step      schemas.PlanStep
	grant     schemas.ApprovalGrant
	blueprint l1.LoadedBlueprint
	objective string
	alias     string
	skills    []l0.SkillMatch
}

type executionBindingError struct{ reason string }

func (e *executionBindingError) Error() string { return e.reason }

// skillsRefusal holds the cause of a refused skills load and the affected skills, when they are known.
type skillsRefusal struct {
	cause  string
	skills []string
}

type executionBaseExportedPayload struct {
	RunID        leaf.RunID `json:"run_id"`
	Step         int        `json:"step"`
	Round        int        `json:"round"`
	Commit       string     `json:"commit"`
	ObjectFormat string     `json:"object_format"`
	Entries      int        `json:"entries"`
	Bytes        int64      `json:"bytes"`
}

type executionStepStartedPayload struct {
	RunID      leaf.RunID `json:"run_id"`
	Step       int        `json:"step"`
	Round      int        `json:"round"`
	AttemptID  string     `json:"attempt_id"`
	BaseCommit string     `json:"base_commit"`
}

type executionStepFailedPayload struct {
	RunID  leaf.RunID `json:"run_id"`
	Step   int        `json:"step"`
	Round  int        `json:"round"`
	Reason string     `json:"reason"`
}

// ExecuteStep prepares, exports, runs and inspects one core plan step attempt.
func (s *stepExecutor) ExecuteStep(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
) (StepOutcome, error) {
	if s == nil {
		return StepOutcome{}, ErrInvalidStartup
	}
	snapshot := s.cfg.Config()
	runCtx, parkReason, err := s.prepareRunContext(
		ctx, runID, step, grant, snapshot,
	)
	if err != nil {
		return StepOutcome{}, err
	}
	if parkReason != "" {
		if parkReason == AttemptReasonAttemptTimeout {
			if journalErr := s.appendStepFailed(
				ctx, runID, step, runCtx.round, parkReason,
			); journalErr != nil {
				return StepOutcome{}, journalErr
			}
		}
		return StepOutcome{}, s.park(ctx, runID, parkReason, grant)
	}
	skills, refusal := s.loadPlanSkills(ctx, runID)
	if refusal != nil {
		if ctx.Err() != nil {
			return StepOutcome{}, ctx.Err()
		}
		s.recordSkillsRefused(runID, step, *refusal)
		return StepOutcome{}, s.park(ctx, runID, reasonSkillLoadFailed, grant)
	}
	runCtx.binding.skills = skills
	spec, err := s.buildCoreExecutionTask(
		runCtx.binding, runCtx.snapshot, runCtx.portalRef.Alias, runID, step,
	)
	if err != nil {
		return StepOutcome{}, s.park(ctx, runID, executionTaskRefusal(err), grant)
	}
	prepared, err := s.prepareAttempt(
		ctx, spec, runCtx.timeoutMS, runCtx.classification, runCtx.taint,
	)
	if err != nil {
		return StepOutcome{}, err
	}
	defer func() { _ = prepared.Release() }()
	return s.exportAndExecute(ctx, runID, step, grant, runCtx, spec, prepared)
}

type executionContext struct {
	binding        executionBinding
	snapshot       PlanningConfigSnapshot
	round          int
	timeoutMS      int64
	portalRef      broker.PortalRef
	format         l0.GitObjectFormat
	baseCommit     l0.GitOID
	runBase        l0.GitOID
	classification leaf.DataClassification
	taint          DependencyTaint
}

func (s *stepExecutor) prepareRunContext(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	snapshot PlanningConfigSnapshot,
) (executionContext, string, error) {
	binding, err := s.loadBinding(ctx, runID, step, grant, snapshot)
	if err != nil {
		if refusal, ok := errors.AsType[*executionBindingError](err); ok {
			return executionContext{}, bindingReason(refusal.reason), nil
		}
		return executionContext{}, "", err
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return executionContext{}, "", err
	}
	round, err := l1.NextRound(progress, step)
	if err != nil {
		return executionContext{}, "", err
	}
	if progress.AttemptID != "" && (progress.AttemptRound != round || progress.AttemptStep != step) {
		return executionContext{}, "", l1.ErrStepNotPending
	}
	timeoutMS, timeoutOK := executionTimeoutMS(snapshot.Config.Agents.TimeoutSec)
	if !timeoutOK {
		return executionContext{round: round}, AttemptReasonAttemptTimeout, nil
	}
	portalRef, bound, err := s.runPortalRef(ctx, runID, grant)
	if err != nil {
		return executionContext{}, "", err
	}
	if !bound {
		return executionContext{}, PlanReasonApprovalBindingMissing, nil
	}
	format, baseCommit, err := s.resolveBase(ctx, binding, round, progress, portalRef)
	if err != nil {
		if refusal, ok := errors.AsType[*executionBindingError](err); ok {
			return executionContext{}, bindingReason(refusal.reason), nil
		}
		return executionContext{}, "", err
	}
	runBase, err := trustedRunBaseOID(format, binding.run.Repository.BaseSHA, progress, baseCommit)
	if err != nil {
		return executionContext{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	classification, taint := dependencyTrust(snapshot.Config.Portals, portalRef.Alias)
	return executionContext{
		binding: binding, snapshot: snapshot, round: round, timeoutMS: timeoutMS,
		portalRef: portalRef, format: format, baseCommit: baseCommit, runBase: runBase,
		classification: classification, taint: taint,
	}, "", nil
}

func trustedRunBaseOID(
	format l0.GitObjectFormat, baseRevision string, progress l1.StepProgress, resolved l0.GitOID,
) (l0.GitOID, error) {
	placeholder := strings.Repeat("0", zeroRevisionLength)
	if baseRevision == placeholder || baseRevision == string(l0.ZeroGitOID(format)) {
		if progress.RunBase != "" {
			baseOID, err := l0.ParseGitOID(format, progress.RunBase)
			if err != nil || baseOID == l0.ZeroGitOID(format) {
				return "", errors.New("run base oid invalid")
			}
			return baseOID, nil
		}
		if resolved == l0.ZeroGitOID(format) {
			return "", errors.New("base oid invalid")
		}
		return resolved, nil
	}
	baseOID, err := l0.ParseGitOID(format, baseRevision)
	if err != nil || baseOID == l0.ZeroGitOID(format) {
		return "", errors.New("base oid invalid")
	}
	return baseOID, nil
}

// prepareAttempt waits while another attempt, such as a planning attempt, holds the single slot.
func (s *stepExecutor) prepareAttempt(
	ctx context.Context, spec *ExecuteStepSpec, timeoutMS int64,
	classification leaf.DataClassification, taint DependencyTaint,
) (*PreparedAttempt, error) {
	req := AttemptRunRequest{
		Image: s.cfg.Image, Task: AttemptTaskExecuteStep, TraceID: string(spec.RunID),
		RunID: spec.RunID, Step: spec.Step, TimeoutMS: timeoutMS,
		Classification: classification, DependencyTaint: taint, ExecuteStep: spec,
	}
	for {
		prepared, err := s.cfg.Attempts.PrepareExecution(ctx, req)
		if !errors.Is(err, ErrAttemptBusy) {
			return prepared, err
		}
		if !s.cfg.Attempts.WaitForSlot(ctx) {
			return nil, ctx.Err()
		}
	}
}

func (s *stepExecutor) exportAndExecute(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	runCtx executionContext, spec *ExecuteStepSpec, prepared *PreparedAttempt,
) (StepOutcome, error) {
	execWS, ok := prepared.Workspace().(ExecutionWorkspace)
	if !ok {
		return StepOutcome{}, s.failPrepared(
			ctx, runID, step, runCtx.round, grant, prepared, parkReasonExportFailed,
		)
	}
	base, err := s.cfg.Broker.ExportBase(
		ctx, runCtx.portalRef, runCtx.baseCommit, execWS.BaseTreeSink(),
	)
	if err != nil {
		if ctx.Err() != nil {
			_ = prepared.releaseWorkspace()
			return StepOutcome{}, ctx.Err()
		}
		return StepOutcome{}, s.failPrepared(
			ctx, runID, step, runCtx.round, grant, prepared, parkReasonExportFailed,
		)
	}
	if err := s.appendRow(ctx, runID, EventExecutionBaseExported, executionBaseExportedPayload{
		RunID: runID, Step: step, Round: runCtx.round, Commit: string(base.Commit),
		ObjectFormat: string(base.ObjectFormat), Entries: base.Entries, Bytes: base.Bytes,
	}); err != nil {
		_ = prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	if err := s.appendRow(ctx, runID, EventExecutionStepStarted, executionStepStartedPayload{
		RunID: runID, Step: step, Round: runCtx.round, AttemptID: prepared.AttemptID(),
		BaseCommit: string(runCtx.baseCommit),
	}); err != nil {
		_ = prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	if s.cfg.HarnessDriver != nil && s.cfg.HarnessManifest != nil {
		return s.executeHarnessStep(ctx, harnessStepInput{
			runID: runID, step: step, grant: grant, runCtx: runCtx,
			spec: spec, prepared: prepared, execWS: execWS, base: base,
		})
	}
	response := s.cfg.Attempts.RunPrepared(ctx, prepared)
	return s.finishExecution(ctx, stepAttemptState{
		runID: runID, step: step, round: runCtx.round, grant: grant, stepPlan: runCtx.binding.step,
		prepared: prepared, base: base, format: runCtx.format, response: response,
		portalRef: runCtx.portalRef, runBase: runCtx.runBase,
		approvedPaths:  approvedPlanPaths(runCtx.binding.plan),
		classification: runCtx.classification, taint: runCtx.taint,
	})
}

type harnessStepInput struct {
	runID    leaf.RunID
	step     int
	grant    schemas.ApprovalGrant
	runCtx   executionContext
	spec     *ExecuteStepSpec
	prepared *PreparedAttempt
	execWS   ExecutionWorkspace
	base     l0.BaseExport
}

func (s *stepExecutor) executeHarnessStep(ctx context.Context, in harnessStepInput) (StepOutcome, error) {
	taint := harnessTaint(in.runCtx)
	current := *s.cfg.HarnessManifest
	baseManifest := in.base.Manifest
	prompt := in.spec.Prompt
	failoverCount := 0
	handoverSeq := 0
	var tried []string
	var allStripped []string

	for {
		req := s.buildHarnessRequest(in, current, prompt, taint, baseManifest)
		res, err := s.cfg.HarnessDriver.Execute(ctx, req)
		allStripped = append(allStripped, res.StrippedPaths...)
		if outcome, done, outErr := s.evaluateHarnessAttempt(ctx, in, res, err); done {
			return outcome, outErr
		}
		quota := harness.DetectQuotaWall(current.QuotaSignals, res)
		if !quota.Matched {
			res.Candidate = harness.RestoreStrippedEntries(in.base.Manifest, res.Candidate, allStripped)
			return s.finishHarnessOutcome(ctx, in, res)
		}
		baseManifest = harness.PruneStrippedFromManifest(baseManifest, res.StrippedPaths)

		nextSeq, seqErr := s.advanceHandoverSeq(ctx, in.runID, handoverSeq)
		if seqErr != nil {
			_ = in.prepared.releaseWorkspace()
			return StepOutcome{}, seqErr
		}
		handoverSeq = nextSeq

		next, done, hoErr := s.handleHarnessQuotaHandover(ctx, harnessQuotaContext{
			stepIn:        in,
			current:       current,
			res:           res,
			quota:         quota,
			taint:         taint,
			handoverSeq:   handoverSeq,
			failoverCount: failoverCount,
			tried:         tried,
		})
		if hoErr != nil || done {
			return next.outcome, hoErr
		}
		current = *next.NextHarness
		failoverCount = next.NextCount
		tried = next.TriedHarnesses
		prompt = in.spec.Prompt + "\n\nHandoverPacket:\n" + string(next.packetRaw)
	}
}

func harnessTaint(runCtx executionContext) schemas.HandoverTaint {
	if runCtx.taint == DependencyTaintLocalOnly ||
		runCtx.classification == leaf.DataClassificationRestricted {
		return schemas.HandoverTaintLocalOnly
	}
	return schemas.HandoverTaintNone
}

func (s *stepExecutor) buildHarnessRequest(
	in harnessStepInput,
	manifest schemas.HarnessManifest,
	prompt string,
	taint schemas.HandoverTaint,
	baseManifest l0.TreeManifest,
) harness.ExecuteRequest {
	return harness.ExecuteRequest{
		AttemptID:        in.prepared.AttemptID(),
		Manifest:         manifest,
		WorkDir:          in.execWS.WorkDir(),
		IPCDir:           in.prepared.Workspace().IPCDir(),
		Prompt:           prompt,
		Timeout:          time.Duration(in.runCtx.timeoutMS) * time.Millisecond,
		Delegates:        in.runCtx.snapshot.Config.Delegates,
		ObjectFormat:     in.runCtx.format,
		BaseManifest:     baseManifest,
		HasBaseManifest:  true,
		StepPlan:         in.runCtx.binding.step,
		IgnoreCheck:      s.cfg.IgnoreCheck,
		SensitivityTaint: taint,
	}
}

func (s *stepExecutor) evaluateHarnessAttempt(
	ctx context.Context, in harnessStepInput, res harness.ExecuteResult, err error,
) (StepOutcome, bool, error) {
	if res.LeakAborted {
		out, parkErr := s.parkHarnessLeakAbort(ctx, in)
		return out, true, parkErr
	}
	if err != nil {
		out, failErr := s.failHarnessError(ctx, in, err)
		return out, true, failErr
	}
	if l0.CheckCandidateMarkers(in.base.Manifest, res.Candidate) != nil {
		out, failErr := s.failAccepted(ctx, s.harnessAttemptState(in), parkReasonUnsupportedTreeEntry)
		return out, true, failErr
	}
	if len(res.ScopeDecision.Outside) > 0 || res.Quarantined {
		out, finErr := s.finishHarnessOutcome(ctx, in, res)
		return out, true, finErr
	}
	return StepOutcome{}, false, nil
}

func (s *stepExecutor) advanceHandoverSeq(ctx context.Context, runID leaf.RunID, current int) (int, error) {
	if current > 0 {
		return current + 1, nil
	}
	return s.nextHandoverSeq(ctx, runID)
}

type harnessQuotaContext struct {
	stepIn        harnessStepInput
	current       schemas.HarnessManifest
	res           harness.ExecuteResult
	quota         harness.QuotaDetectionResult
	taint         schemas.HandoverTaint
	handoverSeq   int
	failoverCount int
	tried         []string
}

type harnessHandoverStep struct {
	harness.FailoverDecision
	packetRaw []byte
	outcome   StepOutcome
}

type handoverPersistInput struct {
	stepIn        harnessStepInput
	fromHarness   string
	toHarness     string
	taint         schemas.HandoverTaint
	handoverSeq   int
	failoverCount int
	tried         []string
	changes       []l0.TreeChange
}

func (s *stepExecutor) handleHarnessQuotaHandover(
	ctx context.Context, hc harnessQuotaContext,
) (harnessHandoverStep, bool, error) {
	in := hc.stepIn
	s.cfg.Logger.Warn(
		EventHarnessQuotaDetected,
		fieldRunID, string(in.runID),
		fieldStep, in.step,
		fieldAttemptID, in.prepared.AttemptID(),
		fieldHarnessID, hc.current.ID,
		fieldSignalSource, string(hc.quota.Source),
		fieldSignal, hc.quota.Signal,
		fieldFailoverCount, hc.failoverCount,
	)

	decision := harness.DecideFailover(hc.current.ID, hc.failoverCount, hc.tried, s.cfg.HarnessFallbacks)
	toHarness := ""
	packetFailoverCount := hc.failoverCount
	if decision.Allowed && decision.NextHarness != nil {
		toHarness = decision.NextHarness.ID
		packetFailoverCount = decision.NextCount
	}

	rawPacket, digest, err := s.persistHandoverPacket(ctx, handoverPersistInput{
		stepIn:        in,
		fromHarness:   hc.current.ID,
		toHarness:     toHarness,
		taint:         hc.taint,
		handoverSeq:   hc.handoverSeq,
		failoverCount: packetFailoverCount,
		tried:         decision.TriedHarnesses,
		changes:       hc.res.Changes,
	})
	if err != nil {
		_ = in.prepared.releaseWorkspace()
		return harnessHandoverStep{}, true, err
	}

	if err := s.transitionRunState(ctx, in.runID, digest, leaf.RunStateHandover); err != nil {
		_ = in.prepared.releaseWorkspace()
		return harnessHandoverStep{}, true, err
	}
	s.cfg.Logger.Info(
		EventHandoverEntered,
		fieldRunID, string(in.runID),
		fieldStep, in.step,
		fieldHandoverSeq, hc.handoverSeq,
		fieldFromHarness, hc.current.ID,
		fieldToHarness, toHarness,
		fieldFailoverCount, packetFailoverCount,
	)

	if !decision.Allowed || decision.NextHarness == nil {
		releaseErr := in.prepared.releaseWorkspace()
		if parkErr := s.park(ctx, in.runID, decision.Reason, in.grant); parkErr != nil {
			return harnessHandoverStep{}, true, parkErr
		}
		if releaseErr != nil {
			return harnessHandoverStep{}, true, releaseErr
		}
		return harnessHandoverStep{
			outcome: StepOutcome{
				Base:          in.base,
				AttemptID:     in.prepared.AttemptID(),
				Round:         in.runCtx.round,
				RefusalReason: decision.Reason,
			},
		}, true, nil
	}

	if err := s.transitionRunState(ctx, in.runID, digest, leaf.RunStateExecuting); err != nil {
		_ = in.prepared.releaseWorkspace()
		return harnessHandoverStep{}, true, err
	}
	return harnessHandoverStep{FailoverDecision: decision, packetRaw: rawPacket}, false, nil
}

func (s *stepExecutor) nextHandoverSeq(ctx context.Context, runID leaf.RunID) (int, error) {
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return 0, err
	}
	return directory.NextHandoverSeq(ctx)
}

func (s *stepExecutor) harnessAttemptState(in harnessStepInput) stepAttemptState {
	return stepAttemptState{
		runID: in.runID, step: in.step, round: in.runCtx.round, grant: in.grant,
		stepPlan: in.runCtx.binding.step, prepared: in.prepared, base: in.base, format: in.runCtx.format,
		portalRef: in.runCtx.portalRef, runBase: in.runCtx.runBase,
		approvedPaths: approvedPlanPaths(in.runCtx.binding.plan),
	}
}

func (s *stepExecutor) persistHandoverPacket(
	ctx context.Context, pi handoverPersistInput,
) ([]byte, leaf.Digest, error) {
	in := pi.stepIn
	tier := strings.TrimSpace(in.runCtx.binding.run.Agent.Blueprint)
	if tier == "" {
		tier = defaultHandoverTier
	}
	goal := strings.TrimSpace(in.runCtx.binding.objective)
	if goal == "" {
		goal = strings.TrimSpace(in.runCtx.binding.step.Description)
	}
	if goal == "" {
		goal = defaultHandoverGoal
	}
	_, raw, err := harness.BuildHandoverPacket(harness.HandoverPacketInput{
		RunID:            string(in.runID),
		TraceID:          string(in.runID),
		HandoverSeq:      pi.handoverSeq,
		FailoverCount:    pi.failoverCount,
		TriedHarnesses:   pi.tried,
		Trigger:          schemas.HandoverTriggerQuotaExceeded,
		FromHarness:      pi.fromHarness,
		ToHarness:        pi.toHarness,
		Tier:             tier,
		SensitivityTaint: pi.taint,
		Goal:             goal,
		FrozenPlanDigest: string(in.grant.PlanDigest),
		Changes:          pi.changes,
	})
	if err != nil {
		return nil, "", err
	}
	directory, err := s.cfg.Runs(in.runID)
	if err != nil {
		return nil, "", err
	}
	digest, err := directory.WriteHandoverPacket(ctx, pi.handoverSeq, raw)
	if err != nil {
		return nil, "", err
	}
	s.cfg.Logger.Info(
		EventHandoverPacketWritten,
		fieldRunID, string(in.runID),
		fieldStep, in.step,
		fieldHandoverSeq, pi.handoverSeq,
		fieldFromHarness, pi.fromHarness,
		fieldToHarness, pi.toHarness,
		fieldFailoverCount, pi.failoverCount,
		fieldDigest, string(digest),
		fieldBytes, len(raw),
	)
	return raw, digest, nil
}

func (s *stepExecutor) transitionRunState(
	ctx context.Context, runID leaf.RunID, digest leaf.Digest, target leaf.RunState,
) error {
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		event, transErr := l0.TransitionRunState(runID, digest, events, target)
		if transErr != nil {
			return transErr
		}
		id, idErr := s.cfg.NewID()
		if idErr != nil {
			return idErr
		}
		return tx.AppendFactoryEvents(runID, []l1.FactoryJournalEntry{{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: s.cfg.Clock(),
			},
			Event: event,
		}})
	})
	return err
}

func (s *stepExecutor) parkHarnessLeakAbort(ctx context.Context, in harnessStepInput) (StepOutcome, error) {
	// Fail-closed leak park: never retry or hand over on SSE secret abort, and release the workspace.
	releaseErr := in.prepared.Release()
	if parkErr := s.park(ctx, in.runID, parkReasonSSESecretAborted, in.grant); parkErr != nil {
		return StepOutcome{}, parkErr
	}
	if releaseErr != nil {
		return StepOutcome{}, releaseErr
	}
	return StepOutcome{
		Base:          in.base,
		AttemptID:     in.prepared.AttemptID(),
		Round:         in.runCtx.round,
		Quarantined:   true,
		RefusalReason: parkReasonSSESecretAborted,
	}, nil
}

func (s *stepExecutor) failHarnessError(
	ctx context.Context, in harnessStepInput, err error,
) (StepOutcome, error) {
	reason := AttemptReasonAttemptFailed
	if errors.Is(err, harness.ErrDelegatesDisabled) {
		reason = parkReasonDelegatesDisabled
	} else if errors.Is(err, attempt.ErrUnsupportedProfile) {
		reason = attempt.ErrUnsupportedProfile.Error()
	}
	if failErr := s.failPrepared(
		ctx, in.runID, in.step, in.runCtx.round, in.grant, in.prepared, reason,
	); failErr != nil {
		return StepOutcome{}, failErr
	}
	return StepOutcome{
		Base: in.base, AttemptID: in.prepared.AttemptID(), Round: in.runCtx.round, RefusalReason: reason,
	}, nil
}

func (s *stepExecutor) finishHarnessOutcome(
	ctx context.Context, in harnessStepInput, res harness.ExecuteResult,
) (StepOutcome, error) {
	in.prepared.completeHarness()
	state := s.harnessAttemptState(in)
	if l0.CheckCandidateMarkers(in.base.Manifest, res.Candidate) != nil {
		return s.failAccepted(ctx, state, parkReasonUnsupportedTreeEntry)
	}
	outcome := StepOutcome{
		Base:          in.base,
		Candidate:     res.Candidate,
		ScopeDecision: res.ScopeDecision,
		Changes:       res.Changes,
		AttemptID:     in.prepared.AttemptID(),
		Round:         in.runCtx.round,
		Workspace:     in.prepared.Workspace(),
		Proof:         in.prepared.Proof(),
	}
	if len(res.ScopeDecision.Outside) > 0 || res.Quarantined {
		held, released, qErr := s.quarantineHeld(ctx, in.runID, in.step, in.runCtx.round, in.grant, outcome)
		if qErr != nil && !released {
			_ = in.prepared.releaseWorkspace()
		}
		return held, qErr
	}
	if res.ExitCode != 0 || res.ACPErrorCode != 0 || strings.TrimSpace(res.ACPErrorMessage) != "" {
		return s.failAccepted(ctx, state, AttemptReasonAttemptFailed)
	}
	tampered, tamperErr := s.checkCompletedTamper(ctx, state, res.Candidate)
	if tamperErr != nil {
		return s.failAccepted(ctx, state, parkReasonExportFailed)
	}
	if tampered {
		return s.finishCompletedTamper(state)
	}
	if len(res.ScopeDecision.IgnoredMoves) > 0 {
		return s.failAccepted(ctx, state, parkReasonMoveIgnored)
	}
	if _, err := l0.TreeObjectOID(l0.WithoutIgnored(res.Candidate, res.ScopeDecision.IgnoredDropped)); err != nil {
		return s.failAccepted(ctx, state, parkReasonUnsupportedTreeEntry)
	}
	if err := s.recordScopeFlags(ctx, in.runID, in.step, res.ScopeDecision); err != nil {
		_ = in.prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	return outcome, nil
}

func (s *stepExecutor) loadBinding(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	snapshot PlanningConfigSnapshot,
) (executionBinding, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil || step < 1 {
		return executionBinding{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	approval, err := s.loadApproval(ctx, runID)
	if err != nil {
		return executionBinding{}, err
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return executionBinding{}, err
	}
	run, alias, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		return executionBinding{}, err
	}
	stepPlan, plan, err := loadPlanStep(ctx, s.cfg.Approvals, directory, runID, step, grant)
	if err != nil {
		return executionBinding{}, err
	}
	stored, err := s.loadGrant(ctx, directory, grant)
	if err != nil {
		return executionBinding{}, err
	}
	if stored != grant || !grantHasCoreScope(stored, run, runID) ||
		!approvalMatchesBinding(approval, run, stored, runID) {
		return executionBinding{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	blueprint, err := l1.LoadBlueprint(
		ctx, s.cfg.Blueprints, run.Agent.Blueprint, snapshot.Config.Agents.DefaultModel,
	)
	if err != nil {
		return executionBinding{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	objective, err := s.loadObjective(ctx, directory, run)
	if err != nil {
		return executionBinding{}, err
	}
	return executionBinding{
		run: run, plan: plan, step: stepPlan, grant: stored, blueprint: blueprint,
		objective: objective, alias: alias,
	}, nil
}

func (s *stepExecutor) loadApproval(
	ctx context.Context, runID leaf.RunID,
) (l1.PlanApprovalState, error) {
	approval, found, err := s.cfg.Approvals.PlanApprovalByRun(ctx, runID)
	if err != nil {
		return l1.PlanApprovalState{}, err
	}
	if !found || approval.RunID != runID || approval.Outcome != planApprovalOutcome {
		return l1.PlanApprovalState{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return approval, nil
}

func approvalMatchesBinding(
	approval l1.PlanApprovalState, run schemas.Run, stored schemas.ApprovalGrant, runID leaf.RunID,
) bool {
	return approval.RequestID == run.RequestID && approval.RepositoryID == run.Repository.ID &&
		grantMatchesApproval(stored, approval, run, runID)
}

func loadRunAndAlias(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
) (schemas.Run, string, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return schemas.Run{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	runBytes, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.Run{}, "", bindingReadError(err)
	}
	run, err := schemas.DecodeRun(runBytes, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return schemas.Run{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	alias, ok := l0.RepositoryAlias(run.Repository.ID)
	if !ok {
		return schemas.Run{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return run, alias, nil
}

func loadPlanStep(
	ctx context.Context, revisions l1.PlanRevisionReader, directory *l1.RunDirectory,
	runID leaf.RunID, step int, grant schemas.ApprovalGrant,
) (schemas.PlanStep, schemas.Plan, error) {
	active, err := resolveActivePlan(ctx, revisions, directory, runID)
	if err != nil {
		return schemas.PlanStep{}, schemas.Plan{}, bindingReadError(err)
	}
	if active.digest != grant.PlanDigest || PlanReplyDigest(active.raw) != grant.PlanDigest {
		return schemas.PlanStep{}, schemas.Plan{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	plan, err := schemas.DecodePlan(active.raw, schemas.DefaultLimits())
	if err == nil {
		err = l0.ValidateCoreExecutionPlan(plan)
	}
	if err != nil {
		return schemas.PlanStep{}, schemas.Plan{}, storedPlanRefusal(err)
	}
	if !plan.Steps.IsSet() || step > len(plan.Steps.Value) || plan.Steps.Value[step-1].Step != step {
		return schemas.PlanStep{}, schemas.Plan{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return plan.Steps.Value[step-1], plan, nil
}

// storedPlanRefusal names an invalid write action. Every other fault of a stored plan is a lost binding.
func storedPlanRefusal(err error) error {
	refused, ok := errors.AsType[*l0.PlanApprovalError](err)
	if ok && refused.Reason == PlanReasonInvalidWriteAction {
		return &executionBindingError{reason: refused.Reason}
	}
	return &executionBindingError{reason: PlanReasonApprovalBindingMissing}
}

func bindingReadError(err error) error {
	if planBindingError(err) {
		return &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return err
}

func bindingReason(reason string) string {
	if reason == "" {
		return PlanReasonApprovalBindingMissing
	}
	return reason
}

func (s *stepExecutor) loadGrant(
	ctx context.Context, directory *l1.RunDirectory, grant schemas.ApprovalGrant,
) (schemas.ApprovalGrant, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, string(grant.GrantID))
	if err != nil {
		return schemas.ApprovalGrant{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.ApprovalGrant{}, bindingReadError(err)
	}
	stored, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil || stored.PlanDigest == "" || stored.ValidationDigest == "" ||
		stored.RepositoryID == "" || stored.PortalGeneration == 0 || stored.BaseRevision == "" ||
		stored.PolicyRevision == "" {
		return schemas.ApprovalGrant{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return stored, nil
}

func grantHasCoreScope(grant schemas.ApprovalGrant, run schemas.Run, runID leaf.RunID) bool {
	return grant.GrantID != "" && grant.PlanDigest != "" && grant.ContentDigest == grant.PlanDigest &&
		grant.RepositoryID == run.Repository.ID && grant.ResourceID == run.Repository.ID &&
		grant.TenantID == approvalTenant(run) && grant.PortalGeneration > 0 &&
		grant.BaseRevision != "" && grant.PolicyRevision != "" &&
		grant.OperationID == leaf.OperationID(planGrantOperationPrefix+string(runID))
}

// recordSkillsRefused logs the cause and a bounded number of skill IDs. An error text can have a host path.
func (s *stepExecutor) recordSkillsRefused(runID leaf.RunID, step int, refusal skillsRefusal) {
	names := append([]string{}, refusal.skills[:min(len(refusal.skills), maxRefusedSkillNames)]...)
	s.cfg.Logger.Warn(RecordExecutionSkillsRefused, fieldRunID, string(runID), fieldStep, step,
		fieldCause, refusal.cause, fieldSkills, names, fieldSkillCount, len(refusal.skills))
}

// loadPlanSkills returns the skills that planning used. The names, the file digests and the critical flags must
// be equal to the skills slot. The returned text comes from the same read as the compared digest.
func (s *stepExecutor) loadPlanSkills(
	ctx context.Context, runID leaf.RunID,
) ([]l0.SkillMatch, *skillsRefusal) {
	planned, refusal := s.plannedSkills(ctx, runID)
	// A load without names selects skills by their triggers.
	if refusal != nil || len(planned) == 0 {
		return nil, refusal
	}
	names := make([]string, 0, len(planned))
	for _, skill := range planned {
		names = append(names, skill.ID)
	}
	loaded, err := s.cfg.Skills.LoadSkills(ctx, SkillLoadRequest{Requested: names})
	if err != nil {
		refusal = &skillsRefusal{cause: skillsCauseSkillUnreadable}
		if loadErr, ok := errors.AsType[*SkillLoadError](err); ok {
			refusal.skills = []string{loadErr.SkillID}
		}
		return nil, refusal
	}
	var matched []l0.SkillMatch
	if loaded.Skills != nil {
		matched = loaded.Skills.Matched
	}
	entries := resolvedSkillEntries(matched)
	if slices.Equal(entries, planned) {
		return matched, nil
	}
	refusal = &skillsRefusal{cause: skillsCauseSkillChanged}
	for _, skill := range planned {
		if !slices.Contains(entries, skill) {
			refusal.skills = append(refusal.skills, skill.ID)
		}
	}
	return nil, refusal
}

// plannedSkills reads the skills slot of the run.
func (s *stepExecutor) plannedSkills(
	ctx context.Context, runID leaf.RunID,
) ([]l1.ResolvedSkill, *skillsRefusal) {
	unreadable := &skillsRefusal{cause: skillsCauseSlotUnreadable}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return nil, unreadable
	}
	raw, err := readPlanningSlot(ctx, directory, l1.RunSlotSkills, SkillsSlotItem)
	if err != nil {
		if missing, ok := errors.AsType[*planRefusalError](err); ok && missing.reason == PlanReasonNotFound {
			return nil, &skillsRefusal{cause: skillsCauseSlotMissing}
		}
		return nil, unreadable
	}
	planned, err := l1.DecodeResolvedSkillsState(raw)
	if err != nil {
		return nil, unreadable
	}
	return planned.Skills, nil
}

func (s *stepExecutor) loadObjective(
	ctx context.Context, directory *l1.RunDirectory, run schemas.Run,
) (string, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	if err != nil {
		return "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return "", bindingReadError(err)
	}
	request, err := schemas.DecodeFactoryRequest(raw, schemas.DefaultLimits())
	if err != nil || request.RequestID != run.RequestID {
		return "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return request.Objective, nil
}

func executionTimeoutMS(seconds float64) (int64, bool) {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return 0, false
	}
	milliseconds := int64(math.Round(seconds * executionMillisPerSec))
	if milliseconds < attempt.MinAttemptTimeout.Milliseconds() ||
		milliseconds > attempt.MaxAttemptTimeout.Milliseconds() {
		return 0, false
	}
	return milliseconds, true
}

func (s *stepExecutor) resolveBase(
	ctx context.Context, binding executionBinding, round int,
	progress l1.StepProgress, portalRef broker.PortalRef,
) (l0.GitObjectFormat, l0.GitOID, error) {
	if s.cfg.Git == nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	git, err := s.cfg.Git.Git(portalRef)
	if err != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	firstRound := binding.step.Step == 1 && round == 1
	baseRef := binding.run.Repository.BaseRef
	recorded := firstRound && progress.ExportedBase != ""
	if recorded {
		baseRef = progress.ExportedBase // the branch can move after the first export
	}
	format, resolved, err := git.ResolveBase(ctx, portalRef, baseRef)
	if err != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	if _, parseErr := l0.ParseGitOID(format, string(resolved)); parseErr != nil ||
		(recorded && string(resolved) != progress.ExportedBase) {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	format, baseCommit, err := resolveFirstRound(format, resolved, binding.grant.BaseRevision)
	if err != nil {
		return "", "", err
	}
	if firstRound {
		return format, baseCommit, nil
	}
	previous, err := l0.ParseGitOID(format, progress.Head)
	if err != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return format, previous, nil
}

func resolveFirstRound(
	format l0.GitObjectFormat, resolved l0.GitOID, revision string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	placeholder := strings.Repeat("0", zeroRevisionLength)
	if revision == placeholder || revision == string(l0.ZeroGitOID(format)) {
		return format, resolved, nil
	}
	parsed, err := l0.ParseGitOID(format, revision)
	if err != nil || parsed != resolved {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return format, parsed, nil
}

// executionTaskRefusal maps a task that cannot be built to its park reason.
func executionTaskRefusal(err error) string {
	prompt, isPrompt := errors.AsType[*l0.ExecutionPromptError](err)
	_, overWindow := errors.AsType[*l0.ContextBudgetExceededError](err)
	switch {
	case overWindow, errors.Is(err, l0.ErrInvalidPromptBudgetInput), errors.Is(err, errExecutionSkillsTooLarge),
		errors.Is(err, errApprovedActionsTooLarge),
		isPrompt && prompt.Reason == l0.ExecutionPromptTooLarge:
		return reasonPromptBudgetExceeded
	case errors.Is(err, attempt.ErrExecutionTaskTooLarge):
		return parkReasonTaskTooLarge
	default:
		return ErrExecutionConfig.Error()
	}
}

// nativeExecutionSpec returns the native limits when the setting is on and the provider has a replay mode. Nil
// is text mode.
func nativeExecutionSpec(
	cfg schemas.Config, selection l0.ProviderSelection, budget l0.PromptBudget,
) (*NativeExecutionSpec, error) {
	replay := l0.RouteReplay(selection)
	if !cfg.Execution.NativeToolsEnabled || replay == "" {
		//nolint:nilnil // Nil limits select text mode.
		return nil, nil
	}
	tools, planning := normalizePlanningConfigs(cfg)
	policy, err := l0.ResolveToolsRoundPolicy(tools, planning, leaf.ToolsRoundLoopReact)
	if err != nil {
		return nil, errors.Join(ErrExecutionConfig, err)
	}
	return &NativeExecutionSpec{
		Policy: policy, Replay: replay, PromptTokenLimit: budget.TotalBudgetTokens - budget.SafetyBufferTokens,
	}, nil
}

func (s *stepExecutor) buildCoreExecutionTask(
	binding executionBinding, snapshot PlanningConfigSnapshot, alias string, runID leaf.RunID, step int,
) (*ExecuteStepSpec, error) {
	maxIterations, err := executionMaxIterations(snapshot.Config.Agents.MaxIterations)
	if err != nil {
		return nil, err
	}
	offerReason := runCommandOfferReason(snapshot, binding.blueprint, s.cfg.CommandRunner)
	if offerReason != "" {
		s.cfg.Logger.Info(RecordRunCommandOfferWithheld,
			fieldRunID, string(runID), fieldTraceIDValue, string(runID),
			fieldStep, binding.step.Step, fieldReasonCode, offerReason)
	}
	options := l0.CoreExecutionOptions{RunCommandEnabled: offerReason == ""}
	actions, err := executionActionsForStep(binding.step)
	if err != nil {
		return nil, err
	}
	budget, err := s.promptBudget(binding)
	if err != nil {
		return nil, err
	}
	native, err := nativeExecutionSpec(snapshot.Config, s.cfg.ProviderSelection, budget)
	if err != nil {
		return nil, err
	}
	sections, err := s.budgetedPrompt(
		binding, budget.Sections, snapshot.Config.Agents, alias, runID, options, native != nil,
	)
	if err != nil {
		return nil, err
	}
	allowedTools := l0.CoreExecutionToolNames(options)
	prompt, err := l0.BuildExecutionPrompt(executionPromptInput(sections, options, native != nil))
	if err != nil {
		return nil, err
	}
	grep, react := portalToolLimits(snapshot.Config.Tools), snapshot.Config.React
	// The configuration permits an empty name. It matches no directory, and the task refuses it.
	excludeDirs := slices.DeleteFunc(append([]string{}, grep.GrepExcludeDirs...),
		func(dir string) bool { return dir == "" })
	task := attempt.ExecutionTask{
		SchemaVersion: 1, RunID: runID, RequestID: binding.run.RequestID, Step: step,
		Title: binding.step.Title, Prompt: sections,
		Actions: actions, AllowedTools: allowedTools, MaxIterations: maxIterations,
		MaxToolCalls: attempt.DefaultExecutionMaxToolCalls, MaxFileBytes: int64(snapshot.Config.Tools.MaxFileBytes),
		GrepMaxResults: grep.GrepMaxResults, GrepExcludeDirs: excludeDirs,
		ToolResultHistoryMaxChars: react.ToolResultHistoryMaxChars,
		HistoryMaxRunes:           budgetRunes(budget.Sections.LoopHistory),
		Temperature:               react.Temperature, MaxTokens: react.MaxTokens,
	}
	if native != nil {
		task.NativeReplay, task.MaxCallsPerTurn = string(native.Replay), native.Policy.ExecutionCap
	}
	if _, err := attempt.EncodeExecutionTask(task); err != nil {
		return nil, err
	}
	return &ExecuteStepSpec{RunID: runID, Step: step, Prompt: prompt, Task: task, Native: native}, nil
}

func executionPromptInput(
	sections attempt.ExecutionPrompt, options l0.CoreExecutionOptions, native bool,
) l0.PromptInput {
	return l0.PromptInput{
		SystemPrompt: sections.SystemPrompt, Role: sections.Role,
		Capabilities: strings.Join(sections.Capabilities, ", "), Request: sections.Request,
		Plan: sections.Plan, ApprovedActions: sections.ApprovedActions, Portal: sections.Portal,
		TraceID: sections.TraceID, PortalContext: sections.PortalContext, Skills: sections.Skills,
		ToolGuidance: sections.ToolGuidance, VisibleTools: l0.CoreExecutionToolNames(options), NativeTools: native,
	}
}

// promptBudget allocates the budget of a step prompt. The estimate has only the history and the skills. The
// other sections are cut to their budgets, so their full size must not refuse the step. An enforced policy
// gives a request without an estimate no budget and no cut.
func (s *stepExecutor) promptBudget(binding executionBinding) (l0.PromptBudget, error) {
	return l0.AllocatePromptBudget(l0.PromptBudgetInput{
		Model: binding.run.Agent.Model, ContextWindowTokens: s.cfg.ContextWindow, Policy: s.cfg.BudgetPolicy,
		Hints: l0.PromptUsageHints{
			LoopHistory: attempt.DefaultExecutionMaxToolCalls * executionToolCallTokens,
			Skills:      skillsTokens(l0.FitExecutionSkills(binding.skills, 0).Text),
		},
	})
}

// budgetedPrompt returns the prompt sections inside their budgets.
func (s *stepExecutor) budgetedPrompt(
	binding executionBinding, budget l0.PromptBudgetSections, agents schemas.AgentsConfig,
	alias string, runID leaf.RunID, options l0.CoreExecutionOptions, native bool,
) (attempt.ExecutionPrompt, error) {
	prompt := attempt.ExecutionPrompt{
		SystemPrompt: binding.blueprint.SystemPrompt, Role: executionRole(binding),
		Capabilities: append([]string{}, binding.blueprint.Capabilities...),
		Request:      l0.SanitizeUserInput(binding.objective),
		Plan: l0.SanitizeUserInput(leaf.PromptPlanStepTaskPrefix + binding.step.Title +
			leaf.PromptPlanStepReasoningPrefix + binding.step.Description),
		Portal: alias, TraceID: string(runID),
		// The worker sees the portal as its work directory. The host path stays in the daemon.
		PortalContext: l0.BuildPortalContextBlock(l0.PortalContextArgs{
			PortalAlias: alias, PortalRoot: executionPortalRoot,
		}),
	}
	skills := l0.FitExecutionSkills(binding.skills, budgetRunes(budget.Skills))
	if skills.CriticalDropped {
		return attempt.ExecutionPrompt{}, errExecutionSkillsTooLarge
	}
	prompt.Skills = skills.Text
	if len(skills.Dropped) > 0 {
		s.cfg.Logger.Warn(RecordExecutionSkillsDropped,
			fieldRunID, string(runID), fieldStep, binding.step.Step, fieldDropped, skills.Dropped)
	}
	var err error
	if prompt.ApprovedActions, _, err = l0.RenderApprovedActions(binding.step, 0); err != nil {
		return attempt.ExecutionPrompt{}, err
	}
	if approvedStepRunes(prompt, budget) < 1 {
		return attempt.ExecutionPrompt{}, errApprovedActionsTooLarge
	}
	cut := cutExecutionPrompt(&prompt, budget)
	historyRunes := budgetRunes(budget.LoopHistory)
	if agents.InjectAciDocs {
		limit := int(agents.AciDocPromptMaxChars)
		if historyRunes > 0 {
			limit = min(limit, historyRunes)
		}
		guidance, skipped := l0.RenderAciDocFragments(
			l0.CoreExecutionTools(options), l0.CoreExecutionToolNames(options), limit,
		)
		prompt.ToolGuidance = guidance
		if skipped {
			cut = append(cut, "tool_guidance")
		}
	}
	valuesCut, err := showActionValues(&prompt, binding.step, budget, options, native)
	if valuesCut {
		cut = append(cut, "approved_actions")
	}
	if len(cut) > 0 {
		s.cfg.Logger.Warn(RecordExecutionPromptTruncated,
			fieldRunID, string(runID), fieldStep, binding.step.Step, fieldSections, cut)
	}
	return prompt, err
}

// approvedStepRunes returns the runes of the plan budget that the approved actions leave for the step text.
func approvedStepRunes(prompt attempt.ExecutionPrompt, budget l0.PromptBudgetSections) int {
	return budgetRunes(budget.Plan) - utf8.RuneCountInString(prompt.ApprovedActions)
}

// showActionValues adds the other parameters of the approved actions to a prompt that has all other sections. It
// uses the free part of the plan budget and keeps bytes for the history. It reports whether a value is cut.
func showActionValues(
	prompt *attempt.ExecutionPrompt, step schemas.PlanStep, budget l0.PromptBudgetSections,
	options l0.CoreExecutionOptions, native bool,
) (bool, error) {
	base, err := l0.BuildExecutionPrompt(executionPromptInput(*prompt, options, native))
	if err != nil {
		return false, err
	}
	// A rune has at least one byte, so a bound in bytes also holds the plan budget in runes.
	room := min(approvedStepRunes(*prompt, budget)-utf8.RuneCountInString(prompt.Plan), maxActionValueBytes,
		leaf.MaxPlanningPromptBytes-len(base)-minHistoryBytes)
	text, cut, err := l0.RenderApprovedActions(step, max(room, 0))
	if err != nil {
		return false, err
	}
	prompt.ApprovedActions = text
	return cut, nil
}

// skillsTokens estimates four runes for each token and rounds up.
func skillsTokens(text string) int64 {
	return (int64(utf8.RuneCountInString(text)) + leaf.TokenEstimationCharsPerToken - 1) /
		leaf.TokenEstimationCharsPerToken
}

func budgetRunes(tokens int64) int { return int(tokens * leaf.TokenEstimationCharsPerToken) }

// cutExecutionPrompt cuts each section to its own budget and returns the task member names of the cut ones. The
// step text gets the plan budget without the approved actions, which are never cut here.
func cutExecutionPrompt(prompt *attempt.ExecutionPrompt, budget l0.PromptBudgetSections) []string {
	var names []string
	for _, section := range []struct {
		name  string
		text  *string
		runes int
	}{
		{"system_prompt", &prompt.SystemPrompt, budgetRunes(budget.System)},
		{"request", &prompt.Request, budgetRunes(budget.Memory)},
		{"plan", &prompt.Plan, approvedStepRunes(*prompt, budget)},
		{"portal_context", &prompt.PortalContext, budgetRunes(budget.PortalKnowledge)},
	} {
		text := l0.TruncateRunes(*section.text, section.runes)
		if len(text) < len(*section.text) {
			names = append(names, section.name)
			*section.text = text
		}
	}
	return names
}

func executionRole(binding executionBinding) string {
	if binding.blueprint.AgentRole != "" {
		return binding.blueprint.AgentRole
	}
	return binding.run.Agent.Blueprint
}

func executionActionsForStep(step schemas.PlanStep) ([]attempt.ExecutionAction, error) {
	actions := make([]attempt.ExecutionAction, 0)
	if !step.Actions.IsSet() {
		return actions, nil
	}
	for _, action := range step.Actions.Value {
		converted, err := convertExecutionAction(action)
		if err != nil {
			return nil, err
		}
		actions = append(actions, converted)
	}
	return actions, nil
}

func convertExecutionAction(action schemas.PlanAction) (attempt.ExecutionAction, error) {
	if err := l0.ValidateCoreExecutionAction(action); err != nil {
		return attempt.ExecutionAction{}, ErrExecutionConfig
	}
	params, err := l0.PlanParamsJSON(action.Params)
	if err != nil {
		return attempt.ExecutionAction{}, ErrExecutionConfig
	}
	converted := attempt.ExecutionAction{Tool: action.Tool, Params: params}
	if action.Description.IsSet() {
		description := action.Description.Value
		converted.Description = &description
	}
	return converted, nil
}

func executionMaxIterations(value float64) (int, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) ||
		value < minExecutionIterations || value > maxExecutionIterations {
		return 0, ErrExecutionConfig
	}
	return int(value), nil
}

type stepAttemptState struct {
	runID          leaf.RunID
	step           int
	round          int
	grant          schemas.ApprovalGrant
	stepPlan       schemas.PlanStep
	prepared       *PreparedAttempt
	base           l0.BaseExport
	format         l0.GitObjectFormat
	response       AttemptRunResponse
	portalRef      broker.PortalRef
	runBase        l0.GitOID
	approvedPaths  []string
	classification leaf.DataClassification
	taint          DependencyTaint
}

func (s *stepExecutor) finishExecution(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	switch state.response.Category {
	case AttemptCategoryQuarantined:
		return s.finishQuarantined(ctx, state)
	case AttemptCategoryCompleted:
		return s.finishCompletedAttempt(ctx, state)
	case AttemptCategoryCancelled:
		if ctx.Err() != nil {
			_ = state.prepared.releaseWorkspace()
			return StepOutcome{}, ctx.Err()
		}
		return s.finishFailedAttempt(ctx, state)
	default:
		return s.finishFailedAttempt(ctx, state)
	}
}

func (s *stepExecutor) finishQuarantined(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	reason := state.response.Reason
	if reason == "" {
		reason = AttemptReasonAttemptFailed
	}
	s.recordKeptDirectory(state.runID, state.step, state.prepared.AttemptID(), state.response.KeptDir)
	if err := s.park(ctx, state.runID, reason, state.grant); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{
		Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round, Held: true,
		Outcome: blockedStepOutcome(reason, state.response), RefusalReason: reason,
		Workspace: state.prepared.Workspace(), Proof: state.prepared.Proof(),
	}, nil
}

// recordKeptDirectory logs the name of the kept directory. Callers write it before the park, so that a failed
// park does not lose it. The record has no host path.
func (s *stepExecutor) recordKeptDirectory(runID leaf.RunID, step int, attemptID, keptDir string) {
	if keptDir == "" {
		return
	}
	s.cfg.Logger.Warn(RecordExecutionAttemptQuarantined,
		fieldRunID, string(runID), fieldStep, step,
		fieldAttemptID, attemptID, fieldDirectory, filepath.Base(keptDir))
}

func (s *stepExecutor) finishFailedAttempt(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	reason := state.response.Reason
	if reason == "" {
		reason = AttemptReasonAttemptFailed
	}
	envelope := blockedStepOutcome(reason, state.response)
	if envelope.Status == schemas.StepOutcomeStatusNeedsDependency {
		return StepOutcome{
			Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round,
			Outcome: envelope, Workspace: state.prepared.Workspace(), Proof: state.prepared.Proof(),
			Classification: state.classification, Taint: state.taint,
		}, nil
	}
	if envelope.Status == schemas.StepOutcomeStatusNeedsHandover {
		if err := state.prepared.releaseWorkspace(); err != nil {
			return StepOutcome{}, err
		}
		return StepOutcome{
			Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round,
			Outcome: envelope,
		}, nil
	}
	if err := s.failPrepared(
		ctx, state.runID, state.step, state.round, state.grant, state.prepared, reason,
	); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{
		Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round,
		Outcome: envelope,
	}, nil
}

func blockedStepOutcome(reason string, response AttemptRunResponse) schemas.StepOutcomeEnvelope {
	envelope, err := schemas.StepOutcomeFromAttempt(
		schemas.StepAttemptResult{Outcome: "failed"},
		schemas.StepTerminalResponse{
			Category: response.Category, Reason: response.Reason,
			RequestedDependencies: response.RequestedDependencies,
		},
	)
	if err != nil {
		envelope = schemas.StepOutcomeEnvelope{
			SchemaVersion: 1, Status: schemas.StepOutcomeStatusBlocked,
			Summary: reason, ArtifactPaths: []string{}, Discoveries: []string{},
			RequestedDependencies: []string{},
		}
	}
	return envelope
}

func (s *stepExecutor) completedStepResult(
	ctx context.Context, state stepAttemptState,
) (ExecutionWorkspace, attempt.StepResult, bool) {
	report, hasReport := state.prepared.Report()
	if !hasReport || report.StepResultSHA256 == "" {
		return nil, attempt.StepResult{}, false
	}
	execWS, ok := state.prepared.Workspace().(ExecutionWorkspace)
	if !ok {
		return nil, attempt.StepResult{}, false
	}
	result, err := execWS.OpenStepResult(
		ctx, state.prepared.Proof(), string(report.StepResultSHA256),
	)
	if err != nil || result.Outcome != stepResultOutcomeCompleted {
		return nil, attempt.StepResult{}, false
	}
	return execWS, result, true
}

func (s *stepExecutor) finishCompletedAttempt(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	execWS, result, validResult := s.completedStepResult(ctx, state)
	if !validResult {
		return s.failAccepted(ctx, state, AttemptReasonStepResultMismatch)
	}
	candidate, reason := walkCandidate(ctx, execWS, state)
	if reason != "" {
		return s.failAccepted(ctx, state, reason)
	}
	tampered, tamperErr := s.checkCompletedTamper(ctx, state, candidate)
	if tamperErr != nil {
		return s.failAccepted(ctx, state, parkReasonExportFailed)
	}
	if tampered {
		return s.finishCompletedTamper(state)
	}
	decision, kept, err := s.checkCandidateScope(ctx, state.base.Manifest, candidate, state.stepPlan)
	if err != nil {
		return s.failAccepted(ctx, state, parkReasonExportFailed)
	}
	envelope, envelopeErr := schemas.StepOutcomeFromAttempt(
		schemas.StepAttemptResult{Outcome: result.Outcome, Answer: result.Answer, Files: result.Files},
		schemas.StepTerminalResponse{Category: state.response.Category, Reason: state.response.Reason},
	)
	if envelopeErr != nil {
		return s.failAccepted(ctx, state, AttemptReasonStepResultMismatch)
	}
	outcome := StepOutcome{
		Base: state.base, Candidate: candidate, ScopeDecision: decision, Changes: kept,
		AttemptID: state.prepared.AttemptID(), Round: state.round, Result: result,
		Outcome: envelope, Workspace: state.prepared.Workspace(), Proof: state.prepared.Proof(),
	}
	if len(decision.Outside) > 0 {
		held, released, err := s.quarantineHeld(
			ctx, state.runID, state.step, state.round, state.grant, outcome,
		)
		if err != nil && !released {
			_ = state.prepared.releaseWorkspace()
		}
		return held, err
	}
	if len(decision.IgnoredMoves) > 0 {
		return s.failAccepted(ctx, state, parkReasonMoveIgnored)
	}
	// An ignored link can keep a committed link inside the tree, so the tree without it needs its own check.
	if _, err := l0.TreeObjectOID(l0.WithoutIgnored(candidate, decision.IgnoredDropped)); err != nil {
		return s.failAccepted(ctx, state, parkReasonUnsupportedTreeEntry)
	}
	if err := s.recordScopeFlags(ctx, state.runID, state.step, decision); err != nil {
		_ = state.prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	return outcome, nil
}

func (s *stepExecutor) checkCompletedTamper(
	ctx context.Context, state stepAttemptState, candidate l0.TreeManifest,
) (bool, error) {
	changes, err := l0.DiffTrees(state.base.Manifest, candidate)
	if err != nil {
		return false, err
	}
	basePaths := manifestFilePaths(state.base.Manifest)
	if l0.CheckProtectedPaths(basePaths, changes, state.approvedPaths) == nil {
		return false, nil
	}
	if state.runBase != "" && state.runBase != state.base.Commit {
		baseExport, exportErr := s.cfg.Broker.ExportBase(
			ctx, state.portalRef, state.runBase, discardTreeSink{},
		)
		if exportErr != nil {
			return false, exportErr
		}
		basePaths = manifestFilePaths(baseExport.Manifest)
	}
	if l0.CheckProtectedPaths(basePaths, changes, state.approvedPaths) == nil {
		return false, nil
	}
	if err := appendTamperParked(ctx, s.cfg.ExecutionRuntime, s.cfg.Parks, tamperParkRequest{
		RunID: state.runID, Grant: state.grant, Step: state.step, Round: state.round,
		BasePaths: basePaths, Changes: changes, Approved: state.approvedPaths,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *stepExecutor) finishCompletedTamper(state stepAttemptState) (StepOutcome, error) {
	if err := state.prepared.releaseWorkspace(); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{
		Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round,
		RefusalReason: parkReasonTamperRule,
	}, nil
}

// walkCandidate returns the full work tree of a finished attempt, or the reason to refuse it.
func walkCandidate(
	ctx context.Context, workspace ExecutionWorkspace, state stepAttemptState,
) (candidate l0.TreeManifest, reason string) {
	candidate, err := workspace.WalkWorkTree(ctx, state.format)
	if err != nil {
		return l0.TreeManifest{}, treeWalkReason(err)
	}
	// The marker rule needs the ignored paths too, so it runs before they are dropped.
	if l0.CheckCandidateMarkers(state.base.Manifest, candidate) != nil {
		return l0.TreeManifest{}, parkReasonUnsupportedTreeEntry
	}
	return candidate, ""
}

func (s *stepExecutor) failPrepared(
	ctx context.Context, runID leaf.RunID, step, round int, grant schemas.ApprovalGrant,
	prepared *PreparedAttempt, reason string,
) error {
	appendErr := s.appendStepFailed(ctx, runID, step, round, reason)
	releaseErr := prepared.releaseWorkspace()
	if appendErr != nil {
		return appendErr
	}
	if parkErr := s.park(ctx, runID, reason, grant); parkErr != nil {
		return parkErr
	}
	return releaseErr
}

func (s *stepExecutor) appendStepFailed(
	ctx context.Context, runID leaf.RunID, step, round int, reason string,
) error {
	return s.appendRow(ctx, runID, EventExecutionStepFailed, executionStepFailedPayload{
		RunID: runID, Step: step, Round: round, Reason: reason,
	})
}

func (s *stepExecutor) failAccepted(
	ctx context.Context, state stepAttemptState, reason string,
) (StepOutcome, error) {
	if err := s.failPrepared(
		ctx, state.runID, state.step, state.round, state.grant, state.prepared, reason,
	); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{
		Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round,
		Outcome: blockedStepOutcome(reason, state.response),
	}, nil
}

func treeWalkReason(err error) string {
	switch err.Error() {
	case "special_file_refused", "hardlink_refused", parkReasonUnsupportedTreeEntry,
		"tree_entry_limit", "tree_bytes_exceeded", "work_tree_changed":
		return err.Error()
	default:
		return parkReasonExportFailed
	}
}

func (s *stepExecutor) park(
	ctx context.Context, runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
) error {
	return s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil)
}

func (s *stepExecutor) appendRow(ctx context.Context, runID leaf.RunID, action string, payload any) error {
	return appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID, action, payload)
}

func appendExecutionRow(
	ctx context.Context, journal RunJournal, clock func() time.Time, newID func() (string, error),
	runID leaf.RunID, action string, payload any,
) error {
	id, err := newID()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = journal.AppendInputs(ctx, []l1.JournalInput{{
		ID: id, TraceID: string(runID), Actor: handoffActor, ActionType: action,
		Payload: raw, Timestamp: clock(),
	}})
	return err
}

// CommitAcceptedStep rechecks scope, issues the durable intent, commits the exact tree and records the outcome.
//
//nolint:gocognit,gocyclo // Commit path checks binding, scope, intent and broker outcome.
func (s *stepExecutor) CommitAcceptedStep(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant, outcome StepOutcome,
) (CommitStepOutcome, error) {
	if s == nil {
		return CommitStepOutcome{}, ErrInvalidStartup
	}
	released := false
	defer func() {
		if !released {
			released = true
			_ = releaseCommitWorkspace(outcome.Workspace)
		}
	}()
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	run, _, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		if _, ok := errors.AsType[*executionBindingError](err); ok {
			return s.parkCommit(ctx, runID, grant, outcome, PlanReasonApprovalBindingMissing)
		}
		return CommitStepOutcome{}, err
	}
	planStep, plan, err := loadPlanStep(ctx, s.cfg.Approvals, directory, runID, step, grant)
	if err != nil {
		if refused, ok := errors.AsType[*executionBindingError](err); ok {
			return s.parkCommit(ctx, runID, grant, outcome, refused.reason)
		}
		return CommitStepOutcome{}, err
	}
	decision, kept, err := s.checkCandidateScope(ctx, outcome.Base.Manifest, outcome.Candidate, planStep)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	outcome.ScopeDecision = decision
	outcome.Changes = kept
	if len(decision.Outside) > 0 {
		quarantined, heldReleased, quarantineErr := s.quarantineHeld(
			ctx, runID, step, outcome.Round, grant, outcome,
		)
		if heldReleased {
			released = true
		}
		if quarantineErr != nil {
			return CommitStepOutcome{}, quarantineErr
		}
		progress, progressErr := s.cfg.Progress.RunStepProgress(ctx, runID)
		if progressErr != nil {
			s.cfg.Logger.Warn(RecordExecutionStepProgressFailed,
				fieldRunID, string(runID), fieldStep, step,
				fieldReason, progressFailureReason(progressErr))
		}
		return CommitStepOutcome{
			Round: quarantined.Round, Parked: true, Reason: parkReasonOutOfScopeChange,
			ScopeDecision: decision, Changes: kept, Progress: progress,
		}, nil
	}
	if len(decision.IgnoredMoves) > 0 {
		return s.parkCommit(ctx, runID, grant, outcome, parkReasonMoveIgnored)
	}
	// The intent and the commit use one manifest without ignored output. A held change above keeps the full tree.
	outcome.Candidate = l0.WithoutIgnored(outcome.Candidate, decision.IgnoredDropped)
	state, err := s.IssueEffectIntent(ctx, runID, step, grant, outcome)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	if state.Parked {
		if state.Action == l0.EffectActionParkReconciliation {
			if parkErr := s.cfg.Parks.ParkStepRun(
				ctx, runID, parkReasonEffectReconciliation, grant, state.Security,
			); parkErr != nil {
				return CommitStepOutcome{}, parkErr
			}
		}
		return CommitStepOutcome{
			Action: state.Action, Round: outcome.Round, EffectStatus: state.Status,
			Parked: true, Reason: state.Reason, ScopeDecision: decision, Changes: kept,
			Progress: state.Progress,
		}, nil
	}
	switch state.Action {
	case l0.EffectActionReturnRecorded:
		return CommitStepOutcome{
			Action: state.Action, Round: outcome.Round,
			EffectStatus: state.Status, ObservedResult: state.ObservedResult,
			ScopeDecision: decision, Changes: kept, Progress: state.Progress,
		}, nil
	case l0.EffectActionExecute:
		if state.Receipt == nil {
			return CommitStepOutcome{}, errEffectPreconditionsMismatch
		}
		return s.executeAcceptedCommit(
			ctx, runID, step, grant, outcome, state, run, plan, planStep, decision, kept,
		)
	default:
		return CommitStepOutcome{}, l0.ErrIllegalEffectTransition
	}
}

func (s *stepExecutor) parkCommit(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, outcome StepOutcome, reason string,
) (CommitStepOutcome, error) {
	if err := s.park(ctx, runID, reason, grant); err != nil {
		return CommitStepOutcome{}, err
	}
	return CommitStepOutcome{Round: outcome.Round, Parked: true, Reason: reason}, nil
}

// checkCandidateScope judges the changes from the base to the candidate and returns those that Git does not ignore.
func (s *stepExecutor) checkCandidateScope(
	ctx context.Context, base, candidate l0.TreeManifest, planStep schemas.PlanStep,
) (l0.ScopeDecision, []l0.TreeChange, error) {
	changes, err := l0.DiffTrees(base, candidate)
	if err != nil {
		return l0.ScopeDecision{}, nil, err
	}
	kept, dropped, err := l0.FilterIgnoredNew(ctx, base, candidate, changes, s.cfg.IgnoreCheck)
	if err != nil {
		return l0.ScopeDecision{}, nil, err
	}
	scope, err := l0.StepScopeOf(planStep)
	if err != nil {
		return l0.ScopeDecision{}, nil, err
	}
	return l0.CheckStepScope(scope, kept).WithIgnored(scope, dropped), kept, nil
}

//nolint:revive // Commit helper carries validated request state.
func (s *stepExecutor) executeAcceptedCommit(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	outcome StepOutcome, state EffectIntentState, run schemas.Run, plan schemas.Plan,
	planStep schemas.PlanStep, decision l0.ScopeDecision, kept []l0.TreeChange,
) (CommitStepOutcome, error) {
	expectedOld, parseErr := expectedOldFromIntent(state.Intent, outcome.Base.ObjectFormat)
	if parseErr != nil {
		return CommitStepOutcome{}, parseErr
	}
	subject := "Exaix plan"
	if plan.Title.IsSet() && plan.Title.Value != "" {
		subject = plan.Title.Value
	}
	req := broker.CommitRequest{
		RunID: runID, RequestID: run.RequestID, Step: step, Subject: subject,
		StepTitle: planStep.Title, Portal: state.Portal,
		Base: outcome.Base, Candidate: outcome.Candidate, Changes: kept,
		Content:           WorkspaceTreeContent{Workspace: outcome.Workspace, Proof: outcome.Proof},
		PinnedCommitDate:  state.Intent.PinnedCommitDate.Value,
		TargetRef:         effectTargetRefPrefix + string(runID),
		ExpectedOldCommit: expectedOld, PlanDigest: grant.PlanDigest,
		PolicyRevision: grant.PolicyRevision,
		DecisionRef:    leaf.DecisionID(effectDecisionPrefix + string(grant.GrantID)),
		Intent:         state.Intent, IntentDigest: state.Digest, IntentReceipt: *state.Receipt,
	}
	var result broker.CommitResult
	var commitErr error
	holdErr := s.cfg.Lease.Hold(ctx, func() error {
		result, commitErr = s.cfg.Broker.CommitStep(ctx, req)
		return commitErr
	})
	if holdErr != nil && commitErr == nil {
		commitErr = holdErr
	}
	if commitErr != nil {
		return s.finishCommitFailure(
			ctx, runID, grant, outcome, state, decision, kept, commitErr,
		)
	}
	if err := s.recordCommitSuccess(
		ctx, runID, step, outcome.Round, state, result, grant,
	); err != nil {
		return CommitStepOutcome{}, err
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	receipt := l1.EffectIntentReceipt{}
	if state.Receipt != nil {
		receipt = *state.Receipt
	}
	return CommitStepOutcome{
		Action: l0.EffectActionExecute, Commit: result.Commit, Tree: result.TreeOID,
		Round: outcome.Round, Result: result, EffectStatus: leaf.EffectStatusSucceeded,
		ObservedResult: string(result.Commit), ScopeDecision: decision, Changes: kept,
		Progress: progress, IntentReceipt: receipt,
	}, nil
}

func expectedOldFromIntent(
	intent schemas.EffectIntent, format l0.GitObjectFormat,
) (l0.GitOID, error) {
	values, ok := preconditionValues(intent)
	if !ok {
		return "", errEffectPreconditionsMismatch
	}
	parsed, err := l0.ParseGitOID(format, values[effectExpectedOldRefName])
	if err != nil {
		return "", errEffectPreconditionsMismatch
	}
	return parsed, nil
}

func (s *stepExecutor) recordCommitSuccess(
	ctx context.Context, runID leaf.RunID, step, round int,
	state EffectIntentState, result broker.CommitResult, grant schemas.ApprovalGrant,
) error {
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		prior, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		event, _, outcomeErr := l0.RecordEffectOutcome(
			state.Intent, state.Digest, prior,
			l0.EffectReport{
				Status: leaf.EffectStatusSucceeded, ObservedResult: string(result.Commit),
			},
			leaf.DecisionID(effectDecisionPrefix+string(grant.GrantID)), grant.PolicyRevision,
		)
		if outcomeErr != nil {
			return outcomeErr
		}
		if err := s.appendFactoryEventTx(tx, runID, event); err != nil {
			return err
		}
		return s.appendRowTx(tx, runID, EventGitCommitCreated, gitCommitCreatedPayload{
			RunID: runID, Step: step, Round: round,
			Commit: string(result.Commit), Tree: string(result.TreeOID),
		})
	})
	return err
}

//nolint:revive // Failure helper carries validated request state.
func (s *stepExecutor) finishCommitFailure(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	outcome StepOutcome, state EffectIntentState, decision l0.ScopeDecision,
	kept []l0.TreeChange, commitErr error,
) (CommitStepOutcome, error) {
	reason := commitFailureReason(commitErr)
	if isUnknownCommitOutcome(commitErr) {
		return s.finishCommitUnknown(ctx, runID, grant, outcome, state, decision, kept, reason)
	}
	prior, err := s.readRunEvents(ctx, runID)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	failedEvent, _, outcomeErr := l0.RecordEffectOutcome(
		state.Intent, state.Digest, prior,
		l0.EffectReport{Status: leaf.EffectStatusFailed, ObservedResult: reason},
		leaf.DecisionID(effectDecisionPrefix+string(grant.GrantID)), grant.PolicyRevision,
	)
	if outcomeErr != nil {
		return CommitStepOutcome{}, outcomeErr
	}
	if parkErr := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonEffectFailed, grant, nil, failedEvent,
	); parkErr != nil {
		return CommitStepOutcome{}, parkErr
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	return CommitStepOutcome{
		Action: l0.EffectActionExecute, Round: outcome.Round, EffectStatus: leaf.EffectStatusFailed,
		ObservedResult: reason, Parked: true, Reason: parkReasonEffectFailed,
		ScopeDecision: decision, Changes: kept, Progress: progress,
	}, nil
}

//nolint:revive // Unknown-outcome helper carries validated commit state.
func (s *stepExecutor) finishCommitUnknown(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	outcome StepOutcome, state EffectIntentState, decision l0.ScopeDecision,
	kept []l0.TreeChange, reason string,
) (CommitStepOutcome, error) {
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		prior, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		event, security, outcomeErr := l0.RecordEffectOutcome(
			state.Intent, state.Digest, prior,
			l0.EffectReport{Status: leaf.EffectStatusOutcomeUnknown},
			leaf.DecisionID(effectDecisionPrefix+string(grant.GrantID)), grant.PolicyRevision,
		)
		if outcomeErr != nil {
			return outcomeErr
		}
		if err := s.appendFactoryEventTx(tx, runID, event); err != nil {
			return err
		}
		if security == nil {
			return errors.New("effect outcome security event is absent")
		}
		return s.appendSecurityTx(tx, runID, *security)
	})
	if err != nil {
		return CommitStepOutcome{}, err
	}
	if parkErr := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonEffectReconciliation, grant, nil,
	); parkErr != nil {
		return CommitStepOutcome{}, parkErr
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return CommitStepOutcome{}, err
	}
	return CommitStepOutcome{
		Action: l0.EffectActionExecute, Round: outcome.Round,
		EffectStatus: leaf.EffectStatusOutcomeUnknown, ObservedResult: reason,
		Parked: true, Reason: parkReasonEffectReconciliation,
		ScopeDecision: decision, Changes: kept, Progress: progress,
	}, nil
}

func commitFailureReason(err error) string {
	switch {
	case errors.Is(err, broker.ErrEffectPreconditionsMismatch):
		return "effect_preconditions_mismatch"
	case errors.Is(err, broker.ErrReceiptVerifierMissing):
		return "receipt_verifier_missing"
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	case errors.Is(err, broker.ErrCommitOutcomeUnknown):
		return "commit_outcome_unknown"
	default:
		return "commit_failed"
	}
}

func isUnknownCommitOutcome(err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, broker.ErrCommitOutcomeUnknown)
}

func releaseCommitWorkspace(ws AttemptWorkspace) error {
	if ws == nil {
		return nil
	}
	_, err := ws.Release(false)
	return err
}

func progressFailureReason(err error) string {
	if runErr, ok := errors.AsType[*l1.RunDirectoryError](err); ok && runErr.Category != "" {
		return runErr.Category
	}
	switch {
	case errors.Is(err, l0.ErrEffectSlotInvalid):
		return "effect_slot_invalid"
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	default:
		return "progress_unavailable"
	}
}
