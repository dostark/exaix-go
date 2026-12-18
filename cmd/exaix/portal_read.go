package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	portalCommonOptions     = " [--config <path>] [-o <text|json>]"
	portalReadSyntax        = "exactl portal read <alias> <rel-path> --grant <grant-id>" + portalCommonOptions
	portalActivateSyntax    = "exactl portal activate <alias>" + portalCommonOptions
	portalDeactivateSyntax  = "exactl portal deactivate <alias>" + portalCommonOptions
	portalGrantIssueSyntax  = "exactl portal grant issue <alias> [--ttl <sec>]" + portalCommonOptions
	portalGrantRevokeSyntax = "exactl portal grant revoke <grant-id>" + portalCommonOptions
	portalGrantAckSyntax    = "exactl portal grant ack" + portalCommonOptions
	portalErrorPrefix       = "broker error: "
	portalWord              = "portal"
	portalGrantWord         = "grant"
	portalGrantFlag         = "--grant"
	portalTTLFlag           = "--ttl"
	portalRevokedStatus     = "revoked"
)

type portalOptions struct {
	control daemonControlOptions
	request daemon.ControlRequest
}

func portalReadWords() []string { return []string{portalWord, "read"} }

func portalActivateWords() []string { return []string{portalWord, "activate"} }

func portalDeactivateWords() []string { return []string{portalWord, "deactivate"} }

func portalGrantIssueWords() []string { return []string{portalWord, portalGrantWord, "issue"} }

func portalGrantRevokeWords() []string { return []string{portalWord, portalGrantWord, "revoke"} }

func portalGrantAckWords() []string { return []string{portalWord, portalGrantWord, "ack"} }

func runPortal(args []string, stdout, stderr io.Writer) (code int, handled bool) {
	switch {
	case hasPortalWords(args, portalReadWords()):
		return runPortalRead(args[len(portalReadWords()):], stdout, stderr), true
	case hasPortalWords(args, portalActivateWords()):
		return runPortalActivate(args[len(portalActivateWords()):], stdout, stderr), true
	case hasPortalWords(args, portalDeactivateWords()):
		return runPortalDeactivate(args[len(portalDeactivateWords()):], stdout, stderr), true
	case hasPortalWords(args, portalGrantIssueWords()):
		return runPortalGrantIssue(args[len(portalGrantIssueWords()):], stdout, stderr), true
	case hasPortalWords(args, portalGrantRevokeWords()):
		return runPortalGrantRevoke(args[len(portalGrantRevokeWords()):], stdout, stderr), true
	case hasPortalWords(args, portalGrantAckWords()):
		return runPortalGrantAck(args[len(portalGrantAckWords()):], stdout, stderr), true
	default:
		return 0, false
	}
}

func hasPortalWords(args, words []string) bool {
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parsePortalGrantAckOptions(args []string, op string) (portalOptions, bool) {
	opts := portalOptions{request: daemon.ControlRequest{Op: op}}
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return portalOptions{}, false
		}
		args = rest
	}
	return opts, true
}

func parsePortalOptions(args []string, op string) (portalOptions, bool) {
	if op == daemon.ControlOpPortalGrantAck {
		return parsePortalGrantAckOptions(args, op)
	}
	if len(args) == 0 || args[0] == "" || strings.HasPrefix(args[0], "-") {
		return portalOptions{}, false
	}
	opts := portalOptions{request: daemon.ControlRequest{Op: op}}
	if op == daemon.ControlOpPortalGrantRevoke {
		opts.request.GrantID = args[0]
	} else {
		opts.request.Portal = args[0]
	}
	args = args[1:]
	if op == daemon.ControlOpPortalRead {
		if len(args) == 0 || !daemon.ValidPortalReadPath(args[0]) {
			return portalOptions{}, false
		}
		opts.request.Path = args[0]
		args = args[1:]
	}
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return portalOptions{}, false
		}
		args = rest
	}
	return opts, op != daemon.ControlOpPortalRead || opts.request.GrantID != ""
}

func (o *portalOptions) set(option, value string) bool {
	switch option {
	case portalGrantFlag:
		return o.request.Op == daemon.ControlOpPortalRead && setLogValue(&o.request.GrantID, value)
	case portalTTLFlag:
		return o.setTTL(value)
	case configPathFlag, configOutputShort, configOutputLong:
		return o.control.set(option, value)
	default:
		return false
	}
}

func (o *portalOptions) setTTL(raw string) bool {
	if o.request.Op != daemon.ControlOpPortalGrantIssue || o.request.TTLSeconds != nil {
		return false
	}
	seconds, err := strconv.ParseInt(raw, 10, 64)
	if _, ok := leaf.PortalGrantTTL(&seconds); err != nil || !ok {
		return false
	}
	o.request.TTLSeconds = &seconds
	return true
}

func runPortalRead(args []string, stdout, stderr io.Writer) int {
	return runPortalCommand(args, daemon.ControlOpPortalRead, portalReadSyntax, stdout, stderr)
}

func runPortalActivate(args []string, stdout, stderr io.Writer) int {
	return runPortalCommand(args, daemon.ControlOpPortalActivate, portalActivateSyntax, stdout, stderr)
}

func runPortalDeactivate(args []string, stdout, stderr io.Writer) int {
	return runPortalCommand(args, daemon.ControlOpPortalDeactivate, portalDeactivateSyntax, stdout, stderr)
}

func runPortalGrantIssue(args []string, stdout, stderr io.Writer) int {
	return runPortalCommand(args, daemon.ControlOpPortalGrantIssue, portalGrantIssueSyntax, stdout, stderr)
}

func runPortalGrantRevoke(args []string, stdout, stderr io.Writer) int {
	return runPortalCommand(args, daemon.ControlOpPortalGrantRevoke, portalGrantRevokeSyntax, stdout, stderr)
}

func runPortalGrantAck(args []string, stdout, stderr io.Writer) int {
	return runPortalCommand(args, daemon.ControlOpPortalGrantAck, portalGrantAckSyntax, stdout, stderr)
}

func runPortalCommand(args []string, op, syntax string, stdout, stderr io.Writer) int {
	opts, valid := parsePortalOptions(args, op)
	if !valid {
		return writeLine(stderr, "usage: "+syntax, exitUsage)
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
	return executePortalCommand(ctx, root, startup.Config.Paths.Runtime, opts, stdout, stderr)
}

func executePortalCommand(
	ctx context.Context, root, runtimeDir string, opts portalOptions, stdout, stderr io.Writer,
) int {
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

	resp, err := client.Portal(ctx, opts.request)
	if err != nil {
		return writePortalTransportError(stderr, err)
	}
	if resp.OK {
		return writePortalResult(stdout, stderr, opts, resp.Result)
	}
	if resp.Reason == "" {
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

func writePortalResult(stdout, stderr io.Writer, opts portalOptions, result *daemon.PortalResult) int {
	if result == nil {
		return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
	}
	format := opts.control.output
	if opts.request.Op == daemon.ControlOpPortalGrantAck {
		return writePortalGrantAckResult(stdout, stderr, format, result)
	}
	if opts.request.Op == daemon.ControlOpPortalGrantRevoke {
		return writePortalGrantRevokeResult(stdout, stderr, format, opts.request.GrantID, result)
	}
	if result.Portal != opts.request.Portal || result.Generation == nil ||
		(opts.request.Op != daemon.ControlOpPortalDeactivate && *result.Generation == 0) {
		return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
	}
	switch opts.request.Op {
	case daemon.ControlOpPortalRead:
		return writePortalReadResult(stdout, stderr, format, opts.request.GrantID, result)
	case daemon.ControlOpPortalGrantIssue:
		if result.GrantID == "" || result.ExpiresAt == "" {
			return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
		}
		if format == configJSON {
			return writeConfigJSON(stdout, result)
		}
		return writeLine(stdout, "Grant: "+result.GrantID+"\nExpires: "+result.ExpiresAt, exitOK)
	default:
		if format == configJSON {
			return writeConfigJSON(stdout, result)
		}
		return writeLine(stdout, fmt.Sprintf("Portal: %s\nGeneration: %d", result.Portal, *result.Generation), exitOK)
	}
}

func writePortalGrantAckResult(stdout, stderr io.Writer, format string, result *daemon.PortalResult) int {
	if result.Outcome != "acknowledged" {
		return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
	}
	if format == configJSON {
		out := struct {
			Outcome string `json:"outcome"`
		}{result.Outcome}
		return writeConfigJSON(stdout, out)
	}
	return writeLine(stdout, "Grant alerts acknowledged", exitOK)
}

func writePortalGrantRevokeResult(
	stdout, stderr io.Writer, format, grantID string, result *daemon.PortalResult,
) int {
	if result.GrantID == "" || result.GrantID != grantID {
		return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
	}
	if format == configJSON {
		out := struct {
			GrantID string `json:"grant_id"`
			Status  string `json:"status"`
		}{result.GrantID, portalRevokedStatus}
		return writeConfigJSON(stdout, out)
	}
	return writeLine(stdout, "Grant: "+result.GrantID+"\nStatus: "+portalRevokedStatus, exitOK)
}

func writePortalReadResult(stdout, stderr io.Writer, format, grantID string, result *daemon.PortalResult) int {
	if result.GrantID != grantID || result.Content == nil || result.Size == nil ||
		*result.Size != len(*result.Content) || *result.Size > leaf.MaxPortalReadBytes {
		return writePortalTransportError(stderr, daemonhost.ErrControlUnavailable)
	}
	if format == configJSON {
		out := struct {
			Portal     string `json:"portal"`
			Generation uint64 `json:"generation"`
			GrantID    string `json:"grant_id"`
			Size       int    `json:"size"`
			Content    []byte `json:"content_base64"`
		}{result.Portal, *result.Generation, result.GrantID, *result.Size, *result.Content}
		return writeConfigJSON(stdout, out)
	}
	if size, err := stdout.Write(*result.Content); err != nil || size != *result.Size {
		return exitFailure
	}
	return exitOK
}
