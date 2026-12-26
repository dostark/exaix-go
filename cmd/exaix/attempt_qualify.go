package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	attemptQualifyUsageText = "usage: exactl attempt qualify [--backend <auto|podman|docker>] " +
		"--image <ref@sha256:...> [--timeout <sec>] [-o <text|json>]"
	attemptQualifyErrPrefix = "attempt qualify error: "
	outputFormatText        = "text"
	outputFormatJSON        = "json"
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
	ctx    context.Context
	now    func() time.Time
	newID  func() (string, error)
	logger *slog.Logger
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
	runner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{string(attempt.BackendPodman), string(attempt.BackendDocker)}},
		resolved,
	)
	if err != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonUnqualifiedBackend)
	}
	adapter, err := oci.NewAdapter(runner.Run, opts.backend)
	if err != nil {
		return writeFailedQualification(stdout, stderr, opts, attempt.ReasonUnqualifiedBackend)
	}
	adapter.SetHostEnv(hostEnv)

	deps := attemptQualifyDeps{
		now:    time.Now,
		newID:  newUUID,
		logger: slog.New(slog.DiscardHandler),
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
		Backend:     opts.backend,
		ImageDigest: opts.image,
		Timeout:     opts.timeout,
		Now:         nowFn,
		NewID:       newIDFn,
		Logger:      logger,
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
	for len(args) > 0 {
		flag, val, rest := takeConfigOption(args[0], args[1:])
		canonical := canonicalFlag(flag)
		if canonical == "" || val == "" || seen[canonical] || !applyQualifyOption(&opts, canonical, val) {
			return attemptQualifyOptions{}, false
		}
		seen[canonical] = true
		args = rest
	}
	if !seen[flagImage] {
		return attemptQualifyOptions{}, false
	}
	return opts, true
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

// ociBootEnvironment snapshots the host variables that the OCI CLI reads.
func ociBootEnvironment() platform.BootEnvironment {
	return platform.SnapshotBootEnvironment("HOME", "XDG_RUNTIME_DIR", "DOCKER_HOST", "CONTAINER_HOST")
}
