package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	attemptRunSyntax = "exactl attempt run --image <ref@sha256:...> [--task probe] [--role <name>] " +
		"[--lang <go|ts>] [--timeout <duration>] [--config <path>] [-o <text|json>]"
	attemptRunErrPrefix = "attempt run error: "
	attemptKeptLabel    = "Kept: "
	attemptTaskFlag     = "--task"
	attemptRoleFlag     = "--role"
	attemptLangFlag     = "--lang"
)

type attemptRunOptions struct {
	control daemonControlOptions
	request daemon.AttemptRunRequest
}

// attemptRunOutput is the JSON form of one attempt result.
type attemptRunOutput struct {
	AttemptID   string `json:"attempt_id"`
	Category    string `json:"category"`
	Reason      string `json:"reason"`
	StagedFiles int    `json:"staged_files"`
	StagedBytes int64  `json:"staged_bytes"`
	KeptDir     string `json:"kept_dir,omitempty"`
	TraceID     string `json:"trace_id"`
}

func attemptRunWords() []string { return []string{attemptWord, "run"} }

func isAttemptRun(args []string) bool {
	words := attemptRunWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func parseAttemptRunOptions(args []string) (attemptRunOptions, bool) {
	var opts attemptRunOptions
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return attemptRunOptions{}, false
		}
		args = rest
	}
	if opts.request.Task == "" {
		opts.request.Task = daemon.AttemptTaskProbe
	}
	return opts, opts.request.Image != ""
}

func (o *attemptRunOptions) set(option, value string) bool {
	switch option {
	case flagImage:
		return attempt.ValidateImageDigest(value) == nil && setLogValue(&o.request.Image, value)
	case attemptTaskFlag:
		return value == daemon.AttemptTaskProbe && setLogValue(&o.request.Task, value)
	case attemptRoleFlag:
		return setLogValue(&o.request.Role, value)
	case attemptLangFlag:
		_, known := attempt.AttemptLanguagePatterns(attempt.AttemptLanguage(value))
		lang := string(o.request.Lang)
		if !known || !setLogValue(&lang, value) {
			return false
		}
		o.request.Lang = attempt.AttemptLanguage(lang)
		return true
	case flagTimeout:
		return o.setTimeout(value)
	default:
		return o.control.set(option, value)
	}
}

func (o *attemptRunOptions) setTimeout(value string) bool {
	timeout, err := time.ParseDuration(value)
	if o.request.TimeoutMS != 0 || err != nil ||
		timeout < attempt.MinAttemptTimeout || timeout > attempt.MaxAttemptTimeout {
		return false
	}
	o.request.TimeoutMS = timeout.Milliseconds()
	return true
}

// runAttemptRun sends one attempt.run request to the running daemon and prints the result.
func runAttemptRun(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseAttemptRunOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+attemptRunSyntax, exitUsage)
	}
	configCtx, cancelConfig := context.WithTimeout(context.Background(), configCheckTimeout)
	startup, configDir, err := loadDaemonStartupConfig(configCtx, opts.control.configPath, rand.Text(), nil)
	if err != nil {
		cancelConfig()
		return writeLine(stderr, configErrorPrefix+configQueryCategory(context.Background(), err), exitFailure)
	}
	cancelConfig()
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(context.Background(), err), exitFailure)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return executeAttemptRun(ctx, root, startup.Config.Paths.Runtime, opts, stdout, stderr)
}

func executeAttemptRun(
	ctx context.Context, root, runtimeDir string, opts attemptRunOptions, stdout, stderr io.Writer,
) int {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, runtimeDir)
	if err != nil {
		return writeAttemptTransportError(stderr, err)
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if err != nil {
		return writeAttemptTransportError(stderr, err)
	}
	defer func() { _ = client.Close() }()

	resp, err := client.RunAttempt(ctx, opts.request)
	if err != nil {
		return writeAttemptTransportError(stderr, err)
	}
	if resp.Attempt == nil {
		reason := resp.Reason
		if reason == "" {
			reason = daemonhost.ErrControlUnavailable.Error()
		}
		return writeLine(stderr, daemonControlErrPrefix+reason, exitFailure)
	}
	out := attemptRunOutput{
		AttemptID: resp.Attempt.AttemptID, Category: resp.Attempt.Category, Reason: resp.Attempt.Reason,
		StagedFiles: resp.Attempt.StagedFiles, StagedBytes: resp.Attempt.StagedBytes,
		KeptDir: resp.Attempt.KeptDir, TraceID: resp.TraceID,
	}
	if code := writeAttemptResult(stdout, opts.control.output, out); code != exitOK {
		return code
	}
	if out.Category == daemon.AttemptCategoryCompleted {
		return exitOK
	}
	reason := out.Category
	if out.Reason != "" {
		reason = out.Category + ": " + out.Reason
	}
	return writeLine(stderr, attemptRunErrPrefix+reason, exitFailure)
}

func writeAttemptResult(stdout io.Writer, format string, out attemptRunOutput) int {
	if format == configJSON {
		return writeConfigJSON(stdout, out)
	}
	text := fmt.Sprintf("Attempt: %s\nCategory: %s\nReason: %s\nStaged: %d files, %d bytes\nTrace: %s",
		out.AttemptID, out.Category, out.Reason, out.StagedFiles, out.StagedBytes, out.TraceID)
	if out.KeptDir != "" {
		text += "\n" + attemptKeptLabel + out.KeptDir
	}
	return writeLine(stdout, text, exitOK)
}

// writeAttemptTransportError reports a daemon that cannot answer. Every such failure exits 1.
func writeAttemptTransportError(stderr io.Writer, err error) int {
	switch {
	case errors.Is(err, daemonhost.ErrNotRunning):
		return writeLine(stderr, daemonControlErrPrefix+daemonhost.ErrNotRunning.Error(), exitFailure)
	case errors.Is(err, daemonhost.ErrControlUnavailable), errors.Is(err, context.DeadlineExceeded),
		errors.Is(err, context.Canceled):
		return writeLine(stderr, daemonControlErrPrefix+daemonhost.ErrControlUnavailable.Error(), exitFailure)
	default:
		return writeLine(stderr, daemonControlErrPrefix+daemonHostReason(err), exitFailure)
	}
}
