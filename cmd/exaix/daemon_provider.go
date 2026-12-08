package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
)

const (
	jitterEntropyBytes = 8
	jitterMantissaBits = 53
	jitterUnusedBits   = 11
)

func openDaemonProvider(
	startup l1.StartupConfig, ownerUID uint32, journal daemon.Journal, logger *slog.Logger, clock func() time.Time,
) (daemon.ProviderBroker, error) {
	boot := platform.SnapshotBootEnvironment(append([]string{
		credential.EnvCompatTestAPIKey,
		credential.EnvOpenAIAPIKey,
		credential.EnvDeepSeekAPIKey,
		credential.EnvDBusSessionBusAddress,
	}, l0.SelectionEnvKeys()...)...)
	selection, err := l0.ResolveProviderSelection(startup.Config.AI, l0.NewSelectionEnv(boot.Lookup))
	if err != nil {
		return nil, err
	}
	if selection.Provider == leaf.ProviderMock && selection.Source == l0.SelectionSourceEnv {
		return openMockProvider(selection, journal, logger, clock)
	}
	credentials := credential.NewProfileResolver(
		credential.NewEnvSource(boot),
		credential.NewKeychainSource(boot, ownerUID),
	)
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credentials,
		Logger:      logger,
	})
	if err != nil {
		return nil, err
	}
	return daemon.NewProviderBroker(daemon.ProviderConfig{
		Config:           startup.Config,
		ConfigGeneration: startup.Generation,
		Sender:           sender,
		Journal:          journal,
		Clock:            clock,
		Wait:             waitProviderBackoff,
		Jitter:           sampleProviderJitter,
		NewID:            newUUIDv4,
		Logger:           logger,
	})
}

// openMockProvider opens the mock route. It opens no credential source and no sender.
func openMockProvider(
	selection l0.ProviderSelection, journal daemon.Journal, logger *slog.Logger, clock func() time.Time,
) (daemon.ProviderBroker, error) {
	mock, err := l0.NewMockProvider(selection.Mock, nil, l0.DefaultMockResponses())
	if err != nil {
		return nil, err
	}
	return daemon.NewMockProviderBroker(daemon.MockProviderConfig{
		Selection: selection,
		Mock:      mock,
		Journal:   journal,
		Clock:     clock,
		NewID:     newUUIDv4,
		Logger:    logger,
	})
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
