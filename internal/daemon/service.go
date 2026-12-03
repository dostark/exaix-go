package daemon

import (
	"context"
	"log/slog"
	"time"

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
	EventDaemonStarting = "daemon.starting"
	EventDaemonStopping = "daemon.stopping"
	EventDaemonStopped  = "daemon.stopped"
)

// Profile capability posture values for the Solo Linux daemon profile.
const (
	ProfileSoloLocalLinux = "solo-local-linux"
	EditionSolo           = "solo"
	ControlAuthPeerUID    = "so_peercred_uid"
	JournalAcknowledged   = "sqlite_acknowledged"
	ControlUnavailable    = "unavailable"
	ControlDisabled       = "disabled"
)

const (
	daemonActor         = "system"
	daemonTarget        = "exaix"
	recordDaemonState   = "daemon.state"
	recordDaemonProfile = "daemon.profile"
	recordAuditDegraded = "daemon.audit.degraded"
	fieldInstanceID     = "instance_id"
	fieldState          = "state"
	fieldProfile        = "profile"
	fieldEdition        = "edition"
	fieldControlAuth    = "control_auth"
	fieldJournal        = "journal"
	fieldWorkerIso      = "worker_isolation"
	fieldPortalBroker   = "portal_broker"
	fieldNetworkIngress = "network_ingress"
	fieldAction         = "action"
	fieldReason         = "reason"
	defaultDrainLimit   = 10 * time.Second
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
	}
}

// Startup configures one foreground daemon lifecycle run.
type Startup struct {
	InstanceID       string
	ConfigGeneration string
	ConfigSource     l1.ConfigSourceCategory
	Journal          Journal
	Logger           *slog.Logger
	Clock            func() time.Time
	NewID            func() (string, error)
	DrainLimit       time.Duration
}

type startingPayload struct {
	InstanceID       string              `json:"instance_id"`
	ConfigGeneration string              `json:"config_generation"`
	ConfigSource     string              `json:"config_source"`
	Profile          string              `json:"profile"`
	Capabilities     ProfileCapabilities `json:"capabilities"`
}

type stopPayload struct {
	InstanceID       string `json:"instance_id"`
	ConfigGeneration string `json:"config_generation"`
	Reason           string `json:"reason"`
}

// Run executes the foreground daemon lifecycle until ctx is canceled.
func Run(ctx context.Context, startup Startup) (StopReason, error) {
	logger := startup.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	caps := SoloLinuxCapabilities()
	if err := startJournal(ctx, startup, caps); err != nil {
		return StopReasonJournalFailed, err
	}
	logProfile(logger, startup.InstanceID, caps)
	logger.Info(recordDaemonState, fieldInstanceID, startup.InstanceID, fieldState, string(StateStarting))
	<-ctx.Done()
	logger.Info(recordDaemonState, fieldInstanceID, startup.InstanceID, fieldState, string(StateStopping))
	teardownJournal(ctx, startup, logger, StopReasonSignal)
	return StopReasonSignal, nil
}

func startJournal(ctx context.Context, startup Startup, caps ProfileCapabilities) error {
	if startup.Journal == nil {
		return nil
	}
	if err := startup.Journal.EnsureSchema(ctx); err != nil {
		return err
	}
	return appendLifecycleRow(ctx, startup, EventDaemonStarting, startingPayload{
		InstanceID:       startup.InstanceID,
		ConfigGeneration: startup.ConfigGeneration,
		ConfigSource:     string(startup.ConfigSource),
		Profile:          ProfileSoloLocalLinux,
		Capabilities:     caps,
	})
}

func teardownJournal(ctx context.Context, startup Startup, logger *slog.Logger, reason StopReason) {
	if startup.Journal == nil {
		return
	}
	limit := startup.DrainLimit
	if limit <= 0 {
		limit = defaultDrainLimit
	}
	teardownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	payload := stopPayload{
		InstanceID:       startup.InstanceID,
		ConfigGeneration: startup.ConfigGeneration,
		Reason:           string(reason),
	}
	for _, action := range []string{EventDaemonStopping, EventDaemonStopped} {
		if err := appendLifecycleRow(teardownCtx, startup, action, payload); err != nil {
			logger.Error(
				recordAuditDegraded,
				fieldInstanceID, startup.InstanceID,
				fieldAction, action,
				fieldReason, err.Error(),
			)
		}
	}
}

func appendLifecycleRow(ctx context.Context, startup Startup, action string, body any) error {
	rowID, err := startup.NewID()
	if err != nil {
		return err
	}
	payload, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return err
	}
	target := daemonTarget
	_, err = startup.Journal.AppendInputs(ctx, []l1.JournalInput{{
		ID:         rowID,
		TraceID:    startup.InstanceID,
		Actor:      daemonActor,
		ActionType: action,
		Target:     &target,
		Payload:    payload,
		Timestamp:  startup.Clock().UTC(),
	}})
	return err
}

func logProfile(logger *slog.Logger, instanceID string, caps ProfileCapabilities) {
	logger.Info(
		recordDaemonProfile,
		fieldInstanceID, instanceID,
		fieldProfile, ProfileSoloLocalLinux,
		fieldEdition, caps.Edition,
		fieldControlAuth, caps.ControlAuth,
		fieldJournal, caps.Journal,
		fieldWorkerIso, caps.WorkerIsolation,
		fieldPortalBroker, caps.PortalBroker,
		fieldNetworkIngress, caps.NetworkIngress,
	)
}
