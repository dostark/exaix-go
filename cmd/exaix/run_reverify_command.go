package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	runCommandWord     = "run"
	runReverifyWord    = "reverify"
	runReverifySyntax  = "exactl run reverify <run-id> [--request-id <id>] [--config <path>] [-o <format>]"
	runReverifyErrText = "run reverify error: "
)

type runReverifyOptions struct {
	runID      leaf.RunID
	requestID  string
	configPath string
	output     string
}

func runRunReverify(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseRunReverifyOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+runReverifySyntax, exitUsage)
	}
	if opts.requestID == "" {
		generated, err := newUUIDv4()
		if err != nil {
			return writeLine(stderr, runReverifyErrText+planInternalError, exitFailure)
		}
		opts.requestID = generated
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadWorkspaceDaemonStartup(ctx, opts.configPath)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	client, closeClient, err := dialWorkspaceDaemon(ctx, root, startup.Config.Paths.Runtime)
	if err != nil {
		return writePlanHostError(stderr, err)
	}
	defer closeClient()
	resp, err := client.RunReverify(ctx, opts.runID, opts.requestID)
	if err != nil {
		return writeLine(stderr, daemonhostUnavailableText(), exitDaemonUnavailable)
	}
	if !resp.OK {
		return writePlanRefusal(stderr, resp)
	}
	return writeRunReverifyResult(stdout, opts.output, resp.Reverify)
}

func daemonhostUnavailableText() string {
	return "daemon_unavailable"
}

func parseRunReverifyOptions(args []string) (runReverifyOptions, bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return runReverifyOptions{}, false
	}
	runID, err := leaf.ParseRunID(args[0])
	if err != nil {
		return runReverifyOptions{}, false
	}
	opts := runReverifyOptions{runID: runID}
	for rest := args[1:]; len(rest) > 0; {
		option, value, next := takeConfigOption(rest[0], rest[1:])
		if !applyRunReverifyOption(&opts, option, value) {
			return runReverifyOptions{}, false
		}
		rest = next
	}
	req := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpRunReverify,
		RunID: opts.runID, RequestID: opts.requestID,
	}
	line, marshalErr := json.Marshal(req)
	return opts, marshalErr == nil && len(line) < daemon.MaxReverifyControlRequestBytes
}

func writeRunReverifyResult(stdout io.Writer, format string, result *daemon.RunReverifyResult) int {
	if result == nil {
		return writeLine(stdout, "", exitFailure)
	}
	if format == configJSON {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(result); err != nil {
			return exitFailure
		}
		return writeLine(stdout, strings.TrimSuffix(encoded.String(), "\n"), exitOK)
	}
	lines := []string{
		"run_id: " + string(result.RunID),
		"request_id: " + result.RequestID,
		"state: " + string(result.State),
		"base_sha: " + result.BaseSHA,
		"previous_tree_hash: " + result.PreviousTreeHash,
		"new_tree_hash: " + result.NewTreeHash,
		"reverified_by: " + string(result.ReverifiedBy),
		"reverified_at: " + result.ReverifiedAt,
	}
	for _, line := range lines {
		if _, err := fmt.Fprintln(stdout, escapeCompletionText(line)); err != nil {
			return exitFailure
		}
	}
	return exitOK
}

func applyRunReverifyOption(opts *runReverifyOptions, option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.configPath, value)
	case configOutputShort, configOutputLong:
		return (value == configText || value == configJSON) && setLogValue(&opts.output, value)
	case planRequestIDFlag:
		_, err := leaf.ParseRequestID(value)
		return err == nil && setLogValue(&opts.requestID, value)
	default:
		return false
	}
}
