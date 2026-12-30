package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	planWord          = "plan"
	planShowWord      = "show"
	planApproveWord   = "approve"
	planRejectWord    = "reject"
	planReviseWord    = "revise"
	planDigestFlag    = "--plan-digest"
	planRequestIDFlag = "--request-id"
	planFeedbackFlag  = "--feedback"
	planErrorPrefix   = "plan error: "
	planInternalError = "internal_error"
	planShowSyntax    = "exactl plan show <run-id> [--config <path>] [-o <format>]"
	planApproveSyntax = "exactl plan approve <run-id> --plan-digest <digest> [--request-id <id>] " +
		"[--config <path>] [-o <format>]"
	planRejectSyntax = "exactl plan reject <run-id> --plan-digest <digest> [--request-id <id>] " +
		"[--config <path>] [-o <format>]"
	planReviseSyntax = "exactl plan revise <run-id> --plan-digest <digest> --feedback <text> " +
		"[--request-id <id>] [--config <path>] [-o <format>]"
	exitPlanNotFound = 3
	exitPlanRefused  = 4
)

type planOptions struct {
	runID      leaf.RunID
	digest     leaf.Digest
	rawDigest  string
	requestID  string
	feedback   string
	configPath string
	output     string
}

// planCall sends one plan operation on a connected client.
type planCall func(context.Context, *daemonhost.Client) (daemon.ControlResponse, error)

func runPlanShow(args []string, stdout, stderr io.Writer) int {
	opts, valid := parsePlanOptions(args, planShowWord)
	if !valid {
		return writeLine(stderr, "usage: "+planShowSyntax, exitUsage)
	}
	return sendPlan(opts, stdout, stderr,
		func(ctx context.Context, client *daemonhost.Client) (daemon.ControlResponse, error) {
			return client.PlanShow(ctx, opts.runID)
		})
}

func runPlanApprove(args []string, stdout, stderr io.Writer) int {
	opts, valid := parsePlanOptions(args, planApproveWord)
	if !valid {
		return writeLine(stderr, "usage: "+planApproveSyntax, exitUsage)
	}
	if opts.requestID == "" {
		generated, err := newUUIDv4()
		if err != nil {
			return writeLine(stderr, planErrorPrefix+planInternalError, exitFailure)
		}
		opts.requestID = generated
	}
	return sendPlan(opts, stdout, stderr,
		func(ctx context.Context, client *daemonhost.Client) (daemon.ControlResponse, error) {
			return client.PlanApprove(ctx, opts.runID, opts.digest, opts.requestID)
		})
}

func runPlanReject(args []string, stdout, stderr io.Writer) int {
	opts, valid := parsePlanOptions(args, planRejectWord)
	if !valid {
		return writeLine(stderr, "usage: "+planRejectSyntax, exitUsage)
	}
	if opts.requestID == "" {
		generated, err := newUUIDv4()
		if err != nil {
			return writeLine(stderr, planErrorPrefix+planInternalError, exitFailure)
		}
		opts.requestID = generated
	}
	return sendPlan(opts, stdout, stderr,
		func(ctx context.Context, client *daemonhost.Client) (daemon.ControlResponse, error) {
			return client.PlanReject(ctx, opts.runID, opts.digest, opts.requestID)
		})
}

func runPlanRevise(args []string, stdout, stderr io.Writer) int {
	opts, valid := parsePlanOptions(args, planReviseWord)
	if !valid {
		return writeLine(stderr, "usage: "+planReviseSyntax, exitUsage)
	}
	if opts.requestID == "" {
		generated, err := newUUIDv4()
		if err != nil {
			return writeLine(stderr, planErrorPrefix+planInternalError, exitFailure)
		}
		opts.requestID = generated
	}
	return sendPlan(opts, stdout, stderr,
		func(ctx context.Context, client *daemonhost.Client) (daemon.ControlResponse, error) {
			return client.PlanRevise(ctx, opts.runID, opts.digest, opts.feedback, opts.requestID)
		})
}

// parsePlanOptions reads the run ID and then each option once.
func parsePlanOptions(args []string, verb string) (planOptions, bool) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return planOptions{}, false
	}
	runID, err := leaf.ParseRunID(args[0])
	if err != nil {
		return planOptions{}, false
	}
	opts := planOptions{runID: runID}
	for rest := args[1:]; len(rest) > 0; {
		option, value, next := takeConfigOption(rest[0], rest[1:])
		if !opts.set(verb, option, value) {
			return planOptions{}, false
		}
		rest = next
	}
	valid := opts.valid(verb)
	return opts, valid
}

func (o *planOptions) set(verb, option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&o.configPath, value)
	case configOutputShort, configOutputLong:
		return (value == configText || value == configJSON) && setLogValue(&o.output, value)
	default:
		return o.setVerbOption(verb, option, value)
	}
}

func (o *planOptions) setVerbOption(verb, option, value string) bool {
	if verb == planReviseWord && option == planFeedbackFlag {
		return setLogValue(&o.feedback, value)
	}
	if verb != planApproveWord && verb != planRejectWord && verb != planReviseWord {
		return false
	}
	switch option {
	case planDigestFlag:
		return setLogValue(&o.rawDigest, value)
	case planRequestIDFlag:
		_, err := leaf.ParseRequestID(value)
		return err == nil && utf8.ValidString(value) && setLogValue(&o.requestID, value)
	default:
		return false
	}
}

// valid checks the values that the daemon receives. A frame over the plan limit is not a valid request.
func (o *planOptions) valid(verb string) bool {
	req := daemon.ControlRequest{Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanShow, RunID: o.runID}
	if verb == planApproveWord || verb == planRejectWord || verb == planReviseWord {
		digest, err := leaf.ParseDigest(o.rawDigest)
		if err != nil {
			return false
		}
		o.digest = digest
		req.PlanDigest, req.RequestID = digest, o.requestID
		switch verb {
		case planApproveWord:
			req.Op = daemon.ControlOpPlanApprove
		case planRejectWord:
			req.Op = daemon.ControlOpPlanReject
		case planReviseWord:
			if !daemon.ValidPlanFeedback(o.feedback) {
				return false
			}
			req.Op, req.Feedback = daemon.ControlOpPlanRevise, o.feedback
		}
	}
	line, err := json.Marshal(req)
	// The line limit counts the newline.
	return err == nil && len(line) < daemon.MaxPlanControlRequestBytes
}

// sendPlan connects to the daemon of the selected workspace, sends one plan operation and prints the answer.
func sendPlan(opts planOptions, stdout, stderr io.Writer, call planCall) int {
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
	resp, err := call(ctx, client)
	if err != nil {
		return writeLine(stderr, daemonhost.ErrControlUnavailable.Error(), exitDaemonUnavailable)
	}
	if !resp.OK {
		return writePlanRefusal(stderr, resp)
	}
	return writePlanResult(stdout, opts.output, resp.Plan)
}

func writePlanHostError(stderr io.Writer, err error) int {
	if errors.Is(err, daemonhost.ErrNotRunning) {
		return writeLine(stderr, daemonhost.ErrNotRunning.Error(), exitDaemonUnavailable)
	}
	return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
}

// writePlanRefusal prints the message of a refusal, or its reason, and maps the reason to the exit status.
// The daemon text stays on one line and cannot drive the terminal.
func writePlanRefusal(stderr io.Writer, resp daemon.ControlResponse) int {
	code := exitPlanRefused
	switch resp.Reason {
	case daemon.PlanReasonBadRequest:
		code = exitUsage
	case daemon.PlanReasonNotFound:
		code = exitPlanNotFound
	}
	text := resp.Message
	if text == "" {
		text = resp.Reason
	}
	return writeLine(stderr, escapeCompletionText(text), code)
}

// writePlanResult prints the result as one JSON line, or as one "key: value" line for each non-empty member.
// Both forms escape the runes that a terminal can obey.
func writePlanResult(stdout io.Writer, format string, result *daemon.PlanResult) int {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	err := encoder.Encode(result)
	var text string
	switch {
	case err != nil:
	case format == configJSON:
		text = escapePlanJSON(encoded.String())
	default:
		text, err = planResultLines(&encoded)
	}
	if err != nil {
		return exitFailure
	}
	if _, err = io.WriteString(stdout, text); err != nil {
		return exitFailure
	}
	return exitOK
}

// escapePlanJSON writes each terminal rune of one encoded line as a JSON escape. Outside a string the
// line holds only ASCII syntax and the final newline, so the values decode unchanged.
func escapePlanJSON(encoded string) string {
	var out strings.Builder
	for _, r := range strings.TrimSuffix(encoded, "\n") {
		if !isTerminalRune(r) {
			out.WriteRune(r)
			continue
		}
		for _, unit := range utf16.AppendRune(nil, r) {
			_, _ = fmt.Fprintf(&out, "\\u%04x", unit)
		}
	}
	out.WriteByte('\n')
	return out.String()
}

// planResultLines lists the members of one encoded result in their wire order. Every member is a scalar.
func planResultLines(encoded io.Reader) (string, error) {
	decoder := jsontext.NewDecoder(encoded)
	if _, err := decoder.ReadToken(); err != nil {
		return "", err
	}
	var lines strings.Builder
	for decoder.PeekKind() == '"' {
		token, err := decoder.ReadToken()
		if err != nil {
			return "", err
		}
		// A token is valid only until the next read.
		name := token.String()
		if token, err = decoder.ReadToken(); err != nil {
			return "", err
		}
		if value := token.String(); value != "" {
			_, _ = fmt.Fprintf(&lines, "%s: %s\n", escapeCompletionText(name), escapeCompletionText(value))
		}
	}
	return lines.String(), nil
}
