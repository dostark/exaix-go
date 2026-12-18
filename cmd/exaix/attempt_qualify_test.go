package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
)

const (
	qualifyTestDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	qualifyTestImage  = "docker.io/library/alpine@sha256:" + qualifyTestDigest
	qualifyTestUUID   = "11111111-2222-4333-8444-555555555555"
)

type stubAttemptRuntime struct {
	attest        attempt.ProfileAttestation
	attestErr     error
	attestCalled  int
	attestFn      func(ctx context.Context)
	runFn         func(spec attempt.AttemptSpec) (attempt.AttemptOutcome, error)
	cancelFn      func(spec attempt.AttemptSpec, readyLine string) (attempt.AttemptOutcome, error)
	verifyRemoved func(attemptID string) (bool, error)
}

func (s *stubAttemptRuntime) Attest(ctx context.Context, _ attempt.BackendKind) (attempt.ProfileAttestation, error) {
	s.attestCalled++
	if s.attestFn != nil {
		s.attestFn(ctx)
	}
	return s.attest, s.attestErr
}

func (s *stubAttemptRuntime) RunAttempt(_ context.Context, spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
	if s.runFn != nil {
		return s.runFn(spec)
	}
	return attempt.AttemptOutcome{ExitCode: 0, Stdout: "ok\n", Category: attempt.OutcomeOK, CleanedUp: true}, nil
}

func (s *stubAttemptRuntime) RunCancelProbe(
	_ context.Context, spec attempt.AttemptSpec, readyLine string,
) (attempt.AttemptOutcome, error) {
	if s.cancelFn != nil {
		return s.cancelFn(spec, readyLine)
	}
	return attempt.AttemptOutcome{ExitCode: -1, Category: attempt.OutcomeCanceled, CleanedUp: true}, nil
}

func (s *stubAttemptRuntime) VerifyRemoved(_ context.Context, attemptID string) (bool, error) {
	if s.verifyRemoved != nil {
		return s.verifyRemoved(attemptID)
	}
	return true, nil
}

func passingStubRuntime() *stubAttemptRuntime {
	call := 0
	return &stubAttemptRuntime{
		attest: attempt.ProfileAttestation{
			Backend:       attempt.BackendPodman,
			ProfileClass:  attempt.ProfileClassLinuxRootless,
			Version:       "5.2.0",
			KernelVersion: "6.8.0",
			OSArch:        "linux/amd64",
			Rootless:      true,
			CgroupsV2:     true,
			SwapLimit:     true,
			Seccomp:       "enabled",
			LSM:           "apparmor",
			NetworkNone:   true,
			Qualified:     true,
		},
		runFn: func(_ attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
			call++
			switch call {
			case 1:
				return attempt.AttemptOutcome{
					ExitCode: 0, Stdout: "ok\n", Category: attempt.OutcomeOK, CleanedUp: true,
				}, nil
			case 2, 3:
				return attempt.AttemptOutcome{ExitCode: 1, Category: attempt.OutcomeFailed, CleanedUp: true}, nil
			case 4:
				return attempt.AttemptOutcome{
					ExitCode: 0, Stdout: "clean\n", Category: attempt.OutcomeOK, CleanedUp: true,
				}, nil
			default:
				return attempt.AttemptOutcome{
					ExitCode:  0,
					Stdout:    "CapEff:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n",
					Category:  attempt.OutcomeOK,
					CleanedUp: true,
				}, nil
			}
		},
	}
}

func TestAttemptQualifyParsesOptionsAndRefusesUnpinnedImage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		args []string
	}{
		{name: "missing image", args: []string{}},
		{name: "unpinned tag", args: []string{"--image", "alpine:latest"}},
		{name: "duplicate image", args: []string{"--image", qualifyTestImage, "--image=" + qualifyTestImage}},
		{name: "invalid backend", args: []string{"--image", qualifyTestImage, "--backend", "lxc"}},
		{
			name: "duplicate backend",
			args: []string{"--image", qualifyTestImage, "--backend", "podman", "--backend=docker"},
		},
		{name: "timeout too low", args: []string{"--image", qualifyTestImage, "--timeout", "4"}},
		{name: "timeout too high", args: []string{"--image", qualifyTestImage, "--timeout=301"}},
		{name: "invalid output format", args: []string{"--image", qualifyTestImage, "-o", "yaml"}},
		{name: "duplicate output alias", args: []string{"--image", qualifyTestImage, "-o", "json", "--output=text"}},
		{name: "unknown flag", args: []string{"--image", qualifyTestImage, "--bogus"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rt := passingStubRuntime()
			var stdout, stderr bytes.Buffer
			code := runAttemptQualifyWithRuntime(tc.args, &stdout, &stderr, rt, attemptQualifyDeps{
				now:   func() time.Time { return time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC) },
				newID: func() (string, error) { return qualifyTestUUID, nil },
			})
			if code != exitUsage {
				t.Fatalf("exit = %d, want %d (stderr=%q)", code, exitUsage, stderr.String())
			}
			if rt.attestCalled != 0 {
				t.Fatalf("runtime Attest called %d times on usage error, want 0", rt.attestCalled)
			}
		})
	}
}

func assertTextPassReport(t *testing.T, deps attemptQualifyDeps) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runAttemptQualifyWithRuntime(
		[]string{"--image=" + qualifyTestImage, "--backend=podman", "--timeout=30"},
		&stdout, &stderr, passingStubRuntime(), deps,
	)
	if code != exitOK {
		t.Fatalf("exit = %d, want 0; stderr=%q", code, stderr.String())
	}
	out := stdout.String()
	wantTokens := []string{"Backend: podman", "ProfileClass: linux_rootless_oci", "Qualified: true", "PASS"}
	for _, want := range wantTokens {
		if !strings.Contains(out, want) {
			t.Errorf("text output missing %q:\n%s", want, out)
		}
	}
}

func assertJSONPassReport(t *testing.T, deps attemptQualifyDeps) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := runAttemptQualifyWithRuntime(
		[]string{"--image", qualifyTestImage, "--output", "json"},
		&stdout, &stderr, passingStubRuntime(), deps,
	)
	if code != exitOK {
		t.Fatalf("exit = %d, want 0; stderr=%q", code, stderr.String())
	}
	raw := stdout.String()
	if !strings.Contains(raw, "\n  \"qualify_id\":") || !strings.Contains(raw, "\"swap_limit\": true") {
		t.Fatalf("expected 2-space indented JSON with qualify_id and swap_limit:\n%s", raw)
	}
	var rep attempt.QualificationReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if !rep.Qualified || rep.QualifyID != qualifyTestUUID || !rep.Profile.SwapLimit {
		t.Fatalf("unexpected decoded report: %+v", rep)
	}
}

func assertFailedReport(t *testing.T, deps attemptQualifyDeps) {
	t.Helper()
	rt := &stubAttemptRuntime{
		attest: attempt.ProfileAttestation{
			Backend:      attempt.BackendAuto,
			ProfileClass: attempt.ProfileClassUnsupported,
			Qualified:    false,
			Reasons:      []string{attempt.ReasonUnqualifiedBackend},
		},
	}
	var stdout, stderr bytes.Buffer
	code := runAttemptQualifyWithRuntime(
		[]string{"--image", qualifyTestImage, "-o", "json"},
		&stdout, &stderr, rt, deps,
	)
	if code != exitFailure {
		t.Fatalf("exit = %d, want %d", code, exitFailure)
	}
	if !strings.Contains(stderr.String(), "attempt qualify error: unqualified_backend") {
		t.Fatalf("stderr = %q, want closed error reason", stderr.String())
	}
	if !strings.Contains(stdout.String(), "\"qualified\": false") {
		t.Fatalf("stdout = %q, want qualified: false", stdout.String())
	}
}

func TestAttemptQualifyReportsTextAndJSON(t *testing.T) {
	t.Parallel()
	deps := attemptQualifyDeps{
		now:   func() time.Time { return time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC) },
		newID: func() (string, error) { return qualifyTestUUID, nil },
	}
	t.Run("text pass report exits 0", func(t *testing.T) {
		t.Parallel()
		assertTextPassReport(t, deps)
	})
	t.Run("json pass report has exact fields and 2-space indent", func(t *testing.T) {
		t.Parallel()
		assertJSONPassReport(t, deps)
	})
	t.Run("failed qualification prints report and exits 1", func(t *testing.T) {
		t.Parallel()
		assertFailedReport(t, deps)
	})
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("entropy exhausted") }

func TestAttemptQualifyRedactsReasonsAndErrors(t *testing.T) {
	t.Parallel()
	secretPath := "/home/alice/.exa/super-secret-host-path"
	rt := &stubAttemptRuntime{
		attestErr: errors.New("dial unix " + secretPath + ": permission denied"),
	}
	var stdout, stderr bytes.Buffer
	code := runAttemptQualifyWithRuntime(
		[]string{"--image", qualifyTestImage, "-o", "json"},
		&stdout, &stderr, rt, attemptQualifyDeps{
			now:   func() time.Time { return time.Date(2026, 12, 1, 18, 0, 0, 0, time.UTC) },
			newID: func() (string, error) { return qualifyTestUUID, nil },
		},
	)
	if code != exitFailure {
		t.Fatalf("exit = %d, want 1", code)
	}
	if strings.Contains(stdout.String(), secretPath) || strings.Contains(stderr.String(), secretPath) {
		t.Fatalf("host path leaked into output: stdout=%q stderr=%q", stdout.String(), stderr.String())
	}
	if _, err := newUUIDFromReader(failingReader{}); err == nil {
		t.Fatal("newUUIDFromReader succeeded on failing entropy reader, want error")
	}
}

func TestAttemptQualifyFailsClosedWithoutTrustedBackend(t *testing.T) {
	t.Parallel()
	var stdout, stderr bytes.Buffer
	code := runAttemptQualifyWithDirs(
		[]string{"--image", qualifyTestImage, "-o", "json"},
		&stdout, &stderr, []string{},
	)
	if code != exitFailure {
		t.Fatalf("exit = %d, want %d; stdout=%q stderr=%q", code, exitFailure, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "attempt qualify error: unqualified_backend") {
		t.Fatalf("stderr = %q, want unqualified_backend", stderr.String())
	}
	if !strings.Contains(stdout.String(), `"qualified": false`) {
		t.Fatalf("stdout = %q, want qualified: false", stdout.String())
	}
}

func TestStandaloneAttemptQualifyFailsClosedWithoutBackend(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	missingSock := filepath.Join(t.TempDir(), "missing.sock")

	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(
		t.Context(), controllerBinary(binary), "attempt", "qualify",
		"--backend", "docker", "--image", qualifyTestImage, "-o", "json",
	)
	cmd.Env = append(os.Environ(), "DOCKER_HOST=unix://"+missingSock)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok || exitErr.ExitCode() != exitFailure {
		t.Fatalf("err = %v, want exit %d; stdout=%q stderr=%q", err, exitFailure, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "attempt qualify error: unqualified_backend") {
		t.Fatalf("stderr = %q, want unqualified_backend", stderr.String())
	}
	if !strings.Contains(stdout.String(), `"qualified": false`) {
		t.Fatalf("stdout = %q, want qualified: false", stdout.String())
	}
}

type documentedCommandCase struct {
	name           string
	args           []string
	extraEnv       []string
	wantExit       int
	wantStdoutSubs []string
	wantStderrSubs []string
}

func assertContainsAll(t *testing.T, label, got string, want []string) {
	t.Helper()
	for _, sub := range want {
		if !strings.Contains(got, sub) {
			t.Errorf("%s missing %q:\n%s", label, sub, got)
		}
	}
}

func runDocumentedCommandCase(t *testing.T, binary string, tc documentedCommandCase) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(t.Context(), controllerBinary(binary), tc.args...)
	cmd.Env = append(os.Environ(), tc.extraEnv...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	exitErr, ok := errors.AsType[*exec.ExitError](runErr)
	if !ok || exitErr.ExitCode() != tc.wantExit {
		t.Fatalf("err = %v, want exit %d; stdout=%q stderr=%q",
			runErr, tc.wantExit, stdout.String(), stderr.String())
	}
	assertContainsAll(t, "stdout", stdout.String(), tc.wantStdoutSubs)
	assertContainsAll(t, "stderr", stderr.String(), tc.wantStderrSubs)
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestAttemptQualifyDocumentedCommands(t *testing.T) {
	t.Parallel()
	docBytes, err := os.ReadFile(filepath.Join("..", "..", "docs", "attempt-isolation.md"))
	if err != nil {
		t.Fatalf("read docs/attempt-isolation.md: %v", err)
	}
	assertContainsAll(t, "docs/attempt-isolation.md", string(docBytes), []string{
		attemptQualifyUsageText,
		"exactl attempt qualify --image alpine:3.21",
		"attempt qualify error: unqualified_backend",
		"worker_uid_mapped",
		"staging_reclaim_failed",
		"staging_unreadable",
		"staging_violation",
		"asset_mismatch",
		"completion_mismatch",
		"worker_isolation_unavailable",
		"landlock_unavailable",
		"landlock_not_enforced",
		"seccomp_not_tight",
		"network_reachable",
		"root_writable",
		"host_env_visible",
		"runtime_socket_visible",
		"--userns=keep-id",
		"--security-opt=seccomp=<attempt>/seccomp.json",
		"podman unshare chown 65532:65532",
		"podman unshare chown -R -h -P 0:0",
	})

	binary := buildBinary(t)
	missingSock := filepath.Join(t.TempDir(), "missing.sock")
	cases := []documentedCommandCase{
		{
			name:           "documented usage on missing image",
			args:           []string{"attempt", "qualify"},
			wantExit:       exitUsage,
			wantStderrSubs: []string{attemptQualifyUsageText},
		},
		{
			name:           "documented refusal on unpinned alpine:3.21 tag",
			args:           []string{"attempt", "qualify", "--image", "alpine:3.21"},
			wantExit:       exitUsage,
			wantStderrSubs: []string{attemptQualifyUsageText},
		},
		{
			name: "documented json refusal on unreachable docker socket",
			args: []string{
				"attempt", "qualify",
				"--backend", "docker", "--image", qualifyTestImage, "-o", "json",
			},
			extraEnv:       []string{"DOCKER_HOST=unix://" + missingSock},
			wantExit:       exitFailure,
			wantStdoutSubs: []string{`"qualified": false`, `"unqualified_backend"`},
			wantStderrSubs: []string{"attempt qualify error: unqualified_backend"},
		},
		{
			name: "documented text refusal on unreachable docker socket",
			args: []string{
				"attempt", "qualify",
				"--backend", "docker", "--image", qualifyTestImage,
			},
			extraEnv:       []string{"DOCKER_HOST=unix://" + missingSock},
			wantExit:       exitFailure,
			wantStdoutSubs: []string{"Backend: docker", "Qualified: false", "Summary: FAIL"},
			wantStderrSubs: []string{"attempt qualify error: unqualified_backend"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runDocumentedCommandCase(t, binary, tc)
		})
	}
}

func TestAttemptQualifySetsAndRestoresSentinelEnvAndHandlesCancel(t *testing.T) {
	t.Run("sets and restores EXA_QUALIFY_HOST_SENTINEL in parent env", func(t *testing.T) {
		t.Setenv(sentinelEnvName, "")
		if err := os.Unsetenv(sentinelEnvName); err != nil {
			t.Fatalf("Unsetenv: %v", err)
		}
		restore, err := setHostSentinelEnv()
		if err != nil {
			t.Fatalf("setHostSentinelEnv: %v", err)
		}
		got, ok := os.LookupEnv(sentinelEnvName)
		if !ok || !strings.HasPrefix(got, "exaix-sentinel-") {
			t.Fatalf("env %s = (%q, %v), want exaix-sentinel-*", sentinelEnvName, got, ok)
		}
		restore()
		if after, stillSet := os.LookupEnv(sentinelEnvName); stillSet {
			t.Fatalf("env %s still set after restore: %q", sentinelEnvName, after)
		}
	})

	t.Run("canceled context propagates into runtime Attest", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		var sawCanceled bool
		rt := &stubAttemptRuntime{
			attest: attempt.ProfileAttestation{
				Backend:      attempt.BackendPodman,
				ProfileClass: attempt.ProfileClassUnsupported,
				Qualified:    false,
				Reasons:      []string{attempt.ReasonUnqualifiedBackend},
			},
		}
		rt.attestFn = func(callCtx context.Context) {
			sawCanceled = callCtx.Err() != nil
		}
		var stdout, stderr bytes.Buffer
		_ = runAttemptQualifyWithRuntime(
			[]string{"--image", qualifyTestImage, "-o", "json"},
			&stdout, &stderr, rt, attemptQualifyDeps{
				ctx:   ctx,
				now:   func() time.Time { return time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC) },
				newID: func() (string, error) { return qualifyTestUUID, nil },
			},
		)
		if !sawCanceled {
			t.Fatal("expected canceled context to propagate into Runtime.Attest")
		}
	})
}
