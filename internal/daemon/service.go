package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

// State names one lifecycle phase of the foreground daemon.
type State string

// The closed daemon lifecycle states.
const (
	StateStarting State = "starting"
	StateReady    State = "ready"
	StateStopping State = "stopping"
)

// StopReason names why the daemon ended.
type StopReason string

// The closed daemon stop reasons.
const (
	StopReasonSignal        StopReason = "signal"
	StopReasonOperator      StopReason = "operator"
	StopReasonWatchFailed   StopReason = "watch_failed"
	StopReasonJournalFailed StopReason = "journal_failed"
	StopReasonControlFailed StopReason = "control_failed"
)

// Domain event action names emitted by the daemon lifecycle.
const (
	EventDaemonStarting    = "daemon.starting"
	EventDaemonReady       = "daemon.ready"
	EventDaemonStartFailed = "daemon.start_failed"
	EventDaemonStopping    = "daemon.stopping"
	EventDaemonStopped     = "daemon.stopped"
	EventFileDetected      = "file.detected"
)

// ErrWatchRetry signals that a file detection row hit transient contention and must be retried on the next scan.
var (
	ErrWatchRetry = errors.New("watch_retry")
	// ErrDrainTimeout reports that a background producer did not stop within DrainLimit.
	ErrDrainTimeout = errors.New("drain_timeout")
	// ErrInvalidStartup reports a Startup value that omits a required dependency.
	ErrInvalidStartup = errors.New("invalid_startup")
	// An operator stop that is accepted before readiness makes publishReady return errStopRequested.
	errStopRequested = errors.New("stop_requested")
)

// WatchChange describes one stable request file change reported by a Watcher.
type WatchChange struct {
	Name string
	Size int64
}

// Watcher monitors the request directory without host imports inside internal/daemon.
type Watcher interface {
	Baseline(ctx context.Context) error
	Run(ctx context.Context, report func(WatchChange) error) error
}

// Profile capability posture values for the Solo Linux daemon profile.
const (
	ProfileSoloLocalLinux = "solo-local-linux"
	EditionSolo           = "solo"
	ControlAuthPeerUID    = "so_peercred_uid"
	JournalAcknowledged   = "sqlite_acknowledged"
	ControlUnavailable    = "unavailable"
	ControlEnabled        = "enabled"
	ControlDisabled       = "disabled"
	// RequestPlanningFactorySlice reports the phase-261 planning half.
	RequestPlanningFactorySlice = "factory_slice"
)

const (
	daemonActor          = "system"
	daemonTarget         = "exaix"
	recordDaemonState    = "daemon.state"
	recordDaemonProfile  = "daemon.profile"
	recordControlRefused = "daemon.control.refused"
	recordAuditDegraded  = "daemon.audit.degraded"
	fieldInstanceID      = "instance_id"
	fieldState           = "state"
	fieldProfile         = "profile"
	fieldEdition         = "edition"
	fieldControlAuth     = "control_auth"
	fieldJournal         = "journal"
	fieldWorkerIso       = "worker_isolation"
	fieldPortalBroker    = "portal_broker"
	fieldNetworkIngress  = "network_ingress"
	fieldProviderEgress  = "provider_egress"
	fieldGrantAlerts     = "grant_alerts"
	fieldJournalSigning  = "journal_signing"
	fieldAction          = "action"
	fieldReason          = "reason"
	defaultDrainLimit    = 10 * time.Second
)

// Journal is the acknowledged journal persistence contract required by the daemon.
type Journal interface {
	EnsureSchema(ctx context.Context) error
	AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error)
}

// ProfileCapabilities reports active and unavailable security controls for one daemon profile.
type ProfileCapabilities struct {
	Edition         string `json:"edition"`
	ControlAuth     string `json:"control_auth"`
	Journal         string `json:"journal"`
	WorkerIsolation string `json:"worker_isolation"`
	PortalBroker    string `json:"portal_broker"`
	NetworkIngress  string `json:"network_ingress"`
	ProviderEgress  string `json:"provider_egress"`
	RequestPlanning string `json:"request_planning"`
	GrantAlerts     int    `json:"grant_alerts"`
	JournalSigning  string `json:"journal_signing"`
}

// SoloLinuxCapabilities returns the capability posture of the solo-local-linux profile.
func SoloLinuxCapabilities() ProfileCapabilities {
	return ProfileCapabilities{
		Edition:         EditionSolo,
		ControlAuth:     ControlAuthPeerUID,
		Journal:         JournalAcknowledged,
		WorkerIsolation: ControlUnavailable,
		PortalBroker:    ControlUnavailable,
		NetworkIngress:  ControlDisabled,
		ProviderEgress:  ControlUnavailable,
		RequestPlanning: ControlUnavailable,
		JournalSigning:  ControlUnavailable,
	}
}

// Startup configures one foreground daemon lifecycle run.
// Clock is required. Journal and Portal each require NewID.
type Startup struct {
	InstanceID       string
	ConfigGeneration string
	ConfigSource     l1.ConfigSourceCategory
	Journal          Journal
	Control          Control
	Portal           *broker.Broker
	// StopDrain runs once inside the bounded stop drain after the stop rows and before the journal closes.
	StopDrain func(context.Context) error
	// JournalSigning reports the journal signing posture as enabled or unavailable.
	JournalSigning string
	RequestSubmit  func(context.Context, ControlRequest) ControlResponse
	RequestClarify func(context.Context, ControlRequest) ControlResponse
	// PlanControl serves plan.show and plan.approve for the owner peer.
	PlanControl func(context.Context, ControlRequest) ControlResponse
	// DependencyControl serves dependency.approve for the owner peer.
	DependencyControl func(context.Context, ControlRequest) ControlResponse
	// RunReverify serves run.reverify for the owner peer.
	RunReverify func(context.Context, ControlRequest) ControlResponse
	// ExecutionScheduler runs approved steps serially after readiness.
	ExecutionScheduler *StepScheduler
	Provider           ProviderBroker
	ProviderConfigured bool
	// PlanningConfig supplies and reloads the planning config snapshot.
	PlanningConfig *ReloadablePlanningConfig
	// ProviderSelection names the selected provider and where the selection came from. Status reports both.
	ProviderSelection  l0.ProviderSelection
	Attempts           *AttemptSeams
	AttemptCoordinator *AttemptCoordinator
	RequestController  *RunController
	PlanImage          string
	Watcher            Watcher
	RequestDirRel      string
	IsBusy             func(error) bool
	Logger             *slog.Logger
	Clock              func() time.Time
	NewID              func() (string, error)
	DrainLimit         time.Duration
	PID                int
}

// detectionAppendError marks a watcher failure that the journal caused, not the directory scan.
type detectionAppendError struct {
	cause error
}

func (e *detectionAppendError) Error() string { return e.cause.Error() }

func (e *detectionAppendError) Unwrap() error { return e.cause }

type service struct {
	mu           sync.Mutex
	state        State
	startedAt    time.Time
	startup      Startup
	logger       *slog.Logger
	caps         ProfileCapabilities
	operatorStop chan struct{}
	stopOnce     sync.Once
	drainOnce    sync.Once
	recoveryOnce sync.Once
	recoveryDone chan struct{}
	attempts     *AttemptCoordinator
}

func (s *service) finishStartupRecovery() {
	s.recoveryOnce.Do(func() { close(s.recoveryDone) })
}

func (s *service) recoveryPending() bool {
	if s.recoveryDone == nil {
		return false
	}
	select {
	case <-s.recoveryDone:
		return false
	default:
		return true
	}
}

// Run executes the foreground daemon lifecycle until ctx is canceled or a fatal error occurs.
func Run(ctx context.Context, startup Startup) (StopReason, error) {
	if startup.Clock == nil || ((startup.Journal != nil || startup.Portal != nil) && startup.NewID == nil) {
		return "", ErrInvalidStartup
	}
	logger := startup.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	caps := startupCapabilities(startup)
	svc := &service{
		state:        StateStarting,
		startedAt:    startup.Clock().UTC(),
		startup:      startup,
		logger:       logger,
		caps:         caps,
		operatorStop: make(chan struct{}),
		recoveryDone: make(chan struct{}),
	}
	if startup.ExecutionScheduler == nil {
		svc.finishStartupRecovery()
	}
	if err := svc.attachAttempts(ctx); err != nil {
		return "", ErrInvalidStartup
	}
	if err := startJournal(ctx, startup, svc.caps); err != nil {
		if ctx.Err() != nil {
			//nolint:nilerr // A signal before the starting row is acknowledged is an ordered stop.
			return StopReasonSignal, nil
		}
		return StopReasonJournalFailed, err
	}
	logProfile(logger, startup.InstanceID, svc.caps)
	controlErrCh, cancelControl := svc.startControl(ctx)
	logger.Info(recordDaemonState, fieldInstanceID, startup.InstanceID, fieldState, string(StateStarting))
	watch, err := svc.startWatcher(ctx)
	if err != nil {
		return svc.endStart(ctx, StopReasonWatchFailed, err, nil, nil, cancelControl, controlErrCh)
	}
	if err := svc.publishReady(ctx); err != nil {
		if errors.Is(err, errStopRequested) {
			return svc.finishLifecycle(
				ctx, StopReasonOperator, nil, watch.cancel, watch.errCh, cancelControl, controlErrCh,
			)
		}
		return svc.endStart(
			ctx, StopReasonJournalFailed, err, watch.cancel, watch.errCh, cancelControl, controlErrCh,
		)
	}
	logger.Info(recordDaemonState, fieldInstanceID, startup.InstanceID, fieldState, string(StateReady))
	if stopReason, err := startExecution(ctx, startup.ExecutionScheduler); stopReason != "" {
		return svc.finishLifecycle(
			ctx, stopReason, err, watch.cancel, watch.errCh, cancelControl, controlErrCh,
		)
	}
	svc.finishStartupRecovery()
	if err := watch.startController(); err != nil {
		return svc.finishLifecycle(
			ctx, StopReasonWatchFailed, err, watch.cancel, watch.errCh, cancelControl, controlErrCh,
		)
	}

	reason, runErr := waitLifecycle(ctx, svc.operatorStop, controlErrCh, watch.errCh)
	return svc.finishLifecycle(ctx, reason, runErr, watch.cancel, watch.errCh, cancelControl, controlErrCh)
}

// startExecution starts the scheduler and recovers durable runs. It returns a stop reason when the
// daemon must stop. A signal during the recovery is an ordered stop, not a journal failure.
func startExecution(ctx context.Context, scheduler *StepScheduler) (StopReason, error) {
	if scheduler == nil {
		return "", nil
	}
	scheduler.Start(ctx)
	err := scheduler.Reconcile(ctx)
	switch {
	case err == nil:
		return "", nil
	case ctx.Err() != nil:
		//nolint:nilerr // Signal cancellation during the recovery is an ordered stop, not a failure.
		return StopReasonSignal, nil
	default:
		return StopReasonJournalFailed, err
	}
}

func startupCapabilities(startup Startup) ProfileCapabilities {
	caps := SoloLinuxCapabilities()
	if startup.JournalSigning != "" {
		caps.JournalSigning = startup.JournalSigning
	}
	if startup.Portal != nil {
		caps.PortalBroker = ControlEnabled
		caps.GrantAlerts = startup.Portal.GrantAlerts()
	}
	if startup.RequestController != nil && startup.PlanImage != "" {
		caps.RequestPlanning = RequestPlanningFactorySlice
	}
	return caps
}

func (s *service) attachAttempts(ctx context.Context) error {
	if s.startup.Attempts == nil {
		return nil
	}
	coordinator := s.startup.AttemptCoordinator
	if coordinator == nil {
		var configFn func() PlanningConfigSnapshot
		if s.startup.PlanningConfig != nil {
			configFn = s.startup.PlanningConfig.Current
		}
		created, err := NewAttemptCoordinator(AttemptCoordinatorConfig{
			Journal:           s.startup.Journal,
			Provider:          s.startup.Provider,
			PlanningConfig:    configFn,
			ProviderSelection: s.startup.ProviderSelection,
			Attempts:          s.startup.Attempts,
			Clock:             s.startup.Clock,
			NewID:             s.startup.NewID,
			Logger:            s.startup.Logger,
		})
		if err != nil {
			return err
		}
		coordinator = created
	}
	s.attempts = coordinator
	coordinator.RefreshAdmission(ctx)
	s.caps.WorkerIsolation = coordinator.WorkerIsolation()
	if s.startup.Provider != nil && s.startup.ProviderConfigured {
		s.caps.ProviderEgress = ProviderEgressBrokered
	}
	return nil
}

func (s *service) finishLifecycle(
	ctx context.Context,
	reason StopReason,
	runErr error,
	cancelWatch context.CancelFunc, watchErrCh <-chan error,
	cancelControl context.CancelFunc, controlErrCh <-chan error,
) (StopReason, error) {
	s.setState(StateStopping)
	s.logger.Info(recordDaemonState, fieldInstanceID, s.startup.InstanceID, fieldState, string(StateStopping))

	limit := s.drainLimit()
	teardownCtx, cancelTeardown := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancelTeardown()
	defer s.drainStopJournal(teardownCtx)

	s.appendStopRow(teardownCtx, EventDaemonStopping, reason, reason == StopReasonOperator)

	timedOut, watchErr := drainWatcher(teardownCtx, cancelWatch, watchErrCh)
	ctrlTimedOut, ctrlErr := drainWatcher(teardownCtx, cancelControl, controlErrCh)
	if ctrlErr != nil && runErr == nil {
		runErr = ctrlErr
	}
	schedulerErr := s.waitScheduler(teardownCtx, "finish_lifecycle")
	if timedOut || ctrlTimedOut || s.joinController(teardownCtx) != nil || schedulerErr != nil {
		return reason, ErrDrainTimeout
	}
	// The teardown cancels the watcher context, so that cancellation is not a run failure.
	if watchErr != nil && !errors.Is(watchErr, context.Canceled) && runErr == nil {
		runErr = watchErr
	}
	s.appendStopRow(teardownCtx, EventDaemonStopped, reason, false)
	return reason, runErr
}

// drainStopJournal invokes the injected stop-drain hook once inside the bounded teardown context.
func (s *service) drainStopJournal(ctx context.Context) {
	if s.startup.StopDrain == nil {
		return
	}
	s.drainOnce.Do(func() {
		_ = s.startup.StopDrain(ctx)
	})
}

// drainLimit adds the attempt cleanup budget while an attempt runs, so the attempt can journal its final row.
func (s *service) drainLimit() time.Duration {
	limit := defaultDrainLimit
	if s.startup.DrainLimit > 0 {
		limit = s.startup.DrainLimit
	}
	if s.attempts != nil && s.attempts.inFlight() {
		limit += attempt.DefaultCleanupTimeout
		if s.attempts.completionActive.Load() {
			limit += ProviderTerminalAuditBudget
		}
	}
	return limit
}

func drainWatcher(ctx context.Context, cancel context.CancelFunc, errCh <-chan error) (bool, error) {
	if cancel != nil {
		cancel()
	}
	if errCh == nil {
		return false, nil
	}
	select {
	case err := <-errCh:
		return false, err
	case <-ctx.Done():
		return true, nil
	}
}

func (s *service) stopOnSignal(
	ctx context.Context,
	cancelWatch context.CancelFunc, watchErrCh <-chan error,
	cancelControl context.CancelFunc, controlErrCh <-chan error,
) {
	s.setState(StateStopping)
	s.logger.Info(recordDaemonState, fieldInstanceID, s.startup.InstanceID, fieldState, string(StateStopping))
	teardownCtx, cancelTeardown := context.WithTimeout(context.WithoutCancel(ctx), s.drainLimit())
	defer cancelTeardown()
	defer s.drainStopJournal(teardownCtx)
	s.stopBackground(teardownCtx, cancelWatch, watchErrCh, cancelControl, controlErrCh)
	_ = s.waitScheduler(teardownCtx, "stop_on_signal")
	teardownJournal(ctx, s.startup, s.logger, StopReasonSignal)
}

// endStart ends a start that did not reach ready. A signal gives an ordered stop and no failure row.
func (s *service) endStart(
	ctx context.Context,
	reason StopReason, startErr error,
	cancelWatch context.CancelFunc, watchErrCh <-chan error,
	cancelControl context.CancelFunc, controlErrCh <-chan error,
) (StopReason, error) {
	if ctx.Err() != nil {
		s.stopOnSignal(ctx, cancelWatch, watchErrCh, cancelControl, controlErrCh)
		//nolint:nilerr // Signal cancellation during startup is an ordered stop, not a failure.
		return StopReasonSignal, nil
	}
	s.abortStart(ctx, reason, cancelWatch, watchErrCh, cancelControl, controlErrCh)
	return reason, startErr
}

func (s *service) abortStart(
	ctx context.Context,
	reason StopReason,
	cancelWatch context.CancelFunc, watchErrCh <-chan error,
	cancelControl context.CancelFunc, controlErrCh <-chan error,
) {
	s.recordStartFailed(ctx, string(reason))
	s.setState(StateStopping)
	teardownCtx, cancelTeardown := context.WithTimeout(context.WithoutCancel(ctx), s.drainLimit())
	defer cancelTeardown()
	defer s.drainStopJournal(teardownCtx)
	s.stopBackground(teardownCtx, cancelWatch, watchErrCh, cancelControl, controlErrCh)
	_ = s.waitScheduler(teardownCtx, "abort_start")
	teardownJournal(ctx, s.startup, s.logger, reason)
}

func (s *service) stopBackground(
	ctx context.Context,
	cancelWatch context.CancelFunc, watchErrCh <-chan error,
	cancelControl context.CancelFunc, controlErrCh <-chan error,
) {
	_, _ = drainWatcher(ctx, cancelWatch, watchErrCh)
	_, _ = drainWatcher(ctx, cancelControl, controlErrCh)
	_ = s.joinController(ctx)
}

// waitScheduler cancels and waits for the execution scheduler before the stopped row and journal close.
func (s *service) waitScheduler(ctx context.Context, operation string) error {
	scheduler := s.startup.ExecutionScheduler
	if scheduler == nil {
		return nil
	}
	if err := scheduler.Wait(ctx); err != nil {
		s.logger.Error(RecordExecutionSchedulerDrainTimeout,
			fieldOperation, operation, fieldTimeoutMS, s.drainLimit().Milliseconds())
		return err
	}
	return nil
}

// joinController waits for the request controller after the watcher context is canceled.
// The controller context derives from the watcher context, so the cancel also ends an active attempt.
func (s *service) joinController(ctx context.Context) error {
	if s.startup.RequestController == nil {
		return nil
	}
	if err := s.startup.RequestController.Wait(ctx); err != nil {
		s.logger.Error(RecordRequestControllerDrainTimeout, fieldInstanceID, s.startup.InstanceID)
		return err
	}
	return nil
}

func (s *service) publishReady(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.state == StateStopping {
		return errStopRequested
	}
	if s.startup.Journal != nil {
		err := appendLifecycleRow(ctx, s.startup, EventDaemonReady, readyPayload{
			InstanceID:       s.startup.InstanceID,
			ConfigGeneration: s.startup.ConfigGeneration,
		})
		if err != nil {
			return err
		}
	}
	s.state = StateReady
	return nil
}

func (s *service) recordStartFailed(ctx context.Context, reason string) {
	if s.startup.Journal == nil {
		return
	}
	limit := s.startup.DrainLimit
	if limit <= 0 {
		limit = defaultDrainLimit
	}
	failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	err := appendLifecycleRow(failCtx, s.startup, EventDaemonStartFailed, startFailedPayload{
		InstanceID:       s.startup.InstanceID,
		ConfigGeneration: s.startup.ConfigGeneration,
		Reason:           reason,
	})
	if err != nil {
		s.logger.Error(
			recordAuditDegraded,
			fieldInstanceID, s.startup.InstanceID,
			fieldAction, EventDaemonStartFailed,
			fieldReason, err.Error(),
		)
	}
}

type watcherStartup struct {
	errCh           <-chan error
	cancel          context.CancelFunc
	startController func() error
}

func (s *service) startWatcher(ctx context.Context) (watcherStartup, error) {
	if s.startup.Watcher == nil {
		return watcherStartup{
			cancel: func() {}, startController: func() error { return nil },
		}, nil
	}
	if err := s.startup.Watcher.Baseline(ctx); err != nil {
		return watcherStartup{}, err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	startController := func() error {
		if s.startup.RequestController == nil {
			return nil
		}
		s.startup.RequestController.Start(watchCtx)
		return s.startup.RequestController.Reconcile(watchCtx)
	}
	errCh := make(chan error, 1)
	go func() {
		defer close(errCh)
		errCh <- s.startup.Watcher.Run(watchCtx, func(ch WatchChange) error {
			return s.reportFileDetected(watchCtx, ch)
		})
	}()
	return watcherStartup{errCh: errCh, cancel: cancel, startController: startController}, nil
}

func (s *service) reportFileDetected(ctx context.Context, ch WatchChange) error {
	if s.startup.Journal == nil {
		return nil
	}
	target := ch.Name
	if s.startup.RequestDirRel != "" {
		target = s.startup.RequestDirRel + "/" + ch.Name
	}
	err := appendTargetedRow(ctx, s.startup, EventFileDetected, target, fileDetectedPayload{
		InstanceID: s.startup.InstanceID,
		Size:       ch.Size,
	})
	if err == nil {
		if s.startup.RequestController != nil {
			return s.startup.RequestController.HandleDetected(ctx, ch.Name)
		}
		return s.reportPlanningUnavailable(ctx, target)
	}
	if s.startup.IsBusy != nil && s.startup.IsBusy(err) {
		return ErrWatchRetry
	}
	return &detectionAppendError{cause: err}
}

// reportPlanningUnavailable journals the skip of a detected file when no planning image is configured.
func (s *service) reportPlanningUnavailable(ctx context.Context, target string) error {
	err := appendTargetedRow(ctx, s.startup, EventRequestSkipped, target, requestSkippedPayload{
		Reason: "planning_unavailable",
	})
	if err == nil {
		return nil
	}
	if s.startup.IsBusy != nil && s.startup.IsBusy(err) {
		return ErrWatchRetry
	}
	return &detectionAppendError{cause: err}
}

func (s *service) startControl(ctx context.Context) (<-chan error, context.CancelFunc) {
	if s.startup.Control == nil {
		return nil, func() {}
	}
	ctrlCtx, cancel := context.WithCancel(ctx)
	errCh := make(chan error, 1)
	go func() {
		defer close(errCh)
		errCh <- s.startup.Control.Serve(ctrlCtx, s)
	}()
	return errCh, func() {
		cancel()
		_ = s.startup.Control.Close()
	}
}

func waitLifecycle(
	ctx context.Context, operatorStop <-chan struct{}, controlErrCh, watchErrCh <-chan error,
) (StopReason, error) {
	select {
	case <-ctx.Done():
		return StopReasonSignal, nil
	case <-operatorStop:
		return StopReasonOperator, nil
	case err := <-controlErrCh:
		if err != nil {
			return StopReasonControlFailed, err
		}
		return StopReasonSignal, nil
	case err := <-watchErrCh:
		if err != nil && !causedBySignal(ctx, err) {
			return watcherStopReason(err), err
		}
		// The signal cancels the watcher context, so this select can read that error first.
		return StopReasonSignal, nil
	}
}

func causedBySignal(ctx context.Context, err error) bool {
	return ctx.Err() != nil && errors.Is(err, context.Canceled)
}

func watcherStopReason(err error) StopReason {
	if _, journalCaused := errors.AsType[*detectionAppendError](err); journalCaused {
		return StopReasonJournalFailed
	}
	return StopReasonWatchFailed
}
