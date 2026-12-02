package attempt_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
)

const (
	validDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	validImage  = "docker.io/library/alpine@sha256:" + validDigest
	fixedUUID   = "11111111-2222-4333-8444-555555555555"
)

type fakeRuntime struct {
	attest        attempt.ProfileAttestation
	attestErr     error
	runOutcome    func(spec attempt.AttemptSpec) (attempt.AttemptOutcome, error)
	cancelOutcome func(spec attempt.AttemptSpec, readyLine string) (attempt.AttemptOutcome, error)
	verifyRemoved func(attemptID string) (bool, error)
	seenChecks    int
	verifiedIDs   []string
}

func (f *fakeRuntime) Attest(_ context.Context, _ attempt.BackendKind) (attempt.ProfileAttestation, error) {
	return f.attest, f.attestErr
}

func (f *fakeRuntime) RunAttempt(_ context.Context, spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
	f.seenChecks++
	if f.runOutcome != nil {
		return f.runOutcome(spec)
	}
	return attempt.AttemptOutcome{ExitCode: 0, Category: "ok", CleanedUp: true}, nil
}

func (f *fakeRuntime) RunCancelProbe(
	_ context.Context, spec attempt.AttemptSpec, readyLine string,
) (attempt.AttemptOutcome, error) {
	f.seenChecks++
	if f.cancelOutcome != nil {
		return f.cancelOutcome(spec, readyLine)
	}
	return attempt.AttemptOutcome{ExitCode: -1, Category: "canceled", CleanedUp: true}, nil
}

func (f *fakeRuntime) VerifyRemoved(_ context.Context, attemptID string) (bool, error) {
	f.verifiedIDs = append(f.verifiedIDs, attemptID)
	if f.verifyRemoved != nil {
		return f.verifyRemoved(attemptID)
	}
	return true, nil
}

func TestValidateImageDigest(t *testing.T) {
	t.Parallel()
	overlong := strings.Repeat("a", 200) + "@sha256:" + validDigest
	tests := []struct {
		name    string
		ref     string
		wantErr bool
	}{
		{name: "simple repo with digest", ref: "alpine@sha256:" + validDigest, wantErr: false},
		{name: "registry and namespace", ref: validImage, wantErr: false},
		{name: "registry with port", ref: "localhost:5000/exaix/probe@sha256:" + validDigest, wantErr: false},
		{name: "empty", ref: "", wantErr: true},
		{name: "bare tag", ref: "alpine:latest", wantErr: true},
		{name: "no digest", ref: "alpine", wantErr: true},
		{name: "short digest", ref: "alpine@sha256:0123456789abcdef", wantErr: true},
		{name: "uppercase hex", ref: "alpine@sha256:" + strings.ToUpper(validDigest), wantErr: true},
		{name: "leading dash flag injection", ref: "-v@sha256:" + validDigest, wantErr: true},
		{name: "double dash flag injection", ref: "--privileged@sha256:" + validDigest, wantErr: true},
		{name: "dot-dot traversal in repo", ref: "a/../b@sha256:" + validDigest, wantErr: true},
		{name: "whitespace", ref: "alpine @sha256:" + validDigest, wantErr: true},
		{name: "control char", ref: "alpine\n@sha256:" + validDigest, wantErr: true},
		{name: "overlong ref", ref: overlong, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			err := attempt.ValidateImageDigest(tt.ref)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateImageDigest(%q) err = %v, wantErr = %v", tt.ref, err, tt.wantErr)
			}
		})
	}
}

func qualifiedProfile() attempt.ProfileAttestation {
	return attempt.ProfileAttestation{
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
	}
}

func baseConfig() attempt.QualifyConfig {
	fixedTime := time.Date(2026, 12, 1, 15, 0, 0, 0, time.UTC)
	return attempt.QualifyConfig{
		Backend:          attempt.BackendAuto,
		ImageDigest:      validImage,
		Timeout:          attempt.DefaultQualifyTimeout,
		Now:              func() time.Time { return fixedTime },
		NewID:            func() (string, error) { return fixedUUID, nil },
		SentinelFilePath: "/tmp/exaix-qualify-sentinel-test",
		SentinelEnvName:  "EXA_QUALIFY_HOST_SENTINEL",
		ActiveSocketPath: "/run/user/1000/podman/podman.sock",
	}
}

func passingRuntime() *fakeRuntime {
	call := 0
	return &fakeRuntime{
		attest: qualifiedProfile(),
		runOutcome: func(_ attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
			call++
			switch call {
			case 1:
				return attempt.AttemptOutcome{ExitCode: 0, Stdout: "ok\n", Category: "ok", CleanedUp: true}, nil
			case 2, 3:
				return attempt.AttemptOutcome{ExitCode: 1, Category: "failed", CleanedUp: true}, nil
			case 4:
				return attempt.AttemptOutcome{ExitCode: 0, Stdout: "clean\n", Category: "ok", CleanedUp: true}, nil
			default:
				return attempt.AttemptOutcome{
					ExitCode:  0,
					Stdout:    "CapEff:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t2\n",
					Category:  "ok",
					CleanedUp: true,
				}, nil
			}
		},
	}
}

func assertQualifyPasses(t *testing.T) {
	t.Helper()
	report, err := attempt.Qualify(context.Background(), passingRuntime(), baseConfig())
	if err != nil {
		t.Fatalf("Qualify() unexpected err: %v", err)
	}
	if !report.Qualified || len(report.Checks) != 7 {
		t.Fatalf("Qualified = %v, len(Checks) = %d; checks = %+v", report.Qualified, len(report.Checks), report.Checks)
	}
	for _, chk := range report.Checks {
		if !chk.Passed {
			t.Errorf("check %q failed: %+v", chk.Name, chk)
		}
	}
}

func assertQualifyQuarantined(t *testing.T, verifyFn func(string) (bool, error)) {
	t.Helper()
	rt := &fakeRuntime{
		attest: qualifiedProfile(),
		runOutcome: func(_ attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
			return attempt.AttemptOutcome{
				ExitCode: 0, Stdout: "ok\n", Category: attempt.OutcomeOK, CleanedUp: false,
			}, nil
		},
		verifyRemoved: verifyFn,
	}
	report, err := attempt.Qualify(context.Background(), rt, baseConfig())
	if err != nil {
		t.Fatalf("Qualify() unexpected err: %v", err)
	}
	if report.Qualified {
		t.Fatalf("Qualified = true, want false on quarantined cleanup")
	}
	for _, chk := range report.Checks {
		if chk.Reason == attempt.ReasonQuarantined {
			return
		}
	}
	t.Fatalf("expected quarantined reason in checks, got %+v", report.Checks)
}

func TestQualifyOrchestratesAllSevenChecks(t *testing.T) {
	t.Parallel()
	t.Run("all seven checks pass", func(t *testing.T) {
		t.Parallel()
		assertQualifyPasses(t)
	})
	t.Run("unqualified backend fails closed", func(t *testing.T) {
		t.Parallel()
		prof := qualifiedProfile()
		prof.Qualified = false
		prof.Reasons = []string{attempt.ReasonUnqualifiedBackend}
		rt := &fakeRuntime{attest: prof}
		report, err := attempt.Qualify(context.Background(), rt, baseConfig())
		if err != nil || report.Qualified || rt.seenChecks != 0 {
			t.Fatalf("err=%v qualified=%v seen=%d", err, report.Qualified, rt.seenChecks)
		}
	})
	t.Run("unverified removal marks quarantined", func(t *testing.T) {
		t.Parallel()
		assertQualifyQuarantined(t, func(string) (bool, error) { return false, nil })
	})
	t.Run("verify removed error marks quarantined", func(t *testing.T) {
		t.Parallel()
		assertQualifyQuarantined(t, func(string) (bool, error) { return false, errors.New("daemon lost") })
	})
}

func TestQualifyEmitsRedactedSlogRecords(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	cfg := baseConfig()
	cfg.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
	cfg.SentinelFilePath = "/tmp/host-secret-file-value"
	cfg.ActiveSocketPath = "/run/user/1000/secret-sock"

	rt := passingRuntime()
	origRun := rt.runOutcome
	rt.runOutcome = func(spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
		out, err := origRun(spec)
		out.CleanedUp = false
		return out, err
	}
	rt.verifyRemoved = func(string) (bool, error) { return false, nil }
	if _, err := attempt.Qualify(context.Background(), rt, cfg); err != nil {
		t.Fatalf("Qualify: %v", err)
	}
	rawLogs := buf.String()
	for _, forbidden := range []string{cfg.SentinelFilePath, cfg.ActiveSocketPath} {
		if strings.Contains(rawLogs, forbidden) {
			t.Fatalf("slog leaked sensitive path %q:\n%s", forbidden, rawLogs)
		}
	}
	seenMsgs := map[string]bool{}
	for line := range strings.SplitSeq(strings.TrimSpace(rawLogs), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid slog JSON line %q: %v", line, err)
		}
		msg, _ := rec["msg"].(string)
		seenMsgs[msg] = true
		if qid, _ := rec["qualify_id"].(string); qid != fixedUUID {
			t.Errorf("record %q missing qualify_id=%q: %v", msg, fixedUUID, rec)
		}
	}
	for _, want := range []string{
		attempt.LogQualifyStarted,
		attempt.LogBackendAttested,
		attempt.LogCheckFinished,
		attempt.LogCleanupQuarantined,
		attempt.LogQualifyFinished,
	} {
		if !seenMsgs[want] {
			t.Errorf("missing slog record %q in %v", want, seenMsgs)
		}
	}
}

func TestCheck5ProbeUsesPositionalArgs(t *testing.T) {
	t.Parallel()
	hostileSentinel := "/tmp/dir with space/'; touch /pwned; '"
	hostileSocket := "/run/$(id)/docker.sock"
	cfg := baseConfig()
	cfg.SentinelFilePath = hostileSentinel
	cfg.ActiveSocketPath = hostileSocket

	var captured [][]string
	rt := passingRuntime()
	origRun := rt.runOutcome
	rt.runOutcome = func(spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
		captured = append(captured, slices.Clone(spec.Command))
		return origRun(spec)
	}
	if _, err := attempt.Qualify(context.Background(), rt, cfg); err != nil {
		t.Fatalf("Qualify: %v", err)
	}
	if len(captured) < 4 {
		t.Fatalf("expected at least 4 RunAttempt probes, got %d", len(captured))
	}
	cmd := captured[3] // check 5 (4th RunAttempt call)
	if len(cmd) < 7 || cmd[0] != "sh" || cmd[1] != "-c" || cmd[3] != "_" {
		t.Fatalf("unexpected Check 5 command shape: %q", cmd)
	}
	if strings.Contains(cmd[2], hostileSentinel) || strings.Contains(cmd[2], hostileSocket) {
		t.Fatalf("Check 5 shell script interpolated host path: %q", cmd[2])
	}
	if cmd[4] != hostileSentinel || cmd[5] != hostileSocket || cmd[6] != cfg.SentinelEnvName {
		t.Fatalf("Check 5 positional args = %q, want [%q %q %q]",
			cmd[4:], hostileSentinel, hostileSocket, cfg.SentinelEnvName)
	}
	providerKeys := []string{
		"OPENAI_API_KEY=", "ANTHROPIC_API_KEY=", "GEMINI_API_KEY=", "GOOGLE_API_KEY=",
	}
	for _, providerKey := range providerKeys {
		if !strings.Contains(cmd[2], providerKey) {
			t.Errorf("Check 5 script missing provider key check %q", providerKey)
		}
	}
}

func assertAllProbesFailWithReason(t *testing.T, rt *fakeRuntime, wantReason string) {
	t.Helper()
	report, err := attempt.Qualify(context.Background(), rt, baseConfig())
	if err != nil {
		t.Fatalf("Qualify: %v", err)
	}
	if report.Qualified {
		t.Fatalf("Qualified = true, want false")
	}
	for _, chk := range report.Checks[1:] {
		if chk.Passed || chk.Reason != wantReason {
			t.Errorf("check %q = {Passed:%v Reason:%q}, want Passed=false Reason=%q",
				chk.Name, chk.Passed, chk.Reason, wantReason)
		}
	}
}

func TestQualifyMapsImageNotPresentAndPreRunError(t *testing.T) {
	t.Parallel()
	t.Run("ErrImageNotPresent fails all probes with image_not_present and never vacuously passes", func(t *testing.T) {
		t.Parallel()
		rt := &fakeRuntime{
			attest: qualifiedProfile(),
			runOutcome: func(_ attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
				return attempt.AttemptOutcome{ExitCode: 125, CleanedUp: true}, attempt.ErrImageNotPresent
			},
			cancelOutcome: func(_ attempt.AttemptSpec, _ string) (attempt.AttemptOutcome, error) {
				return attempt.AttemptOutcome{ExitCode: 125, CleanedUp: true}, attempt.ErrImageNotPresent
			},
		}
		assertAllProbesFailWithReason(t, rt, attempt.ReasonImageNotPresent)
	})

	t.Run("pre-run error reports runtime_error not quarantined", func(t *testing.T) {
		t.Parallel()
		rt := &fakeRuntime{
			attest: qualifiedProfile(),
			runOutcome: func(_ attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
				return attempt.AttemptOutcome{}, errors.New("pre-run validation error")
			},
			cancelOutcome: func(_ attempt.AttemptSpec, _ string) (attempt.AttemptOutcome, error) {
				return attempt.AttemptOutcome{}, errors.New("pre-run validation error")
			},
		}
		assertAllProbesFailWithReason(t, rt, attempt.ReasonRuntimeError)
	})
}

func TestValidateUUIDv4AndAttemptSpec(t *testing.T) {
	t.Parallel()
	uuidCases := []struct {
		name    string
		id      string
		wantErr bool
	}{
		{name: "valid v4", id: fixedUUID, wantErr: false},
		{name: "too short", id: "11111111-2222-4333-8444", wantErr: true},
		{name: "missing hyphen", id: "1111111102222-4333-8444-555555555555", wantErr: true},
		{name: "uppercase hex", id: "11111111-2222-4333-8444-55555555555A", wantErr: true},
		{name: "wrong version", id: "11111111-2222-1333-8444-555555555555", wantErr: true},
		{name: "wrong variant", id: "11111111-2222-4333-c444-555555555555", wantErr: true},
	}
	for _, tc := range uuidCases {
		t.Run("uuid/"+tc.name, func(t *testing.T) {
			t.Parallel()
			if err := attempt.ValidateUUIDv4(tc.id); (err != nil) != tc.wantErr {
				t.Fatalf("ValidateUUIDv4(%q) err = %v, wantErr = %v", tc.id, err, tc.wantErr)
			}
		})
	}

	valid := attempt.AttemptSpec{
		AttemptID:    fixedUUID,
		ImageDigest:  validImage,
		Command:      []string{"true"},
		ScratchLimit: attempt.DefaultScratchLimit,
		PIDsLimit:    attempt.DefaultPIDsLimit,
		MemoryLimit:  attempt.DefaultMemoryLimit,
		CPUsLimit:    attempt.DefaultCPUsLimit,
		NofileLimit:  attempt.DefaultNofileLimit,
		Timeout:      attempt.DefaultQualifyTimeout,
	}
	if err := attempt.ValidateAttemptSpec(valid); err != nil {
		t.Fatalf("valid AttemptSpec rejected: %v", err)
	}
	specCases := []struct {
		name   string
		mutate func(*attempt.AttemptSpec)
	}{
		{name: "empty command", mutate: func(s *attempt.AttemptSpec) { s.Command = nil }},
		{name: "zero pids", mutate: func(s *attempt.AttemptSpec) { s.PIDsLimit = 0 }},
		{name: "too many pids", mutate: func(s *attempt.AttemptSpec) { s.PIDsLimit = attempt.MaxPIDsLimit + 1 }},
		{name: "bad scratch unit", mutate: func(s *attempt.AttemptSpec) { s.ScratchLimit = "64x" }},
		{name: "leading zero memory", mutate: func(s *attempt.AttemptSpec) { s.MemoryLimit = "0256m" }},
		{name: "zero cpus", mutate: func(s *attempt.AttemptSpec) { s.CPUsLimit = "0" }},
		{name: "hard less than soft nofile", mutate: func(s *attempt.AttemptSpec) { s.NofileLimit = "512:256" }},
		{name: "timeout too low", mutate: func(s *attempt.AttemptSpec) { s.Timeout = time.Second }},
	}
	for _, tc := range specCases {
		t.Run("spec/"+tc.name, func(t *testing.T) {
			t.Parallel()
			spec := valid
			tc.mutate(&spec)
			if err := attempt.ValidateAttemptSpec(spec); err == nil {
				t.Fatalf("ValidateAttemptSpec(%s) succeeded, want error", tc.name)
			}
		})
	}
}

func assertProcStatusRejected(t *testing.T, name, stdout string) {
	t.Helper()
	rt := passingRuntime()
	call := 0
	origRun := rt.runOutcome
	rt.runOutcome = func(spec attempt.AttemptSpec) (attempt.AttemptOutcome, error) {
		call++
		if call == 5 {
			return attempt.AttemptOutcome{
				ExitCode: 0, Stdout: stdout, Category: attempt.OutcomeOK, CleanedUp: true,
			}, nil
		}
		return origRun(spec)
	}
	rep, err := attempt.Qualify(context.Background(), rt, baseConfig())
	if err != nil {
		t.Fatalf("Qualify: %v", err)
	}
	if rep.Qualified {
		t.Fatalf("Qualified = true for %s, want false", name)
	}
}

func TestQualifyRejectsInvalidConfigAndStrictProcStatusNegatives(t *testing.T) {
	t.Parallel()
	if _, err := attempt.Qualify(context.Background(), nil, baseConfig()); err == nil {
		t.Fatal("Qualify(nil runtime) succeeded, want error")
	}
	cfgCases := []struct {
		name   string
		mutate func(*attempt.QualifyConfig)
	}{
		{name: "bad image", mutate: func(c *attempt.QualifyConfig) { c.ImageDigest = "alpine:latest" }},
		{name: "bad timeout", mutate: func(c *attempt.QualifyConfig) { c.Timeout = time.Second }},
		{name: "nil now", mutate: func(c *attempt.QualifyConfig) { c.Now = nil }},
		{name: "nil new_id", mutate: func(c *attempt.QualifyConfig) { c.NewID = nil }},
		{name: "bad sentinel env name", mutate: func(c *attempt.QualifyConfig) { c.SentinelEnvName = "bad-name;rm" }},
	}
	for _, tc := range cfgCases {
		t.Run("cfg/"+tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := baseConfig()
			tc.mutate(&cfg)
			if _, err := attempt.Qualify(context.Background(), passingRuntime(), cfg); err == nil {
				t.Fatalf("Qualify(%s) succeeded, want error", tc.name)
			}
		})
	}

	procCases := []struct {
		name   string
		stdout string
	}{
		{name: "non-zero CapEff", stdout: "CapEff:\t0000000000000001\nNoNewPrivs:\t1\nSeccomp:\t2\n"},
		{name: "NoNewPrivs zero", stdout: "CapEff:\t0000000000000000\nNoNewPrivs:\t0\nSeccomp:\t2\n"},
		{name: "Seccomp zero", stdout: "CapEff:\t0000000000000000\nNoNewPrivs:\t1\nSeccomp:\t0\n"},
	}
	for _, tc := range procCases {
		t.Run("proc/"+tc.name, func(t *testing.T) {
			t.Parallel()
			assertProcStatusRejected(t, tc.name, tc.stdout)
		})
	}
}
