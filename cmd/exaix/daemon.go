package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	daemonWord              = "daemon"
	daemonSyntax            = "exaix daemon [--config <path>]"
	daemonErrorPrefix       = "daemon error: "
	daemonJournalPrefix     = "journal_"
	exitAlreadyRunning      = 4
	daemonDrainLimit        = 10 * time.Second
	uuidByteCount           = 16
	uuidVersionIndex        = 6
	uuidVariantIndex        = 8
	uuidVersionMask         = 0x0f
	uuidVersionFour         = 0x40
	uuidVariantMask         = 0x3f
	uuidVariantRFC4122      = 0x80
	uuidSeg1End             = 4
	uuidSeg2End             = 6
	uuidSeg3End             = 8
	uuidSeg4End             = 10
	grantAlertReplayTimeout = 10 * time.Second
	recordDaemonFailed      = "daemon.failed"
	daemonFieldInstID       = "instance_id"
	daemonFieldReason       = "reason"
	daemonFieldStop         = "stop_reason"
)

type daemonOptions struct {
	configPath string
}

func isDaemonCommand(args []string) bool {
	return len(args) >= 1 && args[0] == daemonWord
}

func parseDaemonOptions(args []string) (daemonOptions, bool) {
	var opts daemonOptions
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if option != configPathFlag || !setLogValue(&opts.configPath, value) {
			return daemonOptions{}, false
		}
		args = rest
	}
	return opts, true
}

func runDaemon(args []string, _, stderr io.Writer) int {
	opts, valid := parseDaemonOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+daemonSyntax, exitUsage)
	}
	instanceID, err := newUUIDv4()
	if err != nil {
		return writeLine(stderr, daemonErrorPrefix+"internal_error", exitFailure)
	}
	levelVar := new(slog.LevelVar)
	levelVar.Set(slog.LevelInfo)
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: levelVar}))

	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	startup, configDir, configPath, err := loadDaemonStartupConfigPaths(ctx, opts.configPath, instanceID, logger)
	cancel()
	if err != nil {
		reason := configQueryCategory(context.Background(), err)
		logger.Error(recordDaemonFailed, daemonFieldInstID, instanceID, daemonFieldReason, reason)
		message := daemonErrorPrefix + reason
		if refused, ok := errors.AsType[*l1.ConfigOverridesError](err); ok {
			message += "\n" + refused.Error()
		}
		return writeLine(stderr, message, exitFailure)
	}
	levelVar.Set(slogLevelOf(startup.Config.System.LogLevel))

	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		reason := configQueryCategory(context.Background(), err)
		logger.Error(recordDaemonFailed, daemonFieldInstID, instanceID, daemonFieldReason, reason)
		return writeLine(stderr, daemonErrorPrefix+reason, exitFailure)
	}
	if err := validatePlanImage(startup.Config.Planning.Image); err != nil {
		logger.Error(recordDaemonFailed, daemonFieldInstID, instanceID, daemonFieldReason, "plan_image_invalid")
		return writeLine(stderr, daemonErrorPrefix+"plan_image_invalid", exitFailure)
	}
	return runDaemonOwned(root, instanceID, startup, configPath, logger, stderr, defaultDaemonStartupSeam())
}

type daemonStartupSeam struct {
	portalJournal  func(*journalstore.Store, daemonJournalLayer) broker.Journal
	gitTrustedDirs []string
}

func defaultDaemonStartupSeam() daemonStartupSeam {
	return daemonStartupSeam{
		portalJournal: func(_ *journalstore.Store, layer daemonJournalLayer) broker.Journal {
			return layer.journal
		},
	}
}

//nolint:funlen,gocognit,gocyclo // The startup sequence keeps each ownership boundary explicit.
func runDaemonOwned(
	root, instanceID string, startup l1.StartupConfig, configPath string,
	logger *slog.Logger, stderr io.Writer, seam daemonStartupSeam,
) int {
	rtDir, err := daemonhost.OpenRuntimeDir(root, startup.Config.Paths.Runtime)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, daemonHostReason(err))
	}
	defer func() { _ = rtDir.Close() }()

	var endpoint *daemonhost.Endpoint
	defer func() { endpoint.ReleaseStopHold() }()

	lock, code, err := acquireDaemonLock(rtDir)
	if err != nil {
		logger.Error(recordDaemonFailed, daemonFieldInstID, instanceID, daemonFieldReason, daemonHostReason(err))
		return writeLine(stderr, daemonErrorPrefix+daemonHostReason(err), code)
	}
	defer func() { _ = lock.Close() }()

	ownerUID, ok := daemonhost.EffectiveUID()
	if !ok {
		return failDaemonStart(stderr, logger, instanceID, daemonhost.ErrUnsupportedProfile.Error())
	}
	endpoint, err = rtDir.Listen(ownerUID)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, daemonHostReason(err))
	}
	defer func() { _ = endpoint.Close() }()

	store, err := openDaemonJournal(rtDir, startup, logger)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, daemonJournalReason(err))
	}
	defer func() { _ = store.Close() }()
	if err = verifyDaemonJournalChain(context.Background(), store); err != nil {
		return failDaemonJournalChain(stderr, logger, instanceID, err)
	}

	layer := openDaemonJournalLayer(root, ownerUID, store, logger)
	portalJournal := seam.portalJournal(store, layer)
	var portal *daemonPortalAdapter
	if seam.gitTrustedDirs != nil {
		portal, err = openDaemonPortalWithGitTrustedDirs(
			startup, instanceID, portalJournal, logger, time.Now, seam.gitTrustedDirs)
	} else {
		portal, err = openDaemonPortal(startup, instanceID, portalJournal, logger, time.Now)
	}
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, err.Error())
	}
	portal.setPortalsMetaRoot(root, startup.Config.Paths.Portals)
	defer func() { _ = portal.Close() }()

	if err = replayPortalGrantAlerts(store, portal.broker); err != nil {
		return failDaemonStart(stderr, logger, instanceID, daemonJournalReason(err))
	}

	configSource := openReloadablePlanningConfig(startup, configPath, root, layer.journal, logger)
	provider, err := openDaemonProviderWithSource(
		startup, root, ownerUID, layer.journal, logger, time.Now, configSource.Current, egress.SenderOptions{},
	)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, err.Error())
	}

	watcher, requests, reqDirRel, err := openDaemonWatcher(root, startup)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, string(daemon.StopReasonWatchFailed))
	}
	defer func() { _ = requests.Close() }()
	defer func() { _ = watcher.Close() }()

	planning, err := openDaemonPlanning(root, startup, provider.selection, provider.routePlan,
		configSource.Current, layer.journal, provider.broker, provider.sender, portal, ownerUID, logger)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, err.Error())
	}
	defer planning.close()

	sigCtx, cleanupDaemon := daemonSignalContext(configSource, logger)
	defer cleanupDaemon()

	err = startDaemonPhoneBridge(
		sigCtx, startup.Config.PhoneBridge, planning.controller, planning.parks,
		configSource.Current, ownerUID, logger)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, err.Error())
	}

	localAPIServer, err := startDaemonLocalAPI(
		sigCtx, startup.Config.LocalAPI, root, store, planning.controller, logger)
	if err != nil {
		return failDaemonStart(stderr, logger, instanceID, err.Error())
	}
	if localAPIServer != nil {
		defer func() { _ = localAPIServer.Shutdown(context.Background()) }()
	}

	var handlePlan func(context.Context, daemon.ControlRequest) daemon.ControlResponse
	if planning.planControl != nil {
		handlePlan = planning.planControl.Handle
	}
	handleDependency := planning.dependencyControl
	var handleSubmit func(context.Context, daemon.ControlRequest) daemon.ControlResponse
	if planning.submitter != nil {
		handleSubmit = planning.submitter.Submit
	}

	return runDaemonLoop(sigCtx, daemon.Startup{
		InstanceID:         instanceID,
		ConfigGeneration:   startup.Generation,
		ConfigSource:       startup.Source,
		Journal:            layer.journal,
		StopDrain:          layer.stopDrain,
		JournalSigning:     layer.signing,
		Control:            endpoint,
		Portal:             portal.broker,
		RequestSubmit:      handleSubmit,
		RequestClarify:     planning.clarifier,
		PlanControl:        handlePlan,
		DependencyControl:  handleDependency,
		RunReverify:        planning.reverifyControl,
		ExecutionScheduler: planning.execution.scheduler,
		Provider:           provider.broker,
		ProviderConfigured: provider.remoteEgress(startup.Config),
		ProviderSelection:  provider.selection,
		PlanningConfig:     configSource,
		Attempts:           planning.attempts,
		AttemptCoordinator: planning.coordinator,
		RequestController:  planning.controller,
		PlanImage:          startup.Config.Planning.Image,
		Watcher:            &daemonWatcherAdapter{inner: watcher},
		RequestDirRel:      reqDirRel,
		IsBusy:             func(err error) bool { return journalstore.KindOf(err) == journalstore.StoreBusy },
		Logger:             logger,
		Clock:              time.Now,
		NewID:              newUUIDv4,
		DrainLimit:         daemonDrainLimit,
		PID:                os.Getpid(),
	}, instanceID, logger, stderr)
}

func failDaemonStart(stderr io.Writer, logger *slog.Logger, instanceID, reason string) int {
	logger.Error(recordDaemonFailed, daemonFieldInstID, instanceID, daemonFieldReason, reason)
	return writeLine(stderr, daemonErrorPrefix+reason, exitFailure)
}

func daemonSignalContext(
	configSource *daemon.ReloadablePlanningConfig, logger *slog.Logger,
) (signalCtx context.Context, cleanup func()) {
	var cleanupSignals func()
	signalCtx, cleanupSignals = notifyDaemonSignals()
	cleanupReload := startConfigReloadSignals(signalCtx, configSource, logger)
	cleanup = func() {
		cleanupReload()
		cleanupSignals()
	}
	return signalCtx, cleanup
}

func replayPortalGrantAlerts(store *journalstore.Store, portal *broker.Broker) error {
	replayCtx, cancel := context.WithTimeout(context.Background(), grantAlertReplayTimeout)
	defer cancel()
	if err := store.EnsureSchema(replayCtx); err != nil {
		return err
	}
	return portal.RebuildGrantAlerts(replayCtx)
}

// acquireDaemonLock takes the workspace lock and maps an occupied lock to its exit code.
func acquireDaemonLock(rtDir *daemonhost.RuntimeDir) (*daemonhost.Lock, int, error) {
	lock, err := rtDir.Lock()
	if err == nil {
		return lock, exitOK, nil
	}
	code := exitFailure
	if errors.Is(err, daemonhost.ErrAlreadyRunning) {
		code = exitAlreadyRunning
	}
	return nil, code, err
}

// runDaemonLoop serves the daemon lifecycle and reports a failed run.
func runDaemonLoop(
	sigCtx context.Context, runStartup daemon.Startup, instanceID string,
	logger *slog.Logger, stderr io.Writer,
) int {
	stopReason, runErr := daemon.Run(sigCtx, runStartup)
	if runErr != nil {
		reason := daemonRunReason(stopReason, runErr)
		logger.Error(
			recordDaemonFailed,
			daemonFieldInstID, instanceID, daemonFieldReason, reason, daemonFieldStop, string(stopReason),
		)
		return writeLine(stderr, daemonErrorPrefix+reason, exitFailure)
	}
	return exitOK
}

// validatePlanImage refuses a configured image that is not digest-pinned.
func validatePlanImage(image string) error {
	if image == "" {
		return nil
	}
	return attempt.ValidateImageDigest(image)
}

func notifyDaemonSignals() (sigCtx context.Context, cleanup func()) {
	var stopSignals context.CancelFunc
	sigCtx, stopSignals = signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	sigDone := make(chan struct{})
	go func() {
		defer close(sigDone)
		<-sigCtx.Done()
		stopSignals()
	}()
	return sigCtx, func() {
		stopSignals()
		<-sigDone
	}
}

func openDaemonJournal(
	rtDir *daemonhost.RuntimeDir, startup l1.StartupConfig, logger *slog.Logger,
) (*journalstore.Store, error) {
	exists, err := rtDir.JournalExists()
	if err != nil {
		return nil, err
	}
	sqliteCfg := startup.Config.Database.SQLite
	foreignKeys := sqliteCfg.ForeignKeys
	return journalstore.Open(rtDir.JournalPath(), journalstore.Options{
		JournalMode:   sqliteCfg.JournalMode,
		ForeignKeys:   &foreignKeys,
		BusyTimeoutMs: sqliteCfg.BusyTimeoutMs,
		Create:        !exists,
		Logger:        logger,
	})
}

// errJournalChainInvalid reports a stored journal whose hash chain does not verify.
var errJournalChainInvalid = errors.New("journal_chain_invalid")

func failDaemonJournalChain(
	stderr io.Writer, logger *slog.Logger, instanceID string, err error,
) int {
	reason := daemonJournalReason(err)
	if errors.Is(err, errJournalChainInvalid) {
		reason = string(daemon.StopReasonJournalFailed)
	}
	logger.Error(recordDaemonFailed, daemonFieldInstID, instanceID,
		daemonFieldReason, reason, daemonFieldStop, string(daemon.StopReasonJournalFailed))
	return writeLine(stderr, daemonErrorPrefix+reason, exitFailure)
}

// verifyDaemonJournalChain verifies the journal hash chain before any daemon row is appended.
func verifyDaemonJournalChain(ctx context.Context, store *journalstore.Store) error {
	checkCtx, cancel := context.WithTimeout(ctx, configCheckTimeout)
	defer cancel()
	if err := store.EnsureSchema(checkCtx); err != nil {
		return err
	}
	rows, err := store.ChainRows(checkCtx)
	if err != nil {
		return err
	}
	if result := l1.VerifyJournalChain(rows); !result.OK {
		return errJournalChainInvalid
	}
	return nil
}

func daemonJournalReason(err error) string {
	if errors.Is(err, daemonhost.ErrRuntimeDirUnsafe) || errors.Is(err, daemonhost.ErrUnsupportedProfile) {
		return daemonHostReason(err)
	}
	return daemonJournalPrefix + string(journalstore.KindOf(err))
}

func daemonRunReason(stopReason daemon.StopReason, err error) string {
	if storeErr, ok := errors.AsType[*journalstore.StoreError](err); ok {
		return daemonJournalPrefix + string(storeErr.Kind)
	}
	if errors.Is(err, daemon.ErrDrainTimeout) {
		return err.Error()
	}
	if stopReason != "" {
		return string(stopReason)
	}
	return err.Error()
}

type daemonWatcherAdapter struct {
	inner *platform.DirWatcher
}

func (a *daemonWatcherAdapter) Baseline(ctx context.Context) error {
	return a.inner.Baseline(ctx)
}

func (a *daemonWatcherAdapter) Run(ctx context.Context, report func(daemon.WatchChange) error) error {
	return a.inner.Run(ctx, func(ch platform.DirChange) error {
		err := report(daemon.WatchChange{Name: ch.Name, Size: ch.Size})
		if errors.Is(err, daemon.ErrWatchRetry) {
			return platform.ErrWatchRetry
		}
		return err
	})
}

//nolint:revive // the watcher, its retained request root and the relative path travel together.
func openDaemonWatcher(
	root string, startup l1.StartupConfig,
) (*platform.DirWatcher, *os.Root, string, error) {
	requests, relative, err := platform.OpenLocalDir(
		root, startup.Config.Paths.Workspace, startup.Config.Paths.Requests,
	)
	if err != nil {
		return nil, nil, "", err
	}
	watchCfg := startup.Config.Watcher
	watcher, err := platform.OpenDirWatcherAt(requests, platform.DirWatchOptions{
		Interval:       platform.DefaultDirScanInterval,
		Debounce:       time.Duration(watchCfg.DebounceMs) * time.Millisecond,
		StabilityCheck: watchCfg.StabilityCheck,
		Clock:          time.Now,
	})
	if err != nil {
		_ = requests.Close()
		return nil, nil, "", err
	}
	return watcher, requests, relative, nil
}

func loadWorkspaceDaemonStartup(ctx context.Context, explicit string) (l1.StartupConfig, string, error) {
	startup, configDir, err := loadDaemonStartupConfig(ctx, explicit, rand.Text(), nil)
	if err != nil {
		return l1.StartupConfig{}, "", err
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return l1.StartupConfig{}, "", err
	}
	return startup, root, nil
}

func loadDaemonStartupConfig(
	ctx context.Context, explicit, traceID string, logger *slog.Logger,
) (l1.StartupConfig, string, error) {
	startup, configDir, _, err := loadDaemonStartupConfigPaths(ctx, explicit, traceID, logger)
	return startup, configDir, err
}

//nolint:revive // The Step 16 path helper returns the startup config, directory and selected path separately.
func loadDaemonStartupConfigPaths(
	ctx context.Context, explicit, traceID string, logger *slog.Logger,
) (startup l1.StartupConfig, configDir, configPath string, err error) {
	dir, cwdErr := os.Getwd()
	if cwdErr != nil {
		return l1.StartupConfig{}, "", "", cwdErr
	}
	selection := l1.StartupConfigSelection{
		ExplicitPath: explicit,
		StartupDir:   dir,
		Environment:  platform.SnapshotBootEnvironment(l1.EnvConfigPath).Lookup,
	}
	path, source := selection.Select()
	startup, err = loadDaemonStartupConfigAtPath(ctx, path, source, traceID, logger)
	if err != nil {
		return l1.StartupConfig{}, "", "", err
	}
	configDir = filepath.Dir(path)
	if root, rootErr := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root); rootErr == nil {
		startup, err = loadDaemonStartupConfigWithOverrides(ctx, path, source, traceID, root, logger)
		if err != nil {
			return l1.StartupConfig{}, "", "", err
		}
	}
	return startup, configDir, path, nil
}

func daemonHostReason(err error) string {
	switch {
	case errors.Is(err, daemonhost.ErrUnsupportedProfile):
		return daemonhost.ErrUnsupportedProfile.Error()
	case errors.Is(err, daemonhost.ErrAlreadyRunning):
		return daemonhost.ErrAlreadyRunning.Error()
	case errors.Is(err, daemonhost.ErrEndpointPathTooLong):
		return daemonhost.ErrEndpointPathTooLong.Error()
	case errors.Is(err, daemonhost.ErrEndpointUnsafe):
		return daemonhost.ErrEndpointUnsafe.Error()
	case errors.Is(err, daemonhost.ErrSpawnFailed):
		return daemonhost.ErrSpawnFailed.Error()
	default:
		return daemonhost.ErrRuntimeDirUnsafe.Error()
	}
}

func slogLevelOf(level leaf.LogLevel) slog.Level {
	switch level {
	case leaf.LogLevelDebug:
		return slog.LevelDebug
	case leaf.LogLevelInfo:
		return slog.LevelInfo
	case leaf.LogLevelWarn:
		return slog.LevelWarn
	case leaf.LogLevelError:
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func newUUIDv4() (string, error) {
	var raw [uuidByteCount]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	raw[uuidVersionIndex] = (raw[uuidVersionIndex] & uuidVersionMask) | uuidVersionFour
	raw[uuidVariantIndex] = (raw[uuidVariantIndex] & uuidVariantMask) | uuidVariantRFC4122
	return fmt.Sprintf(
		"%08x-%04x-%04x-%04x-%012x",
		raw[0:uuidSeg1End], raw[uuidSeg1End:uuidSeg2End],
		raw[uuidSeg2End:uuidSeg3End], raw[uuidSeg3End:uuidSeg4End], raw[uuidSeg4End:uuidByteCount],
	), nil
}
