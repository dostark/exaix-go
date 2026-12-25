package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// EventAttemptQualified records the first qualification of one image digest.
	EventAttemptQualified = "attempt.qualified"
	// EventAttemptRefused records an attempt refused before launch.
	EventAttemptRefused = "attempt.refused"
	// EventAttemptStarted records an attempt about to launch. A failed append withholds the launch.
	EventAttemptStarted = "attempt.started"
	// EventAttemptIPCDenied records one refused worker IPC request.
	EventAttemptIPCDenied = "attempt.ipc.denied"
	// EventAttemptFinished records an attempt that ended without a violation.
	EventAttemptFinished = "attempt.finished"
	// EventAttemptQuarantined records an attempt whose directory is kept for the operator.
	EventAttemptQuarantined = "attempt.quarantined"
	// MaxIPCDeniedRows bounds the attempt.ipc.denied rows of one attempt. The terminal row counts every denial.
	MaxIPCDeniedRows = 16
	// RecordAttemptReleaseFailed names the log record of a failed attempt directory removal.
	RecordAttemptReleaseFailed = "attempt.release.failed"
	// RecordAttemptJournalFailed names the log record of a failed attempt journal append.
	RecordAttemptJournalFailed = "attempt.journal.failed"

	// MaxConcurrentAttempts bounds the attempts that run at the same time.
	MaxConcurrentAttempts = 1
	// MaxQualifiedImages bounds the qualified image digests kept in memory. A full cache is cleared.
	MaxQualifiedImages = 8
	// AttemptQualifyBudget bounds the qualification of one image digest.
	AttemptQualifyBudget = 120 * time.Second
	// AttemptAttestBudget bounds the host profile attestation at daemon startup.
	AttemptAttestBudget = 10 * time.Second
	// AttemptControlMargin is the extra time the control socket allows past the attempt work.
	AttemptControlMargin = 10 * time.Second
	// AttemptTaskProbe names the agent isolation probe.
	AttemptTaskProbe = "probe"
	// AttemptTaskComplete names the single admitted provider completion.
	AttemptTaskComplete = "complete"
	// AttemptTaskPlan names the controller-internal planning attempt.
	AttemptTaskPlan = "plan"
	// AttemptTaskExecuteStep names the worker task that executes one approved plan step.
	AttemptTaskExecuteStep = attempt.AttemptTaskExecuteStep
	// AttemptTaskQualityAssessment names the controller-internal request quality assessment.
	AttemptTaskQualityAssessment = "quality_assessment"
	// AttemptTaskEnrichment names the controller-internal request enrichment.
	AttemptTaskEnrichment = "enrichment"
	// AttemptTaskRequestAnalysis names the controller-internal request analysis.
	AttemptTaskRequestAnalysis = "request_analysis"

	// AttemptCategoryCompleted marks an attempt that exited cleanly with matching assets.
	AttemptCategoryCompleted = "completed"
	// AttemptCategoryRefused marks an attempt refused before launch.
	AttemptCategoryRefused = "refused"
	// AttemptCategoryFailed marks an attempt that failed without a containment violation.
	AttemptCategoryFailed = "failed"
	// AttemptCategoryCancelled marks an attempt stopped by cancellation.
	AttemptCategoryCancelled = "cancelled"
	// AttemptCategoryQuarantined marks an attempt whose directory is kept after a violation.
	AttemptCategoryQuarantined = "quarantined"

	// AttemptReasonBusy refuses an attempt while another one runs.
	AttemptReasonBusy = "attempt_busy"
	// AttemptReasonBackendUnqualified refuses an image that failed qualification.
	AttemptReasonBackendUnqualified = "backend_unqualified"
	// AttemptReasonIsolationUnavailable refuses an attempt when the worker seams or their setup fail.
	AttemptReasonIsolationUnavailable = "worker_isolation_unavailable"
	// AttemptReasonBadRequest refuses a request with an invalid image, task, language or timeout.
	AttemptReasonBadRequest = "bad_request"
	// AttemptReasonJournalUnavailable fails an attempt whose attempt.started or attempt.finished row was not written.
	AttemptReasonJournalUnavailable = "journal_unavailable"
	// AttemptReasonCleanupFailed quarantines an attempt whose container removal was not verified.
	AttemptReasonCleanupFailed = "cleanup_failed"
	// AttemptReasonStagingViolation quarantines an attempt whose staging tree failed inspection.
	AttemptReasonStagingViolation = "staging_violation"
	// AttemptReasonStagingUnreadable quarantines an attempt whose staging tree could not be inspected.
	AttemptReasonStagingUnreadable = "staging_unreadable"
	// AttemptReasonStagingReclaimFailed quarantines an attempt whose staging reclaim failed.
	AttemptReasonStagingReclaimFailed = "staging_reclaim_failed"
	// AttemptReasonWorkerUIDMapped quarantines an attempt whose staging contains daemon-owned entries.
	AttemptReasonWorkerUIDMapped = "worker_uid_mapped"
	// AttemptReasonAssetMismatch quarantines an attempt whose worker report differs from the staged assets.
	AttemptReasonAssetMismatch = "asset_mismatch"
	// AttemptReasonCompletionMismatch quarantines a missing or changed completion artifact.
	AttemptReasonCompletionMismatch = "completion_mismatch"
	// AttemptReasonStepResultMismatch quarantines a missing or changed execute-step result artifact.
	AttemptReasonStepResultMismatch = "step_result_mismatch"
	// AttemptReasonAttemptFailed fails an execute-step attempt whose report is invalid or missing.
	AttemptReasonAttemptFailed = "attempt_failed"
	// AttemptReasonAttemptTimeout fails an execute-step attempt that timed out.
	AttemptReasonAttemptTimeout = "attempt_timeout"
	// AttemptReasonAttemptCancelled cancels an execute-step attempt stopped by cancellation.
	AttemptReasonAttemptCancelled = "attempt_cancelled"

	attemptTarget       = "attempt"
	fieldAttemptID      = "attempt_id"
	fieldTraceID        = "trace_id"
	fieldAttemptAction  = "action"
	attemptProbeCommand = "agent"
)

// ErrAttemptSeams reports a startup without the journal, clock, ID source or attempt seams.
var ErrAttemptSeams = errors.New("attempt_seams_invalid")

// ErrAttemptBusy reports that another attempt owns the single attempt slot.
var ErrAttemptBusy = errors.New(AttemptReasonBusy)

var errAttemptRequestInvalid = errors.New("attempt_request_invalid")

type attemptPrepareError struct{ reason string }

func (e *attemptPrepareError) Error() string { return e.reason }

// errSecondReport refuses a second report_result from one worker.
var errSecondReport = errors.New("report_already_received")

// WorkerRuntime attests, qualifies and runs worker containers.
type WorkerRuntime interface {
	Attest(ctx context.Context) (attempt.ProfileAttestation, error)
	Qualify(ctx context.Context, imageDigest string) (attempt.QualificationReport, error)
	RunWorker(ctx context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error)
	VerifyRemoved(ctx context.Context, attemptID string) (bool, error)
	HandOverStaging(ctx context.Context, stagingDir string) error
	InspectStagingOwnership(ctx context.Context, stagingDir string) (attempt.StagingOwnershipReport, error)
	ReclaimStaging(ctx context.Context, stagingDir string) error
	HandOverWork(ctx context.Context, workDir string) error
	InspectWorkOwnership(ctx context.Context, workDir string) (attempt.StagingOwnershipReport, error)
	ReclaimWork(ctx context.Context, workDir string) error
}

// AttemptAssets holds the resolved Blueprint, the selected skills and the files staged at /assets.
type AttemptAssets struct {
	Role      string
	Blueprint []byte
	Skills    []string
	Files     map[string][]byte
}

// AttemptAssetResolver loads one Blueprint by role and the selected skills.
type AttemptAssetResolver interface {
	Resolve(ctx context.Context, role string, lang attempt.AttemptLanguage) (AttemptAssets, error)
}

// AttemptWorkspace is one prepared per-attempt directory.
type AttemptWorkspace interface {
	Mounts() []attempt.MountSpec
	EnvFile() string
	IPCDir() string
	StagingDir() string
	SeccompProfile() string
	AgentSHA256() leaf.Digest
	Inspect(
		ctx context.Context, proof attempt.RemovalProof, policy attempt.StagingPolicy,
	) (attempt.StagingReport, error)
	RemoveToken() error
	Release(keep bool) (keptDir string, err error)
}

// StagedReplyReader reads staged provider completion and plan replies from an attempt workspace.
type StagedReplyReader interface {
	ReadCompletion(
		ctx context.Context, proof attempt.RemovalProof, expectedDigest string,
	) (attempt.ProviderCompletion, error)
	ReadPlanReply(
		ctx context.Context, proof attempt.RemovalProof, expectedDigest string,
	) (attempt.ProviderCompletion, error)
}

// ExecutionWorkspace exposes the work-tree and step-result operations of an execute-step workspace.
type ExecutionWorkspace interface {
	WorkDir() string
	BaseTreeSink() broker.BaseTreeSink
	WalkWorkTree(ctx context.Context, format l0.GitObjectFormat) (l0.TreeManifest, error)
	OpenTreeFile(
		ctx context.Context, proof attempt.RemovalProof, entry l0.TreeEntry,
	) (io.ReadCloser, error)
	OpenStepResult(
		ctx context.Context, proof attempt.RemovalProof, expectedDigest string,
	) (attempt.StepResult, error)
}

// AttemptIdentity names one attempt, its trace and its worker token.
type AttemptIdentity struct {
	AttemptID         string
	TraceID           string
	Token             string
	Task              string
	CompletionTimeout time.Duration
}

// AttemptWorkspaces prepares per-attempt directories.
type AttemptWorkspaces interface {
	Prepare(ctx context.Context, identity AttemptIdentity, assets AttemptAssets) (AttemptWorkspace, error)
}

// AttemptChannels opens the worker socket of one attempt.
type AttemptChannels interface {
	Open(ctx context.Context, ws AttemptWorkspace, identity AttemptIdentity) (AttemptChannel, error)
}

// AttemptChannel serves one attempt's worker socket.
type AttemptChannel interface {
	Serve(ctx context.Context, handler WorkerHandler) error
	Close() error
}

// WorkerHandler receives authenticated worker requests and refusals. It has the workeripc.Handler method set.
type WorkerHandler interface {
	Ping(ctx context.Context) error
	ReportResult(ctx context.Context, r attempt.WorkerReport) error
	Complete(ctx context.Context, prompt string, site *attempt.CallSite) (attempt.ProviderCompletion, error)
	Plan(ctx context.Context, promptSHA256 string) (attempt.ProviderCompletion, error)
	ExecutionTurn(ctx context.Context, call l0.ProviderRoundRequest,
		parseErrors []attempt.ParseErrorEntry) (l0.ProviderRoundResponse, error)
	Refused(ctx context.Context, r attempt.IPCRefusal)
}

// AttemptSeams are the platform adapters that the coordinator drives.
type AttemptSeams struct {
	Runtime    WorkerRuntime
	Assets     AttemptAssetResolver
	Workspaces AttemptWorkspaces
	Channels   AttemptChannels
	NewToken   func() (string, error)
}

// AttemptRunRequest is the attempt object of one attempt.run request. A zero TimeoutMS means the default timeout.
// CallSite is optional and only for the complete task.
type AttemptRunRequest struct {
	Image          string                  `json:"image"`
	Task           string                  `json:"task"`
	Role           string                  `json:"role,omitempty"`
	Lang           attempt.AttemptLanguage `json:"lang,omitempty"`
	TimeoutMS      int64                   `json:"timeout_ms,omitempty"`
	Prompt         *string                 `json:"prompt,omitempty"`
	CallSite       *attempt.CallSite       `json:"call_site,omitempty"`
	Classification leaf.DataClassification `json:"-"`
	// TraceID binds an internal attempt to the run trace. The control wire never sets it.
	TraceID string `json:"-"`
	// PlanningTools enables the daemon-driven planning tool session for an internal plan attempt.
	PlanningTools *PlanningToolsSpec `json:"-"`
	// RunID, Step and ExecuteStep bind an internal execute-step attempt to one approved plan step.
	RunID       leaf.RunID       `json:"-"`
	Step        int              `json:"-"`
	ExecuteStep *ExecuteStepSpec `json:"-"`
}

// EffectiveTimeout returns the attempt timeout, or attempt.DefaultAttemptTimeout when TimeoutMS is zero.
func (r AttemptRunRequest) EffectiveTimeout() time.Duration {
	if r.TimeoutMS == 0 {
		return attempt.DefaultAttemptTimeout
	}
	return time.Duration(r.TimeoutMS) * time.Millisecond
}

// ValidAttemptTimeoutMS reports whether a wire timeout is zero or within the attempt timeout bounds.
func ValidAttemptTimeoutMS(ms int64) bool {
	return ms == 0 || (ms >= attempt.MinAttemptTimeout.Milliseconds() && ms <= attempt.MaxAttemptTimeout.Milliseconds())
}

// AttemptRunResponse is the outcome of one attempt.run request. TraceID goes on the control response.
type AttemptRunResponse struct {
	AttemptID   string                      `json:"attempt_id,omitempty"`
	Category    string                      `json:"category"`
	Reason      string                      `json:"reason,omitempty"`
	StagedFiles int                         `json:"staged_files"`
	StagedBytes int64                       `json:"staged_bytes"`
	KeptDir     string                      `json:"kept_dir,omitempty"`
	TraceID     string                      `json:"-"`
	Completion  *attempt.ProviderCompletion `json:"completion,omitempty"`
}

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

// AttemptControlDeadline bounds one attempt.run exchange: qualification, the attempt, cleanup and a margin.
func AttemptControlDeadline(timeout time.Duration) time.Duration {
	return AttemptQualifyBudget + timeout + attempt.DefaultCleanupTimeout + AttemptControlMargin
}

// AttemptCoordinator runs isolated worker attempts against the injected seams and journals every outcome.
type AttemptCoordinator struct {
	startup          Startup
	seams            AttemptSeams
	logger           *slog.Logger
	slots            chan struct{}
	mu               sync.Mutex
	qualified        map[string]bool
	admitted         bool
	completionActive atomic.Bool
}

// NewAttemptCoordinator needs the journal, clock, ID source and every attempt seam.
func NewAttemptCoordinator(startup Startup) (*AttemptCoordinator, error) {
	seams := startup.Attempts
	if startup.Journal == nil || startup.Clock == nil || startup.NewID == nil || seams == nil ||
		seams.Runtime == nil || seams.Assets == nil || seams.Workspaces == nil || seams.Channels == nil ||
		seams.NewToken == nil {
		return nil, ErrAttemptSeams
	}
	logger := startup.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &AttemptCoordinator{
		startup:   startup,
		seams:     *seams,
		logger:    logger,
		slots:     make(chan struct{}, MaxConcurrentAttempts),
		qualified: map[string]bool{},
	}, nil
}

// inFlight reports whether an attempt holds a slot.
func (c *AttemptCoordinator) inFlight() bool {
	return len(c.slots) > 0
}

// WaitForSlot blocks until one attempt slot is free or the context is cancelled.
// It reserves and immediately releases the slot so a queued internal attempt can retry.
func (c *AttemptCoordinator) WaitForSlot(ctx context.Context) bool {
	select {
	case c.slots <- struct{}{}:
		<-c.slots
		return true
	case <-ctx.Done():
		return false
	}
}

// attemptRun carries the identity and the trace of one Run call.
type attemptRun struct {
	req       AttemptRunRequest
	traceID   string
	attemptID string
	assets    AttemptAssets
	ipcDenied int
	prepared  *PreparedAttempt
}

// PreparedAttempt owns one reserved execute-step attempt until RunPrepared consumes it.
type PreparedAttempt struct {
	coordinator *AttemptCoordinator
	run         *attemptRun
	workspace   AttemptWorkspace
	mu          sync.Mutex
	token       string
	proof       attempt.RemovalProof
	report      attempt.WorkerReport
	hasReport   bool
	consumed    bool
	released    bool
	wsReleased  bool
}

// Workspace returns the prepared workspace.
func (p *PreparedAttempt) Workspace() AttemptWorkspace {
	if p == nil {
		return nil
	}
	return p.workspace
}

// Proof returns the removal proof set by RunPrepared.
func (p *PreparedAttempt) Proof() attempt.RemovalProof {
	if p == nil {
		return attempt.RemovalProof{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.proof
}

// AttemptID returns the attempt identifier allocated by PrepareExecution.
func (p *PreparedAttempt) AttemptID() string {
	if p == nil || p.run == nil {
		return ""
	}
	return p.run.attemptID
}

// Report returns the worker report captured by RunPrepared.
func (p *PreparedAttempt) Report() (attempt.WorkerReport, bool) {
	if p == nil {
		return attempt.WorkerReport{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.report, p.hasReport
}

// Release frees the single attempt slot, token and workspace when RunPrepared did not consume the attempt.
func (p *PreparedAttempt) Release() error {
	if p == nil || p.coordinator == nil {
		return nil
	}
	p.mu.Lock()
	if p.consumed || p.released {
		p.mu.Unlock()
		return nil
	}
	p.released = true
	p.token = ""
	coordinator := p.coordinator
	ws := p.workspace
	needRelease := !p.wsReleased && ws != nil
	if needRelease {
		p.wsReleased = true
	}
	p.mu.Unlock()
	var err error
	if needRelease {
		_, err = ws.Release(false)
	}
	<-coordinator.slots
	return err
}

func (p *PreparedAttempt) releaseWorkspace() error {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	if p.wsReleased || p.workspace == nil {
		p.mu.Unlock()
		return nil
	}
	p.wsReleased = true
	ws := p.workspace
	p.mu.Unlock()
	_, err := ws.Release(false)
	return err
}

func (p *PreparedAttempt) setProof(proof attempt.RemovalProof) {
	p.mu.Lock()
	p.proof = proof
	p.mu.Unlock()
}

func (p *PreparedAttempt) setReport(report *attempt.WorkerReport) {
	if report == nil {
		return
	}
	p.mu.Lock()
	p.report = *report
	p.hasReport = true
	p.mu.Unlock()
}

// PrepareExecution reserves the single slot, admits the host and image, and prepares the workspace.
func (c *AttemptCoordinator) PrepareExecution(
	ctx context.Context, req AttemptRunRequest,
) (*PreparedAttempt, error) {
	if req.Task != AttemptTaskExecuteStep || !validAttemptRequest(&req) {
		return nil, errAttemptRequestInvalid
	}
	traceID := req.TraceID
	if traceID == "" {
		id, err := c.startup.NewID()
		if err != nil {
			return nil, &attemptPrepareError{reason: AttemptReasonJournalUnavailable}
		}
		traceID = id
	}
	run := &attemptRun{req: req, traceID: traceID}
	select {
	case c.slots <- struct{}{}:
	default:
		return nil, ErrAttemptBusy
	}
	held := true
	defer func() {
		if held {
			<-c.slots
		}
	}()
	if reason, ok := c.admit(ctx, run); !ok {
		return nil, &attemptPrepareError{reason: reason}
	}
	assets, err := c.resolveAttemptAssets(ctx, req)
	if err != nil {
		return nil, &attemptPrepareError{reason: assetRefusalReason(err)}
	}
	run.assets = assets
	attemptID, err := c.startup.NewID()
	if err != nil {
		return nil, &attemptPrepareError{reason: AttemptReasonJournalUnavailable}
	}
	token, err := c.seams.NewToken()
	if err != nil {
		return nil, &attemptPrepareError{reason: AttemptReasonIsolationUnavailable}
	}
	run.attemptID = attemptID
	identity := AttemptIdentity{
		AttemptID: attemptID, TraceID: traceID, Token: token, Task: req.Task,
		CompletionTimeout: req.EffectiveTimeout(),
	}
	ws, err := c.seams.Workspaces.Prepare(ctx, identity, run.assets)
	if err != nil {
		if errors.Is(err, attempt.ErrAssetBudgetExceeded) {
			return nil, &attemptPrepareError{reason: attempt.ReasonAssetBudgetExceeded}
		}
		return nil, &attemptPrepareError{reason: AttemptReasonIsolationUnavailable}
	}
	prepared := &PreparedAttempt{coordinator: c, run: run, workspace: ws, token: token}
	run.prepared = prepared
	held = false
	return prepared, nil
}

// RunPrepared hands over the prepared workspace, runs the worker and judges its outcome.
func (c *AttemptCoordinator) RunPrepared(
	ctx context.Context, prepared *PreparedAttempt,
) AttemptRunResponse {
	if prepared == nil || prepared.coordinator != c || prepared.run == nil {
		return AttemptRunResponse{Category: AttemptCategoryRefused, Reason: AttemptReasonBadRequest}
	}
	prepared.mu.Lock()
	if prepared.consumed || prepared.released {
		prepared.mu.Unlock()
		return AttemptRunResponse{Category: AttemptCategoryRefused, Reason: AttemptReasonBadRequest}
	}
	prepared.consumed = true
	token := prepared.token
	prepared.token = ""
	prepared.mu.Unlock()
	defer func() { <-c.slots }()
	c.completionActive.Store(true)
	defer c.completionActive.Store(false)
	run, ws := prepared.run, prepared.workspace
	identity := AttemptIdentity{
		AttemptID: run.attemptID, TraceID: run.traceID, Token: token,
		Task: run.req.Task, CompletionTimeout: run.req.EffectiveTimeout(),
	}
	if err := c.seams.Runtime.HandOverStaging(ctx, ws.StagingDir()); err != nil {
		c.release(run, ws)
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	execWS, ok := ws.(ExecutionWorkspace)
	if !ok {
		c.reclaimHandedOver(ctx, ws.StagingDir(), "")
		c.release(run, ws)
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	if err := c.seams.Runtime.HandOverWork(ctx, execWS.WorkDir()); err != nil {
		c.reclaimHandedOver(ctx, ws.StagingDir(), "")
		c.release(run, ws)
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	ch, err := c.seams.Channels.Open(ctx, ws, identity)
	if err != nil {
		c.reclaimHandedOver(ctx, ws.StagingDir(), execWS.WorkDir())
		c.release(run, ws)
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	agentSHA := ws.AgentSHA256()
	if err := c.appendRow(ctx, run, EventAttemptStarted, c.startedPayload(run, agentSHA)); err != nil {
		_ = ch.Close()
		c.reclaimHandedOver(ctx, ws.StagingDir(), execWS.WorkDir())
		c.release(run, ws)
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	handler := &attemptHandler{coordinator: c, run: run}
	outcome, runErr := c.runWorker(ctx, run, ws, ch, handler)
	run.ipcDenied = handler.deniedCount()
	return c.judge(ctx, run, ws, outcome, runErr, handler.result())
}

func (c *AttemptCoordinator) reclaimHandedOver(ctx context.Context, stagingDir, workDir string) {
	reclaimCtx := context.WithoutCancel(ctx)
	if workDir != "" {
		_ = c.seams.Runtime.ReclaimWork(reclaimCtx, workDir)
	}
	if stagingDir != "" {
		_ = c.seams.Runtime.ReclaimStaging(reclaimCtx, stagingDir)
	}
}

// Run executes one attempt and always answers. Every row of the attempt carries one trace ID.
func (c *AttemptCoordinator) Run(ctx context.Context, req AttemptRunRequest) AttemptRunResponse {
	traceID := req.TraceID
	if traceID == "" {
		id, err := c.startup.NewID()
		if err != nil {
			return AttemptRunResponse{Category: AttemptCategoryFailed, Reason: AttemptReasonJournalUnavailable}
		}
		traceID = id
	}
	run := &attemptRun{req: req, traceID: traceID}
	if !validAttemptRequest(&run.req) {
		return c.refuse(ctx, run, AttemptReasonBadRequest)
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return c.refuse(ctx, run, AttemptReasonBusy)
	}
	if req.Task == AttemptTaskComplete {
		c.completionActive.Store(true)
		defer c.completionActive.Store(false)
	}
	if req.Task == AttemptTaskPlan || req.Task == AttemptTaskComplete {
		return c.runDirectProviderTask(ctx, run)
	}
	if reason, ok := c.admit(ctx, run); !ok {
		return c.refuse(ctx, run, reason)
	}
	assets, err := c.resolveAttemptAssets(ctx, run.req)
	if err != nil {
		return c.refuse(ctx, run, assetRefusalReason(err))
	}
	run.assets = assets
	return c.launch(ctx, run)
}

func (c *AttemptCoordinator) resolveAttemptAssets(ctx context.Context, req AttemptRunRequest) (AttemptAssets, error) {
	if req.Task == AttemptTaskExecuteStep {
		if req.ExecuteStep == nil {
			return AttemptAssets{}, attempt.ErrInvalidExecutionTask
		}
		task, err := attempt.EncodeExecutionTask(req.ExecuteStep.Task)
		if err != nil {
			return AttemptAssets{}, err
		}
		return AttemptAssets{Files: map[string][]byte{
			attempt.ExecutionTaskPath:   task,
			attempt.ExecutionPromptPath: []byte(req.ExecuteStep.Prompt),
		}}, nil
	}
	return c.seams.Assets.Resolve(ctx, req.Role, req.Lang)
}

// runDirectProviderTask runs daemon-side plan and complete tasks directly without spawning an OCI container.
func (c *AttemptCoordinator) runDirectProviderTask(ctx context.Context, run *attemptRun) AttemptRunResponse {
	attemptID, err := c.startup.NewID()
	if err != nil {
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	run.attemptID = attemptID
	if err := c.appendRow(ctx, run, EventAttemptStarted, c.startedPayload(run, "")); err != nil {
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
	if _, err := encodeTaskReply(task, completion); err != nil {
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
	if req.Classification != "" && req.Classification != leaf.DataClassificationInternal {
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

// RefreshAdmission attests the host profile and records whether it admits worker runs.
func (c *AttemptCoordinator) RefreshAdmission(ctx context.Context) bool {
	attestCtx, cancel := context.WithTimeout(ctx, AttemptAttestBudget)
	defer cancel()
	profile, err := c.seams.Runtime.Attest(attestCtx)
	return c.recordAdmission(err == nil && attempt.AdmitWorker(profile) == nil)
}

// WorkerIsolation reports enabled only while the latest attestation admits worker runs.
func (c *AttemptCoordinator) WorkerIsolation() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.admitted {
		return ControlEnabled
	}
	return ControlUnavailable
}

func (c *AttemptCoordinator) recordAdmission(admitted bool) bool {
	c.mu.Lock()
	c.admitted = admitted
	c.mu.Unlock()
	return admitted
}

// admit attests the host profile and qualifies the image once per digest.
func (c *AttemptCoordinator) admit(ctx context.Context, run *attemptRun) (string, bool) {
	profile, err := c.seams.Runtime.Attest(ctx)
	if !c.recordAdmission(err == nil && attempt.AdmitWorker(profile) == nil) {
		return attempt.ReasonUnsupportedProfile, false
	}
	c.mu.Lock()
	cached := c.qualified[run.req.Image]
	c.mu.Unlock()
	if cached {
		return "", true
	}
	qualifyCtx, cancel := context.WithTimeout(ctx, AttemptQualifyBudget)
	defer cancel()
	report, err := c.seams.Runtime.Qualify(qualifyCtx, run.req.Image)
	if err != nil {
		return AttemptReasonBackendUnqualified, false
	}
	c.journal(ctx, run, EventAttemptQualified, attemptQualifiedPayload{
		ImageDigest: run.req.Image, Backend: string(report.Profile.Backend),
		ProfileClass: report.Profile.ProfileClass, Qualified: report.Qualified, QualifyID: report.QualifyID,
	})
	if !report.Qualified {
		return AttemptReasonBackendUnqualified, false
	}
	c.mu.Lock()
	if len(c.qualified) >= MaxQualifiedImages {
		clear(c.qualified)
	}
	c.qualified[run.req.Image] = true
	c.mu.Unlock()
	return "", true
}

func (c *AttemptCoordinator) refuse(ctx context.Context, run *attemptRun, reason string) AttemptRunResponse {
	c.journal(ctx, run, EventAttemptRefused, refusedPayload(run.req.Image, reason))
	return run.response(AttemptCategoryRefused, reason)
}

// refusedPayload names the image only when it is a pinned digest.
func refusedPayload(image, reason string) attemptRefusedPayload {
	if attempt.ValidateImageDigest(image) != nil {
		image = ""
	}
	return attemptRefusedPayload{ImageDigest: image, Reason: reason}
}

// launch prepares the workspace and the channel, journals attempt.started, then runs and judges the worker.
func (c *AttemptCoordinator) launch(ctx context.Context, run *attemptRun) AttemptRunResponse {
	attemptID, idErr := c.startup.NewID()
	token, tokenErr := c.seams.NewToken()
	if idErr != nil || tokenErr != nil {
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	run.attemptID = attemptID
	identity := AttemptIdentity{AttemptID: attemptID, TraceID: run.traceID, Token: token, Task: run.req.Task}
	if run.req.Task == AttemptTaskComplete || run.req.Task == AttemptTaskPlan ||
		run.req.Task == AttemptTaskExecuteStep {
		identity.CompletionTimeout = run.req.EffectiveTimeout()
	}
	ws, err := c.seams.Workspaces.Prepare(ctx, identity, run.assets)
	if err != nil {
		if errors.Is(err, attempt.ErrAssetBudgetExceeded) {
			return c.refuse(ctx, run, attempt.ReasonAssetBudgetExceeded)
		}
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	agentSHA := ws.AgentSHA256()
	if run.req.Task == AttemptTaskComplete {
		if _, digestErr := leaf.ParseDigest(string(agentSHA)); digestErr != nil {
			c.release(run, ws)
			return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
		}
	}
	if handOverErr := c.seams.Runtime.HandOverStaging(ctx, ws.StagingDir()); handOverErr != nil {
		c.release(run, ws)
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	ch, err := c.seams.Channels.Open(ctx, ws, identity)
	if err != nil {
		c.release(run, ws)
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	if err := c.appendRow(ctx, run, EventAttemptStarted, c.startedPayload(run, agentSHA)); err != nil {
		_ = ch.Close()
		c.release(run, ws)
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	handler := &attemptHandler{coordinator: c, run: run}
	outcome, runErr := c.runWorker(ctx, run, ws, ch, handler)
	run.ipcDenied = handler.deniedCount()
	return c.judge(ctx, run, ws, outcome, runErr, handler.result())
}

func (c *AttemptCoordinator) startedPayload(run *attemptRun, agentSHA leaf.Digest) attemptStartedPayload {
	skills := run.assets.Skills
	if skills == nil {
		skills = []string{}
	}
	return attemptStartedPayload{
		AttemptID: run.attemptID, Mode: string(attempt.WorkerModeSandboxed), ImageDigest: run.req.Image,
		Task: run.req.Task, Role: run.req.Role, Lang: string(run.req.Lang), Skills: skills, AgentSHA256: agentSHA,
	}
}

// runWorker serves the channel while the worker runs, then closes it before the removal check.
func (c *AttemptCoordinator) runWorker(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace, ch AttemptChannel, handler *attemptHandler,
) (attempt.AttemptOutcome, error) {
	timeout := run.req.EffectiveTimeout()
	runCtx, cancelRun := context.WithTimeout(ctx, timeout)
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = ch.Serve(runCtx, handler)
	}()
	outcome, runErr := c.seams.Runtime.RunWorker(runCtx, attempt.WorkerRunSpec{
		AttemptID:      run.attemptID,
		ImageDigest:    run.req.Image,
		Command:        []string{attempt.ContainerExecutable, attemptProbeCommand, run.req.Task},
		ScratchLimit:   attempt.DefaultScratchLimit,
		PIDsLimit:      attempt.DefaultPIDsLimit,
		MemoryLimit:    attempt.DefaultMemoryLimit,
		CPUsLimit:      attempt.DefaultCPUsLimit,
		NofileLimit:    attempt.DefaultNofileLimit,
		Timeout:        timeout,
		Mode:           attempt.WorkerModeSandboxed,
		Mounts:         ws.Mounts(),
		EnvFile:        ws.EnvFile(),
		SeccompProfile: ws.SeccompProfile(),
		Task:           run.req.Task,
	})
	cancelRun()
	<-served
	_ = ch.Close()
	return outcome, runErr
}

// judge verifies removal, inspects staging, checks the reported assets and journals the final row.
func (c *AttemptCoordinator) judge(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace,
	outcome attempt.AttemptOutcome, runErr error, result workerResult,
) AttemptRunResponse {
	cleanupCtx := context.WithoutCancel(ctx)
	proof, reason, ready := c.readyJudgement(cleanupCtx, run, ws, outcome, result)
	if !ready {
		return c.quarantine(cleanupCtx, run, ws, reason, nil)
	}
	staging, inspectErr := ws.Inspect(cleanupCtx, proof, stagingPolicy(run.req.Task))
	switch {
	case inspectErr != nil:
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonStagingUnreadable, nil)
	case !staging.OK || staging.Quarantined:
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonStagingViolation, staging.Violations)
	}
	category, reason := finishedCategory(ctx, outcome, runErr)
	if run.req.Task == AttemptTaskExecuteStep {
		return c.judgeExecuteStep(cleanupCtx, run, ws, staging, executeStepJudgement{
			outcome: outcome, category: category, reason: reason, result: result,
		})
	}
	if category == AttemptCategoryCompleted && !assetsMatch(run.assets.Files, result.report) {
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonAssetMismatch, nil)
	}
	resp := run.response(category, reason)
	if !checkTaskReply(cleanupCtx, run, ws, proof, staging, result, &resp) {
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonCompletionMismatch, nil)
	}
	for _, entry := range staging.Entries {
		resp.StagedFiles++
		resp.StagedBytes += entry.Size
	}
	journalErr := c.appendRow(cleanupCtx, run, EventAttemptFinished, attemptFinishedPayload{
		AttemptID: run.attemptID, Category: category, ExitCode: outcome.ExitCode,
		StagedFiles: resp.StagedFiles, StagedBytes: resp.StagedBytes, IPCDenied: run.ipcDenied,
		SeccompProfileSHA256: reportSeccompProfile(result.report),
	})
	c.release(run, ws)
	if journalErr != nil {
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	return resp
}

// readyJudgement verifies removal, ownership and the removal proof before staging inspection.
func (c *AttemptCoordinator) readyJudgement(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace,
	outcome attempt.AttemptOutcome, result workerResult,
) (attempt.RemovalProof, string, bool) {
	removed, verifyErr := c.seams.Runtime.VerifyRemoved(ctx, run.attemptID)
	proof, proofErr := attempt.NewRemovalProof(attempt.AttemptOutcome{
		CleanedUp: verifyErr == nil && removed, Quarantined: outcome.Quarantined,
	}, run.attemptID)
	if run.prepared != nil {
		run.prepared.setProof(proof)
		run.prepared.setReport(result.report)
	}
	if proofErr != nil {
		return proof, AttemptReasonCleanupFailed, false
	}
	if reason, ok := c.readyStagingOwnership(ctx, ws.StagingDir()); !ok {
		return proof, reason, false
	}
	if run.req.Task == AttemptTaskExecuteStep {
		execWS, ok := ws.(ExecutionWorkspace)
		if !ok {
			return proof, AttemptReasonStagingUnreadable, false
		}
		if reason, ok := c.readyWorkOwnership(ctx, execWS.WorkDir()); !ok {
			return proof, reason, false
		}
	}
	return proof, "", true
}

func checkTaskReply(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace, proof attempt.RemovalProof,
	staging attempt.StagingReport, result workerResult, resp *AttemptRunResponse,
) bool {
	switch run.req.Task {
	case AttemptTaskComplete:
		return checkCompletionResult(ctx, ws, proof, staging, result, resp)
	case AttemptTaskPlan:
		return checkPlanReplyResult(ctx, ws, proof, staging, result, resp)
	default:
		return true
	}
}

func (c *AttemptCoordinator) judgeExecuteStep(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace, staging attempt.StagingReport,
	judgement executeStepJudgement,
) AttemptRunResponse {
	result := judgement.result
	category, reason, reportValid := executeStepCategory(run, judgement.category, judgement.reason, result)
	if category == AttemptCategoryCompleted && reportValid && !assetsMatch(run.assets.Files, result.report) {
		return c.quarantine(ctx, run, ws, AttemptReasonAssetMismatch, nil)
	}
	if reportValid {
		if !checkExecuteStepResult(staging, *result.report, category) {
			return c.quarantine(ctx, run, ws, AttemptReasonStepResultMismatch, nil)
		}
		if err := c.journalTerminalParseErrors(ctx, run, result.report.ParseErrors); err != nil {
			c.release(run, ws)
			return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
		}
	}
	if err := ws.RemoveToken(); err != nil {
		return c.quarantine(ctx, run, ws, AttemptReasonCleanupFailed, nil)
	}
	if err := c.journalHitlEvents(ctx, run, result, reportValid); err != nil {
		c.release(run, ws)
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	resp := run.response(category, reason)
	for _, entry := range staging.Entries {
		resp.StagedFiles++
		resp.StagedBytes += entry.Size
	}
	journalErr := c.appendRow(ctx, run, EventAttemptFinished, attemptFinishedPayload{
		AttemptID: run.attemptID, Category: category, ExitCode: judgement.outcome.ExitCode,
		StagedFiles: resp.StagedFiles, StagedBytes: resp.StagedBytes, IPCDenied: run.ipcDenied,
		SeccompProfileSHA256: reportSeccompProfile(result.report),
	})
	if journalErr != nil {
		c.release(run, ws)
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	return resp
}

// readyStagingOwnership inspects and reclaims staging, returning a quarantine reason on failure.
func (c *AttemptCoordinator) readyStagingOwnership(ctx context.Context, stagingDir string) (string, bool) {
	ownership, ownershipErr := c.seams.Runtime.InspectStagingOwnership(ctx, stagingDir)
	if ownershipErr != nil {
		return AttemptReasonStagingUnreadable, false
	}
	if ownership.DaemonOwned > 0 {
		return AttemptReasonWorkerUIDMapped, false
	}
	if reclaimErr := c.seams.Runtime.ReclaimStaging(ctx, stagingDir); reclaimErr != nil {
		return AttemptReasonStagingReclaimFailed, false
	}
	return "", true
}

// readyWorkOwnership inspects and reclaims the execute-step work tree, returning a quarantine reason on failure.
func (c *AttemptCoordinator) readyWorkOwnership(ctx context.Context, workDir string) (string, bool) {
	ownership, ownershipErr := c.seams.Runtime.InspectWorkOwnership(ctx, workDir)
	if ownershipErr != nil {
		return AttemptReasonStagingUnreadable, false
	}
	if ownership.DaemonOwned > 0 {
		return AttemptReasonWorkerUIDMapped, false
	}
	if reclaimErr := c.seams.Runtime.ReclaimWork(ctx, workDir); reclaimErr != nil {
		return AttemptReasonStagingReclaimFailed, false
	}
	return "", true
}

// release removes the attempt directory and logs a failed removal.
func (c *AttemptCoordinator) release(run *attemptRun, ws AttemptWorkspace) {
	var err error
	if run.prepared != nil {
		err = run.prepared.releaseWorkspace()
	} else {
		_, err = ws.Release(false)
	}
	if err != nil {
		c.logger.Error(RecordAttemptReleaseFailed, fieldAttemptID, run.attemptID, fieldTraceID, run.traceID)
	}
}

// finishedCategory maps the worker outcome to a response category and reason.
func finishedCategory(ctx context.Context, outcome attempt.AttemptOutcome, runErr error) (category, reason string) {
	switch {
	case ctx.Err() != nil || outcome.Category == attempt.OutcomeCanceled:
		return AttemptCategoryCancelled, ""
	case outcome.Category == attempt.OutcomeTimedOut:
		return AttemptCategoryFailed, attempt.OutcomeTimedOut
	case runErr != nil:
		return AttemptCategoryFailed, attempt.ReasonRuntimeError
	case outcome.Category != attempt.OutcomeOK || outcome.ExitCode != 0:
		return AttemptCategoryFailed, attempt.OutcomeFailed
	default:
		return AttemptCategoryCompleted, ""
	}
}

// reportSeccompProfile returns the reported worker seccomp profile digest, or empty when no report exists.
func reportSeccompProfile(report *attempt.WorkerReport) leaf.Digest {
	if report == nil {
		return ""
	}
	return leaf.Digest(report.SeccompProfileSHA256)
}

// assetsMatch requires a report whose digests equal the staged files one for one, with read-only assets.
func assetsMatch(files map[string][]byte, report *attempt.WorkerReport) bool {
	if report == nil || !report.AssetsReadOnly || len(report.Assets) != len(files) {
		return false
	}
	seen := make([]string, 0, len(report.Assets))
	for _, digest := range report.Assets {
		data, ok := files[digest.Path]
		if !ok || slices.Contains(seen, digest.Path) {
			return false
		}
		sum := sha256.Sum256(data)
		if digest.SHA256 != hex.EncodeToString(sum[:]) {
			return false
		}
		seen = append(seen, digest.Path)
	}
	return true
}

func (c *AttemptCoordinator) quarantine(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace, reason string, violations []string,
) AttemptRunResponse {
	if violations == nil {
		violations = []string{}
	}
	if err := ws.RemoveToken(); err != nil {
		c.logger.Error(RecordAttemptReleaseFailed,
			fieldAttemptID, run.attemptID, fieldTraceID, run.traceID)
	}
	c.journal(ctx, run, EventAttemptQuarantined, attemptQuarantinedPayload{
		AttemptID: run.attemptID, Reason: reason, Violations: violations, IPCDenied: run.ipcDenied,
	})
	resp := run.response(AttemptCategoryQuarantined, reason)
	resp.KeptDir, _ = ws.Release(true)
	return resp
}

func (r *attemptRun) response(category, reason string) AttemptRunResponse {
	return AttemptRunResponse{AttemptID: r.attemptID, Category: category, Reason: reason, TraceID: r.traceID}
}

// journal appends one attempt row and logs a failed append. Only attempt.started withholds the launch.
func (c *AttemptCoordinator) journal(ctx context.Context, run *attemptRun, action string, body any) {
	_ = c.appendRow(ctx, run, action, body)
}

func (c *AttemptCoordinator) appendRow(ctx context.Context, run *attemptRun, action string, body any) error {
	target := attemptTarget
	if run.attemptID != "" {
		target = run.attemptID
	}
	ack, err := appendDaemonRowAck(context.WithoutCancel(ctx), c.startup, action, target, run.traceID, body)
	if err == nil && (run.req.Task == AttemptTaskComplete || run.req.Task == AttemptTaskPlan) &&
		!validJournalAck(ack, singleRowAckCount) {
		err = errAttemptAck
	}
	if err != nil {
		c.logger.Error(RecordAttemptJournalFailed,
			fieldAttemptID, run.attemptID, fieldTraceID, run.traceID, fieldAttemptAction, action)
	}
	return err
}

// attemptHandler answers one attempt's worker. It keeps the first report and counts every refusal.
type attemptHandler struct {
	coordinator      *AttemptCoordinator
	run              *attemptRun
	mu               sync.Mutex
	report           *attempt.WorkerReport
	reportRejected   bool
	claimed          bool
	completionDigest string
	providerRefusal  leaf.ProviderReason
	denied           int
	executionCall    int
}

func (h *attemptHandler) Ping(context.Context) error { return nil }

func (h *attemptHandler) ReportResult(_ context.Context, r attempt.WorkerReport) error {
	if h.run != nil && h.run.req.Task == AttemptTaskExecuteStep {
		if err := validateExecuteStepReport(r, executeStepMaxIterations(h.run.req)); err != nil {
			h.mu.Lock()
			h.reportRejected = true
			h.mu.Unlock()
			return err
		}
	}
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

func (h *attemptHandler) result() workerResult {
	h.mu.Lock()
	defer h.mu.Unlock()
	return workerResult{
		report: h.report, reportRejected: h.reportRejected,
		digest: h.completionDigest, refusal: h.providerRefusal,
	}
}
