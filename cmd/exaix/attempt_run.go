package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
)

const (
	attemptRunSyntax = "exactl attempt run --image <ref@sha256:...> " +
		"[[--task probe] [--role <name>] [--lang <go|ts>] | " +
		"--task complete --prompt-file <path> [--call-site <path>]] " +
		"[--timeout <duration>] [--config <path>] [-o <text|json>]"
	attemptRunErrPrefix  = "attempt run error: "
	attemptKeptLabel     = "Kept: "
	attemptTaskFlag      = "--task"
	attemptRoleFlag      = "--role"
	attemptLangFlag      = "--lang"
	attemptPromptFlag    = "--prompt-file"
	attemptPromptInvalid = "prompt_file_invalid"
	attemptCallSiteFlag  = "--call-site"
	attemptSiteInvalid   = "call_site_file_invalid"
)

// maxBMPRune is the highest code point that a four-digit \u escape encodes.
const maxBMPRune = '\uFFFF'

type attemptRunOptions struct {
	control    daemonControlOptions
	request    daemon.AttemptRunRequest
	promptFile string
	siteFile   string
}

// attemptRunOutput is the JSON form of one attempt result.
type attemptRunOutput struct {
	AttemptID   string                      `json:"attempt_id"`
	Category    string                      `json:"category"`
	Reason      string                      `json:"reason"`
	StagedFiles int                         `json:"staged_files"`
	StagedBytes int64                       `json:"staged_bytes"`
	KeptDir     string                      `json:"kept_dir,omitempty"`
	TraceID     string                      `json:"trace_id"`
	Completion  *attempt.ProviderCompletion `json:"completion,omitempty"`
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
	complete := opts.request.Task == daemon.AttemptTaskComplete
	return opts, opts.request.Image != "" && complete == (opts.promptFile != "") &&
		(!complete || (opts.request.Role == "" && opts.request.Lang == "")) && (complete || opts.siteFile == "")
}

func (o *attemptRunOptions) set(option, value string) bool {
	switch option {
	case flagImage:
		return attempt.ValidateImageDigest(value) == nil && setLogValue(&o.request.Image, value)
	case attemptTaskFlag:
		return (value == daemon.AttemptTaskProbe || value == daemon.AttemptTaskComplete) &&
			setLogValue(&o.request.Task, value)
	case attemptPromptFlag:
		return setLogValue(&o.promptFile, value)
	case attemptCallSiteFlag:
		return setLogValue(&o.siteFile, value)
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

func (o *attemptRunOptions) readPrompt() bool {
	raw, ok := readBoundedRegularFile(o.promptFile, attempt.MaxCompletionPromptBytes)
	if !ok {
		return false
	}
	prompt := string(raw)
	if !leaf.ValidCompletionPrompt(prompt) {
		return false
	}
	o.request.Prompt = &prompt
	return true
}

// readCallSite reads the optional call site file.
func (o *attemptRunOptions) readCallSite() bool {
	raw, ok := readBoundedRegularFile(o.siteFile, attempt.MaxCallSiteBytes)
	if !ok {
		return false
	}
	site, err := attempt.DecodeCallSite(raw)
	if err != nil {
		return false
	}
	o.request.CallSite = &site
	return true
}

func readBoundedRegularFile(filePath string, maxBytes int64) ([]byte, bool) {
	dir, name := filepath.Dir(filePath), filepath.Base(filePath)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, false
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, false
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil || int64(len(data)) > maxBytes {
		return nil, false
	}
	return data, true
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
	if opts.promptFile != "" {
		if !opts.readPrompt() {
			return writeLine(stderr, attemptRunErrPrefix+attemptPromptInvalid, exitUsage)
		}
	}
	if opts.siteFile != "" && !opts.readCallSite() {
		return writeLine(stderr, attemptRunErrPrefix+attemptSiteInvalid, exitUsage)
	}
	return runConfiguredAttempt(opts, stdout, stderr)
}

func runConfiguredAttempt(opts attemptRunOptions, stdout, stderr io.Writer) int {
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
		KeptDir: resp.Attempt.KeptDir, TraceID: resp.TraceID, Completion: resp.Attempt.Completion,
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
	if out.Completion != nil {
		text += "\nCompletion: " + escapeCompletionText(out.Completion.Content)
	}
	return writeLine(stdout, text, exitOK)
}

func escapeCompletionText(value string) string {
	var out strings.Builder
	for _, r := range value {
		switch {
		case r == '\\':
			out.WriteString(`\\`)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case isTerminalRune(r) && r <= maxBMPRune:
			_, _ = fmt.Fprintf(&out, "\\u%04x", r)
		case isTerminalRune(r):
			_, _ = fmt.Fprintf(&out, "\\U%08x", r)
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

// isTerminalRune reports a control, format, line separator or paragraph separator rune.
// A terminal can obey such a rune instead of showing it.
func isTerminalRune(r rune) bool {
	return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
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
