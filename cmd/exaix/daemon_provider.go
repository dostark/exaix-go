package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/tokenizer"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	recordProviderSelection  = "provider.selection"
	recordMockFixturesLoaded = "mock.fixtures.loaded"
	fieldSelectionProvider   = "provider"
	fieldSelectionModel      = "model"
	fieldSelectionSource     = "source"
	fieldSelectionFellBack   = "fell_back"
	fieldFixtureCount        = "count"
	fieldFixtureDirDigest    = "dir_digest"
	jitterEntropyBytes       = 8
	jitterMantissaBits       = 53
	jitterUnusedBits         = 11
)

const (
	// The provider.credential.environment record warns that a remote provider key came from the environment.
	recordProviderCredentialEnvironment = "provider.credential.environment"
	fieldCredentialVariables            = "variables"
)

// daemonProvider is the opened provider route and the selection that chose it.
type daemonProvider struct {
	broker    daemon.ProviderBroker
	selection l0.ProviderSelection
}

// remoteEgress reports a remote selection with a qualified egress configuration. The mock opens no egress.
func (p daemonProvider) remoteEgress(cfg schemas.Config) bool {
	return p.selection.Provider != leaf.ProviderMock &&
		daemon.ProviderEgressConfigured(daemon.SelectedProviderConfig(cfg, p.selection))
}

// providerJournal is the journal that records provider calls and reads their paid ledger.
type providerJournal interface {
	daemon.Journal
	daemon.UsageReader
}

func openDaemonProvider(
	startup l1.StartupConfig, root string, ownerUID uint32, journal providerJournal, logger *slog.Logger,
	clock func() time.Time,
) (daemonProvider, error) {
	return openDaemonProviderWithEgress(startup, root, ownerUID, journal, logger, clock, egress.SenderOptions{})
}

func openDaemonProviderWithEgress(
	startup l1.StartupConfig, root string, ownerUID uint32, journal providerJournal, logger *slog.Logger,
	clock func() time.Time, senderOpts egress.SenderOptions,
) (daemonProvider, error) {
	return openDaemonProviderWithSource(
		startup, root, ownerUID, journal, logger, clock, nil, senderOpts,
	)
}

//nolint:revive // The explicit source dependency keeps the production provider wiring readable.
func openDaemonProviderWithSource(
	startup l1.StartupConfig, root string, ownerUID uint32, journal providerJournal, logger *slog.Logger,
	clock func() time.Time, source daemon.PlanningConfigSource, senderOpts egress.SenderOptions,
) (daemonProvider, error) {
	boot := platform.SnapshotBootEnvironment(append([]string{
		credential.EnvCompatTestAPIKey,
		credential.EnvOpenAIAPIKey,
		credential.EnvDeepSeekAPIKey,
		credential.EnvDBusSessionBusAddress,
	}, l0.SelectionEnvKeys()...)...)
	selection, err := l0.ResolveProviderSelection(startup.Config.AI, l0.NewSelectionEnv(boot.Lookup))
	if err != nil {
		return daemonProvider{}, err
	}
	cfg := daemon.ProviderConfig{
		Config:           startup.Config,
		ConfigGeneration: startup.Generation,
		Journal:          journal,
		Clock:            clock,
		Wait:             waitProviderBackoff,
		Jitter:           sampleProviderJitter,
		NewID:            newUUIDv4,
		Logger:           logger,
		Tokenizer:        tokenizer.NewO200k(),
		Usage:            journal,
	}
	if source != nil {
		cfg.CurrentGeneration = func() string { return source.Current().Generation }
	}
	var mock *l0.MockProvider
	if selection.Provider == leaf.ProviderMock {
		selection, mock, err = openMockProvider(selection, root, logger)
	} else {
		warnEnvironmentCredentials(boot, logger)
		senderOpts.Credentials = credential.NewProfileResolver(
			credential.NewEnvSource(boot),
			credential.NewKeychainSource(boot, ownerUID),
		)
		senderOpts.Logger = logger
		cfg.Sender, err = egress.NewSender(senderOpts)
	}
	if err != nil {
		return daemonProvider{}, err
	}
	level := slog.LevelInfo
	if selection.FellBack {
		level = slog.LevelWarn
	}
	logger.Log(context.Background(), level,
		recordProviderSelection,
		fieldSelectionProvider, string(selection.Provider),
		fieldSelectionModel, selection.Model,
		fieldSelectionSource, selection.Source,
		fieldSelectionFellBack, selection.FellBack,
	)
	broker, err := daemon.NewSelectedProviderBroker(selection, mock, cfg)
	if err != nil {
		return daemonProvider{}, err
	}
	return daemonProvider{broker: broker, selection: selection}, nil
}

// warnEnvironmentCredentials logs the names of remote provider keys that are set in the boot environment.
// Such a value stays readable in /proc/<pid>/environ for the daemon lifetime. The record never holds the value.
func warnEnvironmentCredentials(boot platform.BootEnvironment, logger *slog.Logger) {
	var names []string
	for _, name := range []string{credential.EnvDeepSeekAPIKey, credential.EnvOpenAIAPIKey} {
		if value, found := boot.Lookup(name); found && value != "" {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		logger.Warn(recordProviderCredentialEnvironment, fieldCredentialVariables, names)
	}
}

// openMockProvider loads the recorded fixtures and builds the mock. It opens no credential source and no sender.
// A recorded selection with no fixtures falls back to the selection without a fixture directory.
func openMockProvider(
	selection l0.ProviderSelection, root string, logger *slog.Logger,
) (l0.ProviderSelection, *l0.MockProvider, error) {
	var fixtures []l0.MockFixture
	if selection.EffectiveMockStrategy() == leaf.MockStrategyRecorded {
		loaded, err := platform.LoadMockFixtures(
			context.Background(), root, selection.Mock.FixturesDir, platform.DefaultMockFixtureLimits(),
		)
		if err != nil {
			return selection, nil, err
		}
		digest := sha256.Sum256([]byte(selection.Mock.FixturesDir))
		logger.Info(
			recordMockFixturesLoaded,
			fieldFixtureCount, len(loaded),
			fieldFixtureDirDigest, hex.EncodeToString(digest[:]),
		)
		if len(loaded) == 0 {
			selection = selection.WithoutFixtures()
		}
		fixtures = loaded
	}
	settings := selection.Mock
	settings.Strategy = selection.EffectiveMockStrategy()
	mock, err := l0.NewMockProvider(settings, fixtures, l0.DefaultMockResponses())
	if err != nil {
		return selection, nil, err
	}
	return selection, mock, nil
}

func waitProviderBackoff(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func sampleProviderJitter() float64 {
	var raw [jitterEntropyBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return 0
	}
	mantissa := binary.BigEndian.Uint64(raw[:]) >> jitterUnusedBits
	return float64(mantissa) / float64(uint64(1)<<jitterMantissaBits)
}
