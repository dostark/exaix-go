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
)

const (
	configReloadWord   = "reload"
	configReloadSyntax = "exactl config reload [--config <path>] [-o <text|json>]"
	configReloadStatus = "applied"
)

type configReloadOutput struct {
	Event      string `json:"event"`
	Status     string `json:"status"`
	Generation string `json:"generation,omitempty"`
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
