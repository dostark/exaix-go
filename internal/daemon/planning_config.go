package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

// EventConfigReloadApplied records one accepted planning config reload.
const EventConfigReloadApplied = "config.reload.applied"

// EventConfigReloadFailed records one rejected planning config reload.
const EventConfigReloadFailed = "config.reload.failed"

const (
	configReloadTarget     = "config"
	configReloadRow        = 1
	configReloadTraceError = "config_reload_trace_unavailable"
	configReloadRowError   = "config_reload_row_unavailable"
	configReloadAuditError = "config_reload_audit_unavailable"
)

// PlanningConfigSnapshot is one accepted planning configuration and its generation.
type PlanningConfigSnapshot struct {
	Config     schemas.Config
	Generation string
}

// PlanningConfigSource supplies the current planning snapshot.
type PlanningConfigSource interface {
	Current() PlanningConfigSnapshot
}

type staticPlanningConfig struct {
	snapshot PlanningConfigSnapshot
}

// NewStaticPlanningConfig wraps one startup snapshot as a planning configuration source.
func NewStaticPlanningConfig(initial l1.StartupConfig) PlanningConfigSource {
	return staticPlanningConfig{
		snapshot: PlanningConfigSnapshot{Config: initial.Config, Generation: initial.Generation},
	}
}

func (s staticPlanningConfig) Current() PlanningConfigSnapshot { return s.snapshot }

// ReloadablePlanningConfig keeps the last good planning snapshot and reloads it through a loader.
type ReloadablePlanningConfig struct {
	mu            sync.Mutex
	snapshot      PlanningConfigSnapshot
	restartConfig schemas.Config
	reload        func() (l1.StartupConfig, error)
	journal       Journal
	clock         func() time.Time
	newID         func() (string, error)
	logger        *slog.Logger
	reloadMu      sync.Mutex
}

// NewReloadablePlanningConfig builds one planning config source whose loader returns a decodable startup config.
func NewReloadablePlanningConfig(
	initial l1.StartupConfig,
	reload func() (l1.StartupConfig, error),
	journal Journal,
	clock func() time.Time,
	newID func() (string, error),
	logger *slog.Logger,
) *ReloadablePlanningConfig {
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &ReloadablePlanningConfig{
		snapshot:      PlanningConfigSnapshot{Config: initial.Config, Generation: initial.Generation},
		restartConfig: cloneProviderConfigSnapshot(initial.Config),
		reload:        reload,
		journal:       journal,
		clock:         clock,
		newID:         newID,
		logger:        logger,
	}
}

// Current returns the last accepted planning snapshot.
func (c *ReloadablePlanningConfig) Current() PlanningConfigSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshot
}

type configReloadAppliedPayload struct {
	PreviousGeneration string `json:"previous_generation"`
	Generation         string `json:"generation"`
}

type configReloadFailedPayload struct {
	Reason     string `json:"reason"`
	Generation string `json:"generation"`
}

// Reload replaces the snapshot only after the loader returns a decodable config.
// A rejected reload keeps the last good snapshot and journals config.reload.failed.
func (c *ReloadablePlanningConfig) Reload(ctx context.Context) error {
	c.reloadMu.Lock()
	defer c.reloadMu.Unlock()
	if c.reload == nil {
		return errors.New("config_reload_loader_unavailable")
	}
	next, err := c.reload()
	if err != nil {
		c.recordReload(ctx, EventConfigReloadFailed, configReloadFailedPayload{
			Reason: l1.ConfigFailureCategory(err), Generation: c.Current().Generation,
		})
		return err
	}
	c.mu.Lock()
	previous := c.snapshot.Generation
	c.snapshot = PlanningConfigSnapshot{
		Config: pinRestartOnlyConfig(c.restartConfig, next.Config), Generation: next.Generation,
	}
	c.mu.Unlock()
	c.recordReload(ctx, EventConfigReloadApplied, configReloadAppliedPayload{
		PreviousGeneration: previous, Generation: next.Generation,
	})
	return nil
}

// pinRestartOnlyConfig keeps [security.egress], [system] allow_net and [ai] from the startup
// config; a reload applies only the reloadable planning settings until the next daemon restart.
func pinRestartOnlyConfig(restart, next schemas.Config) schemas.Config {
	pinned := cloneProviderConfigSnapshot(restart)
	next.System.AllowNet = pinned.System.AllowNet
	next.System.HasAllowNet = pinned.System.HasAllowNet
	next.Security.Egress = pinned.Security.Egress
	next.AI = pinned.AI
	return next
}

func (c *ReloadablePlanningConfig) recordReload(ctx context.Context, action string, payload any) {
	if c.journal == nil || c.newID == nil {
		return
	}
	traceID, err := c.newID()
	if err != nil || traceID == "" {
		c.logger.Error(EventConfigReloadFailed, fieldReason, configReloadTraceError)
		return
	}
	rowID, err := c.newID()
	if err != nil || rowID == "" {
		c.logger.Error(EventConfigReloadFailed, fieldReason, configReloadRowError)
		return
	}
	body, err := json.Marshal(payload)
	if err != nil {
		c.logger.Error(EventConfigReloadFailed, fieldReason, configReloadAuditError)
		return
	}
	target := configReloadTarget
	timestamp := time.Time{}
	if c.clock != nil {
		timestamp = c.clock().UTC()
	}
	ack, err := c.journal.AppendInputs(ctx, []l1.JournalInput{{
		ID: rowID, TraceID: traceID, Actor: daemonActor, ActionType: action,
		Target: &target, Payload: body, Timestamp: timestamp,
	}})
	if err != nil || !validJournalAck(ack, configReloadRow) {
		c.logger.Error(EventConfigReloadFailed, fieldReason, configReloadAuditError)
	}
}
