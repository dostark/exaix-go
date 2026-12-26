package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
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

	attemptTarget       = "attempt"
	fieldAttemptID      = "attempt_id"
	fieldTraceID        = "trace_id"
	fieldAttemptAction  = "action"
	attemptProbeCommand = "agent"
)

// ErrAttemptSeams reports a startup without the journal, clock, ID source or attempt seams.
var ErrAttemptSeams = errors.New("attempt_seams_invalid")

// errSecondReport refuses a second report_result from one worker.
var errSecondReport = errors.New("report_already_received")

var errAttemptAck = errors.New("attempt_journal_ack_invalid")

// WorkerRuntime attests, qualifies and runs worker containers.
type WorkerRuntime interface {
	Attest(ctx context.Context) (attempt.ProfileAttestation, error)
	Qualify(ctx context.Context, imageDigest string) (attempt.QualificationReport, error)
	RunWorker(ctx context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error)
	VerifyRemoved(ctx context.Context, attemptID string) (bool, error)
	HandOverStaging(ctx context.Context, stagingDir string) error
	InspectStagingOwnership(ctx context.Context, stagingDir string) (attempt.StagingOwnershipReport, error)
	ReclaimStaging(ctx context.Context, stagingDir string) error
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
	Inspect(
		ctx context.Context, proof attempt.RemovalProof, policy attempt.StagingPolicy,
	) (attempt.StagingReport, error)
	Release(keep bool) (keptDir string, err error)
}

// AttemptIdentity names one attempt, its trace and its worker token.
type AttemptIdentity struct {
	AttemptID string
	TraceID   string
	Token     string
	Task      string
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
	// RouteRestriction pins content-bound attempts to their selected route. The control wire never sets it.
	RouteRestriction leaf.RouteRestriction `json:"-"`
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

// AttemptControlDeadline bounds one attempt.run exchange: qualification, the attempt, cleanup and a margin.
func AttemptControlDeadline(timeout time.Duration) time.Duration {
	return AttemptQualifyBudget + timeout + attempt.DefaultCleanupTimeout + AttemptControlMargin
}

// AttemptCoordinatorConfig configures an AttemptCoordinator independently of daemon lifecycle wiring.
type AttemptCoordinatorConfig struct {
	Journal           Journal
	Provider          ProviderBroker
	PortalTools       func(ctx context.Context, req PortalToolRequest) ([]l0.ToolCallResult, error)
	MemorySearch      func(ctx context.Context, query l0.MemoryQuery) ([]schemas.MemoryHit, error)
	PlanningConfig    func() PlanningConfigSnapshot
	Tokenizer         l0.Tokenizer
	BindingChecker    func(ctx context.Context, binding PortalBinding) string
	ProviderSelection l0.ProviderSelection
	// RoutePlan is the immutable boot resolution of the active provider route chain.
	RoutePlan l0.ProviderRoutePlan
	Attempts  *AttemptSeams
	Clock     func() time.Time
	NewID     func() (string, error)
	Logger    *slog.Logger
}

// AttemptCoordinator runs isolated worker attempts against the injected seams and journals every outcome.
type AttemptCoordinator struct {
	cfg              AttemptCoordinatorConfig
	seams            AttemptSeams
	logger           *slog.Logger
	slots            chan struct{}
	mu               sync.Mutex
	qualified        map[string]bool
	admitted         bool
	completionActive atomic.Bool
}

// NewAttemptCoordinator needs the journal, clock, ID source and every attempt seam.
func NewAttemptCoordinator(cfg AttemptCoordinatorConfig) (*AttemptCoordinator, error) {
	seams := cfg.Attempts
	if cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil || seams == nil ||
		seams.Runtime == nil || seams.Assets == nil || seams.Workspaces == nil || seams.Channels == nil ||
		seams.NewToken == nil {
		return nil, ErrAttemptSeams
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &AttemptCoordinator{
		cfg:       cfg,
		seams:     *seams,
		logger:    logger,
		slots:     make(chan struct{}, MaxConcurrentAttempts),
		qualified: map[string]bool{},
	}, nil
}

// RunPlanAttempt runs one plan task under the configured image.
// It waits for the coordinator slot so a busy dispatch never consumes a validation retry.
func (c *AttemptCoordinator) RunPlanAttempt(ctx context.Context, spec PlanAttemptSpec) (PlanAttemptResult, error) {
	for {
		response := c.Run(ctx, planAttemptRequest(spec))
		if response.Category != AttemptCategoryRefused || response.Reason != AttemptReasonBusy {
			return planAttemptResult(response), nil
		}
		if !c.WaitForSlot(ctx) {
			return PlanAttemptResult{
				Category: AttemptCategoryCancelled, Reason: string(leaf.ProviderCancelled),
			}, ctx.Err()
		}
	}
}

func planAttemptRequest(spec PlanAttemptSpec) AttemptRunRequest {
	prompt := spec.Prompt
	req := AttemptRunRequest{
		Image: spec.Image, Task: AttemptTaskPlan, Role: spec.Role,
		Lang: attempt.AttemptLanguage(spec.Lang), Prompt: &prompt,
		Classification: spec.Classification, TraceID: spec.TraceID,
		PlanningTools: spec.PlanningTools, RouteRestriction: spec.RouteRestriction,
	}
	if spec.PlanningTools != nil {
		req.TimeoutMS = attempt.MaxAttemptTimeout.Milliseconds()
	}
	return req
}

func planAttemptResult(response AttemptRunResponse) PlanAttemptResult {
	result := PlanAttemptResult{
		AttemptID: response.AttemptID, Category: response.Category, Reason: response.Reason,
	}
	if response.Completion == nil {
		return result
	}
	result.Reply = []byte(response.Completion.Content)
	result.ReplySHA = PlanReplyDigest(result.Reply)
	return result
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
}

// Run executes one attempt and always answers. Every row of the attempt carries one trace ID.
func (c *AttemptCoordinator) Run(ctx context.Context, req AttemptRunRequest) AttemptRunResponse {
	traceID := req.TraceID
	if traceID == "" {
		id, err := c.cfg.NewID()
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
	return c.seams.Assets.Resolve(ctx, req.Role, req.Lang)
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
	attemptID, idErr := c.cfg.NewID()
	token, tokenErr := c.seams.NewToken()
	if idErr != nil || tokenErr != nil {
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
	}
	run.attemptID = attemptID
	identity := AttemptIdentity{AttemptID: attemptID, TraceID: run.traceID, Token: token, Task: run.req.Task}
	ws, err := c.seams.Workspaces.Prepare(ctx, identity, run.assets)
	if err != nil {
		if errors.Is(err, attempt.ErrAssetBudgetExceeded) {
			return c.refuse(ctx, run, attempt.ReasonAssetBudgetExceeded)
		}
		return c.refuse(ctx, run, AttemptReasonIsolationUnavailable)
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
	if err := c.appendRow(ctx, run, EventAttemptStarted, c.startedPayload(run)); err != nil {
		_ = ch.Close()
		c.release(run, ws)
		return run.response(AttemptCategoryFailed, AttemptReasonJournalUnavailable)
	}
	handler := &attemptHandler{coordinator: c, run: run}
	outcome, runErr := c.runWorker(ctx, run, ws, ch, handler)
	run.ipcDenied = handler.deniedCount()
	return c.judge(ctx, run, ws, outcome, runErr, handler.workerReport())
}

func (c *AttemptCoordinator) startedPayload(run *attemptRun) attemptStartedPayload {
	skills := run.assets.Skills
	if skills == nil {
		skills = []string{}
	}
	return attemptStartedPayload{
		AttemptID: run.attemptID, Mode: string(attempt.WorkerModeSandboxed), ImageDigest: run.req.Image,
		Task: run.req.Task, Role: run.req.Role, Lang: string(run.req.Lang), Skills: skills,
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
	})
	cancelRun()
	<-served
	_ = ch.Close()
	return outcome, runErr
}

// judge verifies removal, inspects staging, checks the reported assets and journals the final row.
func (c *AttemptCoordinator) judge(
	ctx context.Context, run *attemptRun, ws AttemptWorkspace,
	outcome attempt.AttemptOutcome, runErr error, report *attempt.WorkerReport,
) AttemptRunResponse {
	cleanupCtx := context.WithoutCancel(ctx)
	removed, verifyErr := c.seams.Runtime.VerifyRemoved(cleanupCtx, run.attemptID)
	proof, proofErr := attempt.NewRemovalProof(attempt.AttemptOutcome{
		CleanedUp: verifyErr == nil && removed, Quarantined: outcome.Quarantined,
	}, run.attemptID)
	if proofErr != nil {
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonCleanupFailed, nil)
	}
	if reason, ok := c.readyStagingOwnership(cleanupCtx, ws.StagingDir()); !ok {
		return c.quarantine(cleanupCtx, run, ws, reason, nil)
	}
	staging, inspectErr := ws.Inspect(cleanupCtx, proof, attempt.DefaultStagingPolicy())
	switch {
	case inspectErr != nil:
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonStagingUnreadable, nil)
	case !staging.OK || staging.Quarantined:
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonStagingViolation, staging.Violations)
	}
	category, reason := finishedCategory(ctx, outcome, runErr)
	if category == AttemptCategoryCompleted && !assetsMatch(run.assets.Files, report) {
		return c.quarantine(cleanupCtx, run, ws, AttemptReasonAssetMismatch, nil)
	}
	resp := run.response(category, reason)
	for _, entry := range staging.Entries {
		resp.StagedFiles++
		resp.StagedBytes += entry.Size
	}
	journalErr := c.appendRow(cleanupCtx, run, EventAttemptFinished, attemptFinishedPayload{
		AttemptID: run.attemptID, Category: category, ExitCode: outcome.ExitCode,
		StagedFiles: resp.StagedFiles, StagedBytes: resp.StagedBytes, IPCDenied: run.ipcDenied,
		SeccompProfileSHA256: reportSeccompProfile(report),
	})
	c.release(run, ws)
	if journalErr != nil {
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

// release removes the attempt directory and logs a failed removal.
func (c *AttemptCoordinator) release(run *attemptRun, ws AttemptWorkspace) {
	if _, err := ws.Release(false); err != nil {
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
	sink := journalRowSink{journal: c.cfg.Journal, newID: c.cfg.NewID, clock: c.cfg.Clock}
	ack, err := sink.appendAck(context.WithoutCancel(ctx), action, target, run.traceID, body)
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
