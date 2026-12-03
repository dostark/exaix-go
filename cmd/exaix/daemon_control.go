package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	daemonStatusWord        = "status"
	daemonStatusSyntax      = "exaix exactl daemon status [--config <path>] [-o <text|json>]"
	daemonControlErrPrefix  = "daemon control error: "
	exitDaemonUnavailable   = 5
	absentStatusPlaceholder = "-"
)

type daemonControlOptions struct {
	configPath string
	output     string
}

func daemonStatusWords() []string { return []string{exactlWord, daemonWord, daemonStatusWord} }

func isDaemonStatus(args []string) bool {
	words := daemonStatusWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parseDaemonControlOptions(args []string) (daemonControlOptions, bool) {
	var opts daemonControlOptions
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		switch option {
		case configPathFlag:
			if !setLogValue(&opts.configPath, value) {
				return daemonControlOptions{}, false
			}
		case configOutputShort, configOutputLong:
			if (value != configText && value != configJSON) || !setLogValue(&opts.output, value) {
				return daemonControlOptions{}, false
			}
		default:
			return daemonControlOptions{}, false
		}
		args = rest
	}
	return opts, true
}

func runDaemonStatus(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseDaemonControlOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+daemonStatusSyntax, exitUsage)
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
	return executeDaemonStatus(ctx, root, startup.Config.Paths.Runtime, opts.output, stdout, stderr)
}

func executeDaemonStatus(
	ctx context.Context, root, runtimeDir, format string, stdout, stderr io.Writer,
) int {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, runtimeDir)
	if err != nil {
		if errors.Is(err, daemonhost.ErrNotRunning) {
			return writeDaemonStatus(stdout, format, daemon.StatusSnapshot{Status: daemon.WireStatusStopped})
		}
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer func() { _ = rtDir.Close() }()

	client, err := rtDir.Dial(ctx)
	if err != nil {
		if errors.Is(err, daemonhost.ErrNotRunning) {
			return writeDaemonStatus(stdout, format, daemon.StatusSnapshot{Status: daemon.WireStatusStopped})
		}
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Status(ctx)
	if err != nil {
		if errors.Is(err, daemonhost.ErrControlUnavailable) {
			msg := daemonControlErrPrefix + daemonhost.ErrControlUnavailable.Error()
			return writeLine(stderr, msg, exitDaemonUnavailable)
		}
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	if !resp.OK || resp.Status == nil {
		reason := resp.Reason
		if reason == "" {
			reason = daemonhost.ErrControlUnavailable.Error()
		}
		return writeLine(stderr, daemonControlErrPrefix+reason, exitFailure)
	}
	return writeDaemonStatus(stdout, format, *resp.Status)
}

func writeDaemonStatus(out io.Writer, format string, snap daemon.StatusSnapshot) int {
	if format == configJSON {
		return writeConfigJSON(out, snap)
	}
	lines := []string{
		"Status: " + statusLabel(snap.Status),
		"PID: " + formatOptionalInt(snap.PID),
		"Uptime: " + formatOptionalUptime(snap.Uptime),
		"Instance: " + formatOptionalString(snap.InstanceID),
		"Config: " + formatOptionalString(snap.ConfigGeneration),
		"Profile: " + formatOptionalString(snap.Profile),
		"Capabilities: " + formatCapabilities(snap.Capabilities),
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return exitFailure
		}
	}
	return exitOK
}

func statusLabel(wire string) string {
	switch wire {
	case daemon.WireStatusRunning:
		return "Running ✓"
	case daemon.WireStatusStarting:
		return "Starting"
	case daemon.WireStatusStopping:
		return "Stopping"
	default:
		return "Stopped ✗"
	}
}

func formatOptionalInt(v *int) string {
	if v == nil {
		return absentStatusPlaceholder
	}
	return strconv.Itoa(*v)
}

func formatOptionalUptime(v *int64) string {
	if v == nil {
		return absentStatusPlaceholder
	}
	return strconv.FormatInt(*v, 10) + "s"
}

func formatOptionalString(v *string) string {
	if v == nil || *v == "" {
		return absentStatusPlaceholder
	}
	return *v
}

func formatCapabilities(c *daemon.ProfileCapabilities) string {
	if c == nil {
		return absentStatusPlaceholder
	}
	return fmt.Sprintf(
		"edition=%s, control_auth=%s, journal=%s, worker_isolation=%s, portal_broker=%s, network_ingress=%s",
		c.Edition, c.ControlAuth, c.Journal, c.WorkerIsolation, c.PortalBroker, c.NetworkIngress,
	)
}
