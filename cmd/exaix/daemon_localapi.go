package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/ingress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/platform/localapi"
	"github.com/dostark/exaix-go/internal/schemas"
)

var errDaemonLocalAPIMisconfigured = errors.New("localapi_misconfigured")

// openDaemonLocalAPI builds the inbound-only surface when [localapi] is
// enabled. Disabled stays off with no server. Enabled but misconfigured
// fails closed so the daemon refuses to start.
func openDaemonLocalAPI(
	cfg schemas.LocalAPIConfig, root string, auth localapi.Authenticator,
	admission ingress.AdmissionPort, logger *slog.Logger,
) (*localapi.Server, error) {
	if !cfg.Enabled {
		return nil, nil //nolint:nilnil // A disabled surface is a valid absent result.
	}
	if auth == nil || admission == nil || logger == nil {
		return nil, fmt.Errorf("%w:missing_dependency", errDaemonLocalAPIMisconfigured)
	}
	resolved := cfg
	resolved.CertPath = resolveLocalAPIPath(root, cfg.CertPath)
	resolved.KeyPath = resolveLocalAPIPath(root, cfg.KeyPath)
	gateway, err := ingress.NewGateway(localapi.NewClientResolver(), admission, logger)
	if err != nil {
		return nil, fmt.Errorf("%w:gateway_unavailable", errDaemonLocalAPIMisconfigured)
	}
	return localapi.NewServer(resolved, auth, gateway, logger, time.Now)
}

// startDaemonLocalAPI opens the surface and binds its TLS listener on the
// daemon signal context.
func startDaemonLocalAPI(
	ctx context.Context, cfg schemas.LocalAPIConfig, root string,
	store *journalstore.Store, controller *daemon.RunController, logger *slog.Logger,
) (*localapi.Server, error) {
	if !cfg.Enabled {
		return nil, nil //nolint:nilnil // A disabled surface is a valid absent result.
	}
	if store == nil {
		return nil, fmt.Errorf("%w:missing_dependency", errDaemonLocalAPIMisconfigured)
	}
	admission, err := phoneBridgeAdmission(controller)
	if err != nil {
		return nil, fmt.Errorf("%w:controller_unavailable", errDaemonLocalAPIMisconfigured)
	}
	server, err := openDaemonLocalAPI(cfg, root, store, admission, logger)
	if err != nil {
		return nil, err
	}
	if server == nil {
		return nil, nil //nolint:nilnil // A disabled surface is a valid absent result.
	}
	if err := server.Start(ctx); err != nil {
		return nil, err
	}
	return server, nil
}

func resolveLocalAPIPath(root, path string) string {
	if path == "" || filepath.IsAbs(path) || root == "" {
		return path
	}
	return filepath.Join(root, path)
}
