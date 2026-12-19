package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/configstore"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	configReloadWord           = "reload"
	configReloadSyntax         = "exactl config reload [--config <path>] [-o <text|json>]"
	configReloadStatus         = "applied"
	configIntegrityVerified    = "config.integrity_verified"
	configIntegrityMismatch    = "config.integrity_mismatch"
	configIntegrityTarget      = "_checksum"
	configIntegrityJournalFail = "config.integrity.journal_failed"
	configIntegrityVerifyFail  = "config.integrity.verify_failed"
	configIntegrityReason      = "journal_append_failed"
	configLogReasonField       = "reason"
)

type configReloadOutput struct {
	Event      string `json:"event"`
	Status     string `json:"status"`
	Generation string `json:"generation,omitempty"`
}

type configIntegrityPayload struct {
	Checksum string `json:"checksum,omitempty"`
	Stored   string `json:"stored,omitempty"`
	Computed string `json:"computed,omitempty"`
}

func configReloadWords() []string { return []string{configWord, configReloadWord} }

func isConfigReload(args []string) bool {
	words := configReloadWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func loadDaemonStartupConfigAtPath(
	ctx context.Context, path string, source l1.ConfigSourceCategory,
	traceID string, logger *slog.Logger,
) (l1.StartupConfig, error) {
	configDir := filepath.Dir(path)
	reader, err := platform.OpenConfigFileSource(configDir)
	if err != nil {
		return l1.StartupConfig{}, err
	}
	defer func() { _ = reader.Close() }()
	return l1.ActivateStartupConfig(
		ctx, reader, filepath.Base(path), source, traceID, l1.SlogConfigLifecycle{Logger: logger},
	)
}

func openReloadablePlanningConfig(
	startup l1.StartupConfig, configPath, root string, store daemon.Journal, logger *slog.Logger,
) *daemon.ReloadablePlanningConfig {
	return daemon.NewReloadablePlanningConfig(
		startup,
		func() (l1.StartupConfig, error) {
			reloadCtx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
			defer cancel()
			traceID, traceErr := newUUIDv4()
			if traceErr != nil {
				return l1.StartupConfig{}, traceErr
			}
			loaded, loadErr := loadDaemonStartupConfigWithOverrides(
				reloadCtx, configPath, startup.Source, traceID, root, logger,
			)
			if loadErr != nil {
				return l1.StartupConfig{}, loadErr
			}
			verifyAndJournalConfigIntegrity(reloadCtx, root, store, logger)
			return loaded, nil
		},
		store, time.Now, newUUIDv4, logger,
	)
}

// readConfigOverrides returns the effective config.db overrides, or none when the store is absent.
// Unset rows are skipped, and only a missing store is treated as no overrides.
func readConfigOverrides(ctx context.Context, root string) ([]l1.ConfigOverride, error) {
	store, err := configstore.OpenRead(ctx, root)
	if err != nil {
		if configStoreAbsent(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = store.Close() }()
	rows, err := store.Overrides(ctx)
	if err != nil {
		return nil, err
	}
	overrides := make([]l1.ConfigOverride, 0, len(rows))
	for _, row := range rows {
		if row.Value == nil {
			continue
		}
		overrides = append(overrides, l1.ConfigOverride{Key: row.Key, Value: row.Value})
	}
	return overrides, nil
}

func configStoreAbsent(err error) bool {
	return configstore.KindOf(err) == configstore.NotFound
}

// verifyAndJournalConfigIntegrity seeds the checksum baseline and journals the integrity result.
func verifyAndJournalConfigIntegrity(ctx context.Context, root string, journal daemon.Journal, logger *slog.Logger) {
	result, ok := verifyAndSeedConfigIntegrity(ctx, root, logger)
	if !ok || journal == nil {
		return
	}
	action := configIntegrityVerified
	payload := configIntegrityPayload{Checksum: result.Computed}
	if !result.OK {
		action = configIntegrityMismatch
		stored := ""
		if result.Stored != nil {
			stored = *result.Stored
		}
		payload = configIntegrityPayload{Stored: stored, Computed: result.Computed}
		if logger != nil {
			logger.Warn(configIntegrityMismatch, "target", configIntegrityTarget)
		}
	}
	if journalErr := appendIntegrityJournal(ctx, journal, action, payload); journalErr != nil && logger != nil {
		logger.Error(configIntegrityJournalFail, configLogReasonField, configIntegrityReason)
	}
}

func verifyAndSeedConfigIntegrity(
	ctx context.Context, root string, logger *slog.Logger,
) (configstore.IntegrityResult, bool) {
	reader, err := configstore.OpenRead(ctx, root)
	if err != nil {
		if !configStoreAbsent(err) && logger != nil {
			logger.Warn(configIntegrityVerifyFail, configLogReasonField, string(configstore.KindOf(err)))
		}
		return configstore.IntegrityResult{}, false
	}
	_ = reader.Close()
	writer, err := configstore.OpenWrite(ctx, root)
	if err != nil {
		if !configStoreAbsent(err) && logger != nil {
			logger.Warn(configIntegrityVerifyFail, configLogReasonField, string(configstore.KindOf(err)))
		}
		return configstore.IntegrityResult{}, false
	}
	defer func() { _ = writer.Close() }()
	result, err := writer.VerifyIntegrity(ctx)
	if err != nil {
		if logger != nil {
			logger.Warn(configIntegrityVerifyFail, configLogReasonField, string(configstore.KindOf(err)))
		}
		return configstore.IntegrityResult{}, false
	}
	return result, true
}

func appendIntegrityJournal(
	ctx context.Context, journal daemon.Journal, action string, event configIntegrityPayload,
) error {
	id, err := newUUIDv4()
	if err != nil {
		return err
	}
	trace, err := newUUIDv4()
	if err != nil {
		return err
	}
	payload, err := l1.MarshalJournalPayload(event)
	if err != nil {
		return err
	}
	target := configIntegrityTarget
	_, err = journal.AppendInputs(ctx, []l1.JournalInput{{
		ID: id, TraceID: trace, Actor: configJournalActor, ActionType: action,
		Target: &target, Payload: payload, CostUSD: schemas.Absent[float64](), Timestamp: time.Now().UTC(),
	}})
	return err
}

// loadDaemonStartupConfigWithOverrides loads the startup file and overlays the config.db overrides.
func loadDaemonStartupConfigWithOverrides(
	ctx context.Context, path string, source l1.ConfigSourceCategory, traceID, root string, logger *slog.Logger,
) (l1.StartupConfig, error) {
	overrides, err := readConfigOverrides(ctx, root)
	if err != nil {
		return l1.StartupConfig{}, err
	}
	configDir := filepath.Dir(path)
	reader, err := platform.OpenConfigFileSource(configDir)
	if err != nil {
		return l1.StartupConfig{}, err
	}
	defer func() { _ = reader.Close() }()
	return l1.LoadStartupConfigWithOverrides(
		ctx, reader, filepath.Base(path), source, traceID, l1.SlogConfigLifecycle{Logger: logger},
		l1.NewAdminConfigRegistry(), overrides,
	)
}

func startConfigReloadSignals(
	ctx context.Context, source *daemon.ReloadablePlanningConfig, logger *slog.Logger,
) func() {
	return notifyConfigReloadSignals(ctx, func(signalCtx context.Context) {
		reloadCtx, cancel := context.WithTimeout(signalCtx, configCheckTimeout)
		defer cancel()
		if err := source.Reload(reloadCtx); err != nil {
			logger.Warn("config.reload.failed", "reason", l1.ConfigFailureCategory(err))
		}
	})
}

func runConfigReload(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseDaemonControlOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+configReloadSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, configDir, err := loadDaemonStartupConfig(ctx, opts.configPath, rand.Text(), nil)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, startup.Config.Paths.Runtime)
	if err != nil {
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if err != nil {
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.ConfigReload(ctx)
	if err != nil {
		return writeLine(stderr, daemonControlErrPrefix+reloadControlReason(err), exitFailure)
	}
	if !resp.OK {
		reason := resp.Reason
		if reason == "" {
			reason = daemonhost.ErrControlUnavailable.Error()
		}
		return writeLine(stderr, daemonControlErrPrefix+reason, exitFailure)
	}
	generation := ""
	if resp.Status != nil && resp.Status.ConfigGeneration != nil {
		generation = *resp.Status.ConfigGeneration
	}
	if opts.output == configJSON {
		return writeConfigJSON(stdout, configReloadOutput{
			Event: "config.reload.applied", Status: configReloadStatus, Generation: generation,
		})
	}
	return writeLine(stdout, "config.reload.applied "+generation, exitOK)
}

func reloadControlReason(err error) string {
	if errors.Is(err, daemonhost.ErrControlUnavailable) {
		return daemonhost.ErrControlUnavailable.Error()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err.Error()
	}
	return daemonHostReason(err)
}
