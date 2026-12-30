package daemon

import (
	"context"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
)

type fileDetectedPayload struct {
	InstanceID string `json:"instance_id"`
	Size       int64  `json:"size"`
}

// requestSkippedPayload names why a detected request file was not admitted.
type requestSkippedPayload struct {
	Reason string `json:"reason"`
}

type startingPayload struct {
	InstanceID       string              `json:"instance_id"`
	ConfigGeneration string              `json:"config_generation"`
	ConfigSource     string              `json:"config_source"`
	Profile          string              `json:"profile"`
	Capabilities     ProfileCapabilities `json:"capabilities"`
}

type readyPayload struct {
	InstanceID       string `json:"instance_id"`
	ConfigGeneration string `json:"config_generation"`
}

type startFailedPayload struct {
	InstanceID       string `json:"instance_id"`
	ConfigGeneration string `json:"config_generation"`
	Reason           string `json:"reason"`
}

type stopPayload struct {
	InstanceID       string `json:"instance_id"`
	ConfigGeneration string `json:"config_generation"`
	Reason           string `json:"reason"`
	Op               string `json:"op,omitempty"`
	AuthnMethod      string `json:"authn_method,omitempty"`
}

type controlRefusedPayload struct {
	InstanceID string `json:"instance_id"`
	Op         string `json:"op"`
	Reason     string `json:"reason"`
	Outcome    string `json:"outcome"`
}

func (s *service) setState(next State) {
	s.mu.Lock()
	s.state = next
	s.mu.Unlock()
}

// HandleControl processes one authenticated or refused local control request.
func (s *service) HandleControl(ctx context.Context, req ControlRequest) ControlResponse {
	switch req.Op {
	case ControlOpUnauthorized:
		s.recordRefusal(ctx, ControlOpUnauthorized, ControlReasonUnauthorized, s.startup.InstanceID)
		return ControlResponse{Version: ControlProtocolVersion, OK: false, Reason: ControlReasonUnauthorized}
	case ControlOpStatus:
		snap := s.snapshot()
		return ControlResponse{Version: ControlProtocolVersion, OK: true, Status: &snap}
	case ControlOpStop:
		return s.handleStop(ctx, req.InstanceID)
	case ControlOpConfigReload:
		if refusal, refused := s.lifecycleRefusal(ctx, req.Op); refused {
			return refusal
		}
		return s.handleConfigReload(ctx)
	case ControlOpPortalRead, ControlOpPortalActivate, ControlOpPortalDeactivate,
		ControlOpPortalGrantIssue, ControlOpPortalGrantRevoke, ControlOpPortalGrantAck:
		if refusal, refused := s.portalStateRefusal(ctx, req.Op); refused {
			return refusal
		}
		return s.handlePortal(ctx, req)
	case ControlOpRequestSubmit, ControlOpRequestClarify, ControlOpPlanShow, ControlOpPlanApprove,
		ControlOpPlanReject, ControlOpPlanRevise, ControlOpDependencyApprove, ControlOpRunReverify:
		return s.handleReadyOp(ctx, req)
	case ControlOpAttemptRun:
		return s.handleAttemptRun(ctx, req)
	default:
		return ControlResponse{Version: ControlProtocolVersion, OK: false, Reason: ControlReasonBadRequest}
	}
}

// handleReadyOp serves the request and plan operations, which need a ready daemon and their service.
func (s *service) handleReadyOp(ctx context.Context, req ControlRequest) ControlResponse {
	if refusal, refused := s.lifecycleRefusal(ctx, req.Op); refused {
		return refusal
	}
	if (IsPlanControlOp(req.Op) || req.Op == ControlOpRunReverify) && s.recoveryPending() {
		return s.refusePortalState(ctx, req.Op, ControlReasonNotReady)
	}
	switch {
	case req.Op == ControlOpRequestSubmit && s.startup.RequestSubmit != nil:
		return s.startup.RequestSubmit(ctx, req)
	case req.Op == ControlOpRequestClarify && s.startup.RequestClarify != nil:
		return s.startup.RequestClarify(ctx, req)
	case IsPlanControlOp(req.Op) && s.startup.PlanControl != nil:
		return s.startup.PlanControl(ctx, req)
	case req.Op == ControlOpDependencyApprove && s.startup.DependencyControl != nil:
		return s.startup.DependencyControl(ctx, req)
	case req.Op == ControlOpRunReverify && s.startup.RunReverify != nil:
		return s.startup.RunReverify(ctx, req)
	default:
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonBadRequest}
	}
}

func (s *service) handleConfigReload(ctx context.Context) ControlResponse {
	if s.startup.PlanningConfig == nil {
		return ControlResponse{Version: ControlProtocolVersion, OK: false, Reason: ControlReasonBadRequest}
	}
	if err := s.startup.PlanningConfig.Reload(ctx); err != nil {
		return ControlResponse{
			Version: ControlProtocolVersion, OK: false, Reason: ControlReasonConfigReloadFailed,
		}
	}
	snap := s.snapshot()
	return ControlResponse{Version: ControlProtocolVersion, OK: true, Status: &snap}
}

func (s *service) handleStop(ctx context.Context, instanceID string) ControlResponse {
	if instanceID != s.startup.InstanceID {
		s.recordRefusal(ctx, ControlOpStop, ControlReasonStaleInstance, s.startup.InstanceID)
		return ControlResponse{Version: ControlProtocolVersion, OK: false, Reason: ControlReasonStaleInstance}
	}
	s.mu.Lock()
	if s.state == StateStopping {
		s.mu.Unlock()
		return ControlResponse{Version: ControlProtocolVersion, OK: false, Reason: ControlReasonStopping}
	}
	s.state = StateStopping
	s.stopOnce.Do(func() { close(s.operatorStop) })
	snap := s.snapshotLocked()
	s.mu.Unlock()
	return ControlResponse{Version: ControlProtocolVersion, OK: true, Status: &snap}
}

func (s *service) recordRefusal(ctx context.Context, op, reason, traceID string) {
	s.logger.Warn(recordControlRefused, fieldInstanceID, s.startup.InstanceID, fieldReason, reason)
	if s.startup.Journal == nil {
		return
	}
	payload := controlRefusedPayload{
		InstanceID: s.startup.InstanceID,
		Op:         op,
		Reason:     reason,
		Outcome:    controlOutcomeDeny,
	}
	if err := appendDaemonRow(ctx, s.startup, EventControlRefused, daemonTarget, traceID, payload); err != nil {
		s.logger.Error(
			recordAuditDegraded,
			fieldInstanceID, s.startup.InstanceID,
			fieldAction, EventControlRefused,
			fieldReason, err.Error(),
		)
	}
}

func (s *service) snapshot() StatusSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *service) snapshotLocked() StatusSnapshot {
	wireStatus := wireStatusOf(s.state)
	uptime := max(int64(s.startup.Clock().UTC().Sub(s.startedAt)/time.Second), 0)
	pid := s.startup.PID
	instanceID := s.startup.InstanceID
	configGen := s.startup.ConfigGeneration
	if s.startup.PlanningConfig != nil {
		configGen = s.startup.PlanningConfig.Current().Generation
	}
	profile := ProfileSoloLocalLinux
	caps := s.caps
	if s.startup.Portal != nil {
		caps.GrantAlerts = s.startup.Portal.GrantAlerts()
	}
	if s.attempts != nil {
		caps.WorkerIsolation = s.attempts.WorkerIsolation()
	}
	return StatusSnapshot{
		Status:           wireStatus,
		PID:              &pid,
		Uptime:           &uptime,
		InstanceID:       &instanceID,
		ConfigGeneration: &configGen,
		Profile:          &profile,
		Capabilities:     &caps,
		Provider:         optionalStatusText(string(s.startup.ProviderSelection.Provider)),
		ProviderSource:   optionalStatusText(s.startup.ProviderSelection.Source),
	}
}

func optionalStatusText(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func (s *service) appendStopRow(ctx context.Context, action string, reason StopReason, includeAuthn bool) {
	if s.startup.Journal == nil {
		return
	}
	payload := stopPayload{
		InstanceID:       s.startup.InstanceID,
		ConfigGeneration: s.startup.ConfigGeneration,
		Reason:           string(reason),
	}
	if includeAuthn {
		payload.Op = ControlOpStop
		payload.AuthnMethod = ControlAuthPeerUID
	}
	if err := appendLifecycleRow(ctx, s.startup, action, payload); err != nil {
		s.logger.Error(
			recordAuditDegraded,
			fieldInstanceID, s.startup.InstanceID,
			fieldAction, action,
			fieldReason, err.Error(),
		)
	}
}

func wireStatusOf(state State) string {
	switch state {
	case StateReady:
		return WireStatusRunning
	case StateStarting:
		return WireStatusStarting
	case StateStopping:
		return WireStatusStopping
	default:
		return WireStatusStopped
	}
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
	return appendTargetedRow(ctx, startup, action, daemonTarget, body)
}

func appendTargetedRow(ctx context.Context, startup Startup, action, target string, body any) error {
	return appendDaemonRow(ctx, startup, action, target, startup.InstanceID, body)
}

func appendDaemonRow(ctx context.Context, startup Startup, action, target, traceID string, body any) error {
	_, err := appendDaemonRowAck(ctx, startup, action, target, traceID, body)
	return err
}

type journalRowSink struct {
	journal Journal
	newID   func() (string, error)
	clock   func() time.Time
}

func appendDaemonRowAck(
	ctx context.Context, startup Startup, action, target, traceID string, body any,
) (l1.JournalAck, error) {
	sink := journalRowSink{journal: startup.Journal, newID: startup.NewID, clock: startup.Clock}
	return sink.appendAck(ctx, action, target, traceID, body)
}

func (s journalRowSink) appendAck(
	ctx context.Context, action, target, traceID string, body any,
) (l1.JournalAck, error) {
	rowID, err := s.newID()
	if err != nil {
		return l1.JournalAck{}, err
	}
	payload, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return l1.JournalAck{}, err
	}
	return s.journal.AppendInputs(ctx, []l1.JournalInput{{
		ID:         rowID,
		TraceID:    traceID,
		Actor:      daemonActor,
		ActionType: action,
		Target:     &target,
		Payload:    payload,
		Timestamp:  s.clock().UTC(),
	}})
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
		fieldProviderEgress, caps.ProviderEgress,
		fieldGrantAlerts, caps.GrantAlerts,
		fieldJournalSigning, caps.JournalSigning,
	)
}
