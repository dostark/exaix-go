package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	daemonStatusWord        = "status"
	daemonStopWord          = "stop"
	daemonStatusSyntax      = "exactl daemon status [--config <path>] [-o <text|json>]"
	daemonStopSyntax        = "exactl daemon stop [--config <path>] [-o <text|json>]"
	daemonControlErrPrefix  = "daemon control error: "
	exitDaemonUnavailable   = 5
	exitDaemonStopTimeout   = 124
	daemonStopLimit         = 10 * time.Second
	absentStatusPlaceholder = "-"
	stopStatusStopped       = "stopped"
	stopStatusNotRunning    = "not_running"
)

type daemonStopOutput struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Status string `json:"status"`
}

type daemonControlOptions struct {
	configPath string
	output     string
}

func daemonStatusWords() []string { return []string{daemonWord, daemonStatusWord} }

func isDaemonStatus(args []string) bool {
	words := daemonStatusWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func daemonStopWords() []string { return []string{daemonWord, daemonStopWord} }

func isDaemonStop(args []string) bool {
	words := daemonStopWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

// runDaemonControl runs exactl daemon start, status or stop. It reports false for any other command.
func runDaemonControl(args []string, stdout, stderr io.Writer) (code int, handled bool) {
	switch {
	case isDaemonStart(args):
		return runDaemonStart(args[len(daemonStartWords()):], stdout, stderr), true
	case isDaemonStatus(args):
		return runDaemonStatus(args[len(daemonStatusWords()):], stdout, stderr), true
	case isDaemonStop(args):
		return runDaemonStop(args[len(daemonStopWords()):], stdout, stderr), true
	default:
		return 0, false
	}
}

func parseDaemonControlOptions(args []string) (daemonControlOptions, bool) {
	var opts daemonControlOptions
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return daemonControlOptions{}, false
		}
		args = rest
	}
	return opts, true
}

func (o *daemonControlOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&o.configPath, value)
	case configOutputShort, configOutputLong:
		return (value == configText || value == configJSON) && setLogValue(&o.output, value)
	default:
		return false
	}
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

func dialWorkspaceDaemon(
	ctx context.Context, root, runtimeDir string,
) (client *daemonhost.Client, closeClient func(), err error) {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, runtimeDir)
	if err != nil {
		return nil, nil, err
	}
	client, err = rtDir.Dial(ctx)
	if err != nil {
		_ = rtDir.Close()
		return nil, nil, err
	}
	return client, func() {
		_ = client.Close()
		_ = rtDir.Close()
	}, nil
}

func executeDaemonStatus(
	ctx context.Context, root, runtimeDir, format string, stdout, stderr io.Writer,
) int {
	client, closeClient, err := dialWorkspaceDaemon(ctx, root, runtimeDir)
	if err != nil {
		if errors.Is(err, daemonhost.ErrNotRunning) {
			return writeDaemonStatus(stdout, format, daemon.StatusSnapshot{Status: daemon.WireStatusStopped})
		}
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer closeClient()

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

func runDaemonStop(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseDaemonControlOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+daemonStopSyntax, exitUsage)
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
	return executeDaemonStop(ctx, root, startup.Config.Paths.Runtime, opts.output, stdout, stderr)
}

func executeDaemonStop(
	ctx context.Context, root, runtimeDir, format string, stdout, stderr io.Writer,
) int {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, runtimeDir)
	if err != nil {
		if errors.Is(err, daemonhost.ErrNotRunning) {
			return writeDaemonStop(stdout, format, stopStatusNotRunning)
		}
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer func() { _ = rtDir.Close() }()

	instanceID, earlyCode, done := fetchInstanceForStop(ctx, rtDir, format, stdout, stderr)
	if done {
		return earlyCode
	}
	client, err := rtDir.Dial(ctx)
	if err != nil {
		if errors.Is(err, daemonhost.ErrNotRunning) {
			return writeDaemonStop(stdout, format, stopStatusNotRunning)
		}
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Stop(ctx, instanceID, daemonStopLimit)
	if err != nil {
		return writeLine(stderr, daemonControlErrPrefix+stopErrorReason(err), mapStopErrorExit(err))
	}
	if !resp.OK {
		reason := resp.Reason
		if reason == "" {
			reason = daemonhost.ErrControlUnavailable.Error()
		}
		return writeLine(stderr, daemonControlErrPrefix+reason, exitFailure)
	}
	return writeDaemonStop(stdout, format, stopStatusStopped)
}

func fetchInstanceForStop(
	ctx context.Context, rtDir *daemonhost.RuntimeDir, format string, stdout, stderr io.Writer,
) (instanceID string, exitCode int, finished bool) {
	client, err := rtDir.Dial(ctx)
	if err != nil {
		if errors.Is(err, daemonhost.ErrNotRunning) {
			return "", writeDaemonStop(stdout, format, stopStatusNotRunning), true
		}
		return "", writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure), true
	}
	defer func() { _ = client.Close() }()

	resp, err := client.Status(ctx)
	if err != nil {
		return "", writeLine(stderr, daemonControlErrPrefix+stopErrorReason(err), mapStopErrorExit(err)), true
	}
	if !resp.OK || resp.Status == nil || resp.Status.InstanceID == nil || *resp.Status.InstanceID == "" {
		reason := resp.Reason
		if reason == "" {
			reason = daemonhost.ErrControlUnavailable.Error()
		}
		return "", writeLine(stderr, daemonControlErrPrefix+reason, exitFailure), true
	}
	return *resp.Status.InstanceID, exitOK, false
}

func mapStopErrorExit(err error) int {
	switch {
	case errors.Is(err, daemonhost.ErrStopTimeout):
		return exitDaemonStopTimeout
	case errors.Is(err, daemonhost.ErrControlUnavailable):
		return exitDaemonUnavailable
	default:
		return exitFailure
	}
}

func stopErrorReason(err error) string {
	switch {
	case errors.Is(err, daemonhost.ErrStopTimeout):
		return daemonhost.ErrStopTimeout.Error()
	case errors.Is(err, daemonhost.ErrControlUnavailable):
		return daemonhost.ErrControlUnavailable.Error()
	default:
		return daemonHostReason(err)
	}
}

func writeDaemonStop(out io.Writer, format, status string) int {
	if format != configJSON {
		return exitOK
	}
	return writeConfigJSON(out, daemonStopOutput{ID: daemonWord, Action: daemonStopWord, Status: status})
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
		"Provider: " + formatProvider(snap.Provider, snap.ProviderSource),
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

func formatProvider(name, source *string) string {
	if name == nil || *name == "" {
		return absentStatusPlaceholder
	}
	return *name + " (" + formatOptionalString(source) + ")"
}

func formatCapabilities(c *daemon.ProfileCapabilities) string {
	if c == nil {
		return absentStatusPlaceholder
	}
	return fmt.Sprintf(
		"edition=%s, control_auth=%s, journal=%s, worker_isolation=%s, "+
			"portal_broker=%s, network_ingress=%s, provider_egress=%s, "+
			"grant_alerts=%d, journal_signing=%s",
		c.Edition, c.ControlAuth, c.Journal, c.WorkerIsolation, c.PortalBroker, c.NetworkIngress, c.ProviderEgress,
		c.GrantAlerts, c.JournalSigning,
	)
}
