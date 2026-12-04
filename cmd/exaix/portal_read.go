package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	portalReadSyntax = "exaix exactl portal read <alias> <rel-path> --grant <grant-id>" +
		" [--config <path>] [-o <text|json>]"
	portalErrorPrefix = "broker error: "
	portalGrantFlag   = "--grant"
)

type portalReadOptions struct {
	control daemonControlOptions
	request daemon.ControlRequest
}

func portalReadWords() []string { return []string{exactlWord, "portal", "read"} }

func isPortalRead(args []string) bool {
	words := portalReadWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parsePortalReadOptions(args []string) (portalReadOptions, bool) {
	const positionalCount = 2
	if len(args) < positionalCount || args[0] == "" || strings.HasPrefix(args[0], "-") ||
		!daemon.ValidPortalReadPath(args[1]) {
		return portalReadOptions{}, false
	}
	opts := portalReadOptions{
		request: daemon.ControlRequest{Op: daemon.ControlOpPortalRead, Portal: args[0], Path: args[1]},
	}
	args = args[positionalCount:]
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return portalReadOptions{}, false
		}
		args = rest
	}
	return opts, opts.request.GrantID != ""
}

func (o *portalReadOptions) set(option, value string) bool {
	switch option {
	case portalGrantFlag:
		return setLogValue(&o.request.GrantID, value)
	case configPathFlag, configOutputShort, configOutputLong:
		return o.control.set(option, value)
	default:
		return false
	}
}

func runPortalRead(args []string, stderr io.Writer) int {
	opts, valid := parsePortalReadOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+portalReadSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()

	startup, configDir, err := loadDaemonStartupConfig(ctx, opts.control.configPath, rand.Text(), nil)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	return executePortalRead(ctx, root, startup.Config.Paths.Runtime, opts.request, stderr)
}

func executePortalRead(ctx context.Context, root, runtimeDir string, req daemon.ControlRequest, stderr io.Writer) int {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, runtimeDir)
	if err != nil {
		return writePortalTransportError(stderr, err)
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if err != nil {
		return writePortalTransportError(stderr, err)
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Portal(ctx, req)
	if err != nil {
		return writePortalTransportError(stderr, err)
	}
	if resp.OK || resp.Reason == "" {
		return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
	}
	switch resp.Reason {
	case daemon.ControlReasonBadRequest, daemon.ControlReasonUnregisteredAction, daemon.ControlReasonUnauthorized,
		daemon.ControlReasonBusy, daemon.ControlReasonNotReady, daemon.ControlReasonStopping:
		return writeLine(stderr, daemonControlErrPrefix+resp.Reason, exitFailure)
	default:
		return writeLine(stderr, portalErrorPrefix+resp.Reason, exitFailure)
	}
}

func writePortalTransportError(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, daemonhost.ErrNotRunning):
		return writeLine(stderr, daemonControlErrPrefix+daemonhost.ErrNotRunning.Error(), exitFailure)
	case errors.Is(err, daemonhost.ErrControlUnavailable), errors.Is(err, context.DeadlineExceeded):
		return writeLine(stderr, daemonControlErrPrefix+daemonhost.ErrControlUnavailable.Error(), exitDaemonUnavailable)
	default:
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
}
