package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	attemptQualifyUsageText = "usage: exactl attempt qualify [--backend <auto|podman|docker>] " +
		"--image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]"
	attemptQualifyErrPrefix = "attempt qualify error: "
	outputFormatText        = "text"
	outputFormatJSON        = "json"
	sentinelEnvName         = "EXA_QUALIFY_HOST_SENTINEL"
	sentinelFilePattern     = "exaix-qualify-sentinel-*"
	jsonIndentSpaces        = "  "
	minTimeoutSec           = 5
	maxTimeoutSec           = 300
	defaultTimeoutSec       = 30
	flagBackend             = "--backend"
	flagImage               = "--image"
	flagTimeout             = "--timeout"
	flagOutputShort         = "-o"
	flagOutputLong          = "--output"
	attemptWord             = "attempt"
)

type attemptQualifyOptions struct {
	backend attempt.BackendKind
	image   string
	timeout time.Duration
	output  string
}

type attemptQualifyDeps struct {
	ctx              context.Context
	now              func() time.Time
	newID            func() (string, error)
	logger           *slog.Logger
	sentinelFilePath string
	activeSocketPath string
}

func attemptQualifyWords() []string { return []string{attemptWord, "qualify"} }

func isAttemptQualify(args []string) bool {
	words := attemptQualifyWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func runAttemptQualify(args []string, stdout, stderr io.Writer) int {
	return runAttemptQualifyWithDirs(args, stdout, stderr, oci.DefaultTrustedDirs())
}

func runAttemptQualifyWithDirs(args []string, stdout, stderr io.Writer, trustedDirs []string) int {
	opts, ok := parseAttemptQualifyOptions(args)
	if !ok {
		return writeLine(stderr, attemptQualifyUsageText, exitUsage)
	}
	boot := ociBootEnvironment()
	hostEnv, envErr := oci.BuildHostCLIEnv(boot)
	if envErr != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonUnqualifiedBackend)
	}
	resolved := oci.DiscoverTrustedBinaries(trustedDirs)
	runner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{string(attempt.BackendPodman), string(attempt.BackendDocker)}},
		resolved,
	)
	if err != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonUnqualifiedBackend)
	}
	adapter, err := oci.NewAdapter(runner, opts.backend)
	if err != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonUnqualifiedBackend)
	}
	adapter.SetHostEnv(hostEnv)

	sentinelPath, cleanup, sentinelErr := createHostSentinelFile()
	if sentinelErr != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonRuntimeError)
	}
	defer cleanup()

	restoreEnv, envSetErr := setHostSentinelEnv()
	if envSetErr != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonRuntimeError)
	}
	defer restoreEnv()

	deps := attemptQualifyDeps{
		now:              time.Now,
		newID:            newUUID,
		logger:           slog.New(slog.DiscardHandler),
		sentinelFilePath: sentinelPath,
		activeSocketPath: discoverActiveSocketPath(boot),
	}
	return runAttemptQualifyWithRuntime(args, stdout, stderr, adapter, deps)
}

func runAttemptQualifyWithRuntime(
	args []string, stdout, stderr io.Writer, rt attempt.Runtime, deps attemptQualifyDeps,
) int {
	opts, ok := parseAttemptQualifyOptions(args)
	if !ok {
		return writeLine(stderr, attemptQualifyUsageText, exitUsage)
	}
	nowFn := deps.now
	if nowFn == nil {
		nowFn = time.Now
	}
	newIDFn := deps.newID
	if newIDFn == nil {
		newIDFn = newUUID
	}
	logger := deps.logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	ctx := deps.ctx
	if ctx == nil {
		var stop context.CancelFunc
		ctx, stop = signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
	}
	report, err := attempt.Qualify(ctx, rt, attempt.QualifyConfig{
		Backend:          opts.backend,
		ImageDigest:      opts.image,
		Timeout:          opts.timeout,
		Now:              nowFn,
		NewID:            newIDFn,
		Logger:           logger,
		SentinelFilePath: deps.sentinelFilePath,
		SentinelEnvName:  sentinelEnvName,
		ActiveSocketPath: deps.activeSocketPath,
	})
	if err != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonRuntimeError)
	}
	if !writeQualificationReport(stdout, opts.output, report) {
		return exitFailure
	}
	if report.Qualified {
		return exitOK
	}
	return writeLine(stderr, attemptQualifyErrPrefix+firstFailureReason(report), exitFailure)
}

func writeFailedQualification(stdout, stderr io.Writer, opts attemptQualifyOptions, reason string) int {
	report := attempt.QualificationReport{
		Timestamp:   time.Now().UTC().Format(time.RFC3339),
		Qualified:   false,
		ImageDigest: opts.image,
		Profile: attempt.ProfileAttestation{
			Backend:      opts.backend,
			ProfileClass: attempt.ProfileClassUnsupported,
			Qualified:    false,
			Reasons:      []string{reason},
		},
		Checks: []attempt.CheckResult{{
			Name:   attempt.CheckBackendAttestation,
			Passed: false,
			Status: attempt.CheckStatusFail,
			Reason: reason,
		}},
	}
	_ = writeQualificationReport(stdout, opts.output, report)
	return writeLine(stderr, attemptQualifyErrPrefix+reason, exitFailure)
}

func firstFailureReason(report attempt.QualificationReport) string {
	for _, chk := range report.Checks {
		if !chk.Passed && chk.Reason != "" {
			return chk.Reason
		}
	}
	if len(report.Profile.Reasons) > 0 && report.Profile.Reasons[0] != "" {
		return report.Profile.Reasons[0]
	}
	return attempt.ReasonUnqualifiedBackend
}

func writeQualificationReport(stdout io.Writer, format string, report attempt.QualificationReport) bool {
	if format == outputFormatJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", jsonIndentSpaces)
		return enc.Encode(report) == nil
	}
	_, err := fmt.Fprintf(
		stdout,
		"Backend: %s\nProfileClass: %s\nVersion: %s\nRootless: %t\nQualified: %t\n",
		report.Profile.Backend, report.Profile.ProfileClass, report.Profile.Version,
		report.Profile.Rootless, report.Qualified,
	)
	if err != nil {
		return false
	}
	for _, chk := range report.Checks {
		if _, err = fmt.Fprintf(stdout, "%s %s (%s)\n", chk.Status, chk.Name, chk.Reason); err != nil {
			return false
		}
	}
	summary := attempt.CheckStatusFail
	if report.Qualified {
		summary = attempt.CheckStatusPass
	}
	_, err = fmt.Fprintf(stdout, "Summary: %s\n", summary)
	return err == nil
}

func parseAttemptQualifyOptions(args []string) (attemptQualifyOptions, bool) {
	opts := attemptQualifyOptions{
		backend: attempt.BackendAuto,
		timeout: defaultTimeoutSec * time.Second,
		output:  outputFormatText,
	}
	seen := map[string]bool{}
	for i := 0; i < len(args); i++ {
		opt, ok := readOptionArg(args, i)
		if !ok {
			return attemptQualifyOptions{}, false
		}
		i = opt.nextIdx
		canonical := canonicalFlag(opt.flag)
		if canonical == "" || seen[canonical] {
			return attemptQualifyOptions{}, false
		}
		seen[canonical] = true
		if !applyQualifyOption(&opts, canonical, opt.val) {
			return attemptQualifyOptions{}, false
		}
	}
	if !seen[flagImage] {
		return attemptQualifyOptions{}, false
	}
	return opts, true
}

type parsedOptionArg struct {
	flag    string
	val     string
	nextIdx int
}

func readOptionArg(args []string, idx int) (parsedOptionArg, bool) {
	arg := args[idx]
	if name, inlineVal, hasEq := strings.Cut(arg, "="); hasEq {
		if inlineVal == "" {
			return parsedOptionArg{}, false
		}
		return parsedOptionArg{flag: name, val: inlineVal, nextIdx: idx}, true
	}
	if idx+1 >= len(args) || args[idx+1] == "" {
		return parsedOptionArg{}, false
	}
	return parsedOptionArg{flag: arg, val: args[idx+1], nextIdx: idx + 1}, true
}

func canonicalFlag(flag string) string {
	switch flag {
	case flagBackend, flagImage, flagTimeout:
		return flag
	case flagOutputShort, flagOutputLong:
		return flagOutputLong
	default:
		return ""
	}
}

func applyQualifyOption(opts *attemptQualifyOptions, flag, val string) bool {
	switch flag {
	case flagBackend:
		switch attempt.BackendKind(val) {
		case attempt.BackendAuto, attempt.BackendPodman, attempt.BackendDocker:
			opts.backend = attempt.BackendKind(val)
			return true
		default:
			return false
		}
	case flagImage:
		if err := attempt.ValidateImageDigest(val); err != nil {
			return false
		}
		opts.image = val
		return true
	case flagTimeout:
		sec, err := strconv.Atoi(val)
		if err != nil || sec < minTimeoutSec || sec > maxTimeoutSec {
			return false
		}
		opts.timeout = time.Duration(sec) * time.Second
		return true
	case flagOutputLong:
		if val != outputFormatText && val != outputFormatJSON {
			return false
		}
		opts.output = val
		return true
	default:
		return false
	}
}

func createHostSentinelFile() (sentinelPath string, cleanup func(), err error) {
	f, err := os.CreateTemp("", sentinelFilePattern)
	if err != nil {
		return "", nil, err
	}
	sentinelPath = f.Name()
	cleanup = func() { _ = os.Remove(sentinelPath) }
	token, idErr := newUUID()
	if idErr != nil {
		_ = f.Close()
		cleanup()
		return "", nil, idErr
	}
	if _, writeErr := f.WriteString("exaix-sentinel-" + token + "\n"); writeErr != nil {
		_ = f.Close()
		cleanup()
		return "", nil, writeErr
	}
	if closeErr := f.Close(); closeErr != nil {
		cleanup()
		return "", nil, closeErr
	}
	return sentinelPath, cleanup, nil
}

func setHostSentinelEnv() (restore func(), err error) {
	token, err := newUUID()
	if err != nil {
		return nil, err
	}
	prevVal, hadPrev := os.LookupEnv(sentinelEnvName)
	if setErr := os.Setenv(sentinelEnvName, "exaix-sentinel-"+token); setErr != nil {
		return nil, setErr
	}
	return func() {
		if hadPrev {
			_ = os.Setenv(sentinelEnvName, prevVal)
			return
		}
		_ = os.Unsetenv(sentinelEnvName)
	}, nil
}

// ociBootEnvironment snapshots the host variables that the OCI CLI and the socket discovery read.
func ociBootEnvironment() platform.BootEnvironment {
	return platform.SnapshotBootEnvironment("HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "CONTAINER_HOST")
}

func discoverActiveSocketPath(boot platform.BootEnvironment) string {
	for _, key := range []string{"CONTAINER_HOST", "DOCKER_HOST"} {
		if raw, ok := boot.Lookup(key); ok && raw != "" {
			if parsed, err := url.Parse(raw); err == nil && parsed.Scheme == "unix" && filepath.IsAbs(parsed.Path) {
				return parsed.Path
			}
		}
	}
	if xdg, ok := boot.Lookup("XDG_RUNTIME_DIR"); ok && filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "podman", "podman.sock")
	}
	return ""
}
