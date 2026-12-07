package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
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
	boot := platform.SnapshotBootEnvironment(
		credential.EnvCompatTestAPIKey,
		credential.EnvOpenAIAPIKey,
		credential.EnvDeepSeekAPIKey,
		credential.EnvDBusSessionBusAddress,
	)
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
