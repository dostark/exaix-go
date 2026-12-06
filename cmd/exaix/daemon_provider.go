package main

import (
	"log/slog"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
)

func openDaemonProvider(
	startup l1.StartupConfig, journal daemon.Journal, logger *slog.Logger, clock func() time.Time,
) (daemon.ProviderBroker, error) {
	boot := platform.SnapshotBootEnvironment(
		credential.EnvCompatTestAPIKey, credential.EnvOpenAIAPIKey, credential.EnvDeepSeekAPIKey,
	)
	credentials := credential.NewResolver(credential.NewEnvSource(boot))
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
		NewID:            newUUIDv4,
		Logger:           logger,
	})
}
