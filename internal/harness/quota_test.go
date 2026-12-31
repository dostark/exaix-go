package harness_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/schemas"
)

func testQuotaSignals() schemas.HarnessQuotaSignals {
	return schemas.HarnessQuotaSignals{
		ExitCodes:         []int{75},
		JSONErrorTypes:    []string{"quota_exceeded", "rate_limit_exceeded"},
		StderrFooterRegex: []string{`(?i)5-hour quota exceeded`, `(?i)usage limit reached`},
	}
}

func TestDetectQuotaWallIgnoresStdoutHTTP429(t *testing.T) {
	t.Parallel()

	signals := testQuotaSignals()
	cases := []struct {
		name string
		res  harness.ExecuteResult
	}{
		{
			name: "unit test stdout HTTP 429 with exit 1",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stdout:   "FAIL TestClient: HTTP 429 rate limit exceeded\nquota_exceeded\n5-hour quota exceeded\n",
				Stderr:   "exit status 1\n",
			},
		},
		{
			name: "stdout json error object is ignored",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stdout:   `{"error":{"type":"quota_exceeded","message":"from test fixture"}}`,
				Stderr:   "test failed",
			},
		},
		{
			name: "stderr footer with zero exit code does not trigger",
			res: harness.ExecuteResult{
				ExitCode: 0,
				Stderr:   "5-hour quota exceeded",
			},
		},
		{
			name: "SSE leak abort never triggers quota detection",
			res: harness.ExecuteResult{
				ExitCode:        75,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded",
				Stderr:          "5-hour quota exceeded",
				LeakAborted:     true,
				LeakReason:      "delta_split_secret",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := harness.DetectQuotaWall(signals, tc.res)
			if got.Matched {
				t.Fatalf("DetectQuotaWall() = %+v, want Matched=false", got)
			}
		})
	}
}

func TestDetectQuotaWallStructuredACPError(t *testing.T) {
	t.Parallel()

	signals := testQuotaSignals()
	cases := []struct {
		name       string
		res        harness.ExecuteResult
		wantMatch  bool
		wantSource harness.QuotaMatchSource
	}{
		{
			name: "ACP error message matches json_error_types",
			res: harness.ExecuteResult{
				ExitCode:        0,
				ACPErrorCode:    -32000,
				ACPErrorMessage: "quota_exceeded: 5-hour subscription window exhausted",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchACPJSONError,
		},
		{
			name: "ACP error message JSON payload matches json_error_types",
			res: harness.ExecuteResult{
				ExitCode:        1,
				ACPErrorCode:    -32001,
				ACPErrorMessage: `{"error":{"type":"rate_limit_exceeded"}}`,
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchACPJSONError,
		},
		{
			name: "non-matching ACP error does not trigger",
			res: harness.ExecuteResult{
				ExitCode:        1,
				ACPErrorCode:    -32602,
				ACPErrorMessage: "invalid params",
			},
			wantMatch:  false,
			wantSource: harness.QuotaMatchNone,
		},
		{
			name: "stderr footer regex with non-zero exit triggers",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   "some preamble\nError: 5-hour quota exceeded\n",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchStderrFooter,
		},
		{
			name: "configured exit code triggers",
			res: harness.ExecuteResult{
				ExitCode: 75,
				Stderr:   "temporary failure",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchExitCode,
		},
		{
			name: "stderr JSON error line matches json_error_types",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   "warn: retrying\n{\"error\":{\"type\":\"quota_exceeded\",\"code\":\"limit\"}}\n",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchACPJSONError,
		},
		{
			name: "stderr JSON top-level type matches json_error_types",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   "{\"type\":\"rate_limit_exceeded\"}\n",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchACPJSONError,
		},
		{
			name: "stderr signal before 4096-byte footer window is truncated and ignored",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   "Error: 5-hour quota exceeded\n" + strings.Repeat("x", 4200),
			},
			wantMatch:  false,
			wantSource: harness.QuotaMatchNone,
		},
		{
			name: "stderr signal within 4096-byte footer window matches",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   strings.Repeat("x", 4200) + "\nError: 5-hour quota exceeded\n",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchStderrFooter,
		},
		{
			name: "stderr signal before 32-line footer window is truncated and ignored",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   "{\"error\":{\"type\":\"quota_exceeded\"}}\n" + strings.Repeat("benign line\n", 35),
			},
			wantMatch:  false,
			wantSource: harness.QuotaMatchNone,
		},
		{
			name: "stderr signal within 32-line footer window matches",
			res: harness.ExecuteResult{
				ExitCode: 1,
				Stderr:   strings.Repeat("benign line\n", 35) + "{\"error\":{\"type\":\"quota_exceeded\"}}\n",
			},
			wantMatch:  true,
			wantSource: harness.QuotaMatchACPJSONError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := harness.DetectQuotaWall(signals, tc.res)
			if got.Matched != tc.wantMatch || got.Source != tc.wantSource {
				t.Fatalf("DetectQuotaWall() = %+v, want Matched=%v Source=%q",
					got, tc.wantMatch, tc.wantSource)
			}
		})
	}
}

func makeTestManifest(id string) schemas.HarnessManifest {
	return schemas.HarnessManifest{
		SchemaVersion:  schemas.HarnessManifestSchemaVersion,
		ID:             id,
		Kind:           schemas.HarnessKindCLIDelegate,
		Transport:      schemas.HarnessTransportACP,
		IsolationMode:  schemas.HarnessIsolationModeHostDelegateOptIn,
		Binary:         id + "-bin",
		PromptDelivery: schemas.HarnessPromptDeliveryACPSession,
		MemoryBridge:   schemas.HarnessMemoryBridge{EphemeralHome: true},
		BillingMode:    schemas.HarnessBillingModeSubscription,
	}
}

func assertAllowedHop(t *testing.T, got harness.FailoverDecision, wantID string, wantCount int) {
	t.Helper()
	if !got.Allowed || got.Exhausted || got.NextHarness == nil || got.NextHarness.ID != wantID {
		t.Fatalf("decision = %+v, want Allowed to %s", got, wantID)
	}
	if got.NextCount != wantCount {
		t.Fatalf("NextCount = %d, want %d", got.NextCount, wantCount)
	}
}

func assertDeniedHop(t *testing.T, got harness.FailoverDecision, wantReason string) {
	t.Helper()
	if got.Allowed || !got.Exhausted || got.NextHarness != nil {
		t.Fatalf("decision = %+v, want denied and exhausted", got)
	}
	if got.Reason != wantReason {
		t.Fatalf("Reason = %q, want %q", got.Reason, wantReason)
	}
}

func TestDecideFailoverCapsAtTwoHops(t *testing.T) {
	t.Parallel()

	fallbacks := []schemas.HarnessManifest{
		makeTestManifest("harness-b"),
		makeTestManifest("harness-c"),
		makeTestManifest("harness-d"),
	}

	hop1 := harness.DecideFailover("harness-a", 0, nil, fallbacks)
	assertAllowedHop(t, hop1, "harness-b", 1)

	hop2 := harness.DecideFailover("harness-b", hop1.NextCount, hop1.TriedHarnesses, fallbacks)
	assertAllowedHop(t, hop2, "harness-c", 2)

	hop3 := harness.DecideFailover("harness-c", hop2.NextCount, hop2.TriedHarnesses, fallbacks)
	assertDeniedHop(t, hop3, harness.FailoverReasonHopsExhausted)

	noFallback := harness.DecideFailover("harness-a", 0, nil, nil)
	assertDeniedHop(t, noFallback, harness.FailoverReasonNoFallback)

	negative := harness.DecideFailover("harness-a", -1, nil, fallbacks)
	if negative.Allowed {
		t.Fatalf("negative failover count must fail closed, got %+v", negative)
	}
}

func TestBuildHandoverPacketPreservesFieldsAndEnforces32KiB(t *testing.T) {
	t.Parallel()

	in := harness.HandoverPacketInput{
		RunID:              "run-270-step4",
		TraceID:            "trace-270-step4",
		HandoverSeq:        1,
		FailoverCount:      1,
		TriedHarnesses:     []string{"harness-a"},
		QuestionRoundCount: 1,
		Trigger:            schemas.HandoverTriggerQuotaExceeded,
		FromHarness:        "harness-a",
		ToHarness:          "harness-b",
		Tier:               "coder",
		SensitivityTaint:   schemas.HandoverTaintNone,
		Goal:               "Implement Step 4 handover",
		FrozenPlanDigest:   strings.Repeat("a", 64),
		Changes: []l0.TreeChange{
			{Path: "b.go", Op: l0.TreeChangeModify},
			{Path: "a.go", Op: l0.TreeChangeCreate},
		},
		SteeringDirectives: []schemas.HandoverSteeringDirective{
			{Seq: 1, Actor: "operator", Directive: "Keep changes minimal"},
		},
		ReviewAnnotations: []schemas.HandoverReviewAnnotation{
			{File: "a.go", Line: 12, Comment: "Check nil guard", Author: "reviewer"},
		},
		LatestEvidenceTail: strings.Repeat("x", schemas.MaxHandoverPacketBytes),
	}

	pkt, raw, err := harness.BuildHandoverPacket(in)
	if err != nil {
		t.Fatalf("BuildHandoverPacket: %v", err)
	}
	if len(raw) > schemas.MaxHandoverPacketBytes {
		t.Fatalf("encoded length = %d, exceeds %d", len(raw), schemas.MaxHandoverPacketBytes)
	}
	decoded, err := schemas.DecodeHandoverPacket(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeHandoverPacket: %v", err)
	}
	assertHandoverPacketPreserved(t, pkt, decoded)

	// Irrecoverably oversized Goal must fail with ValidationError.
	oversized := in
	oversized.Goal = strings.Repeat("g", schemas.MaxHandoverPacketBytes+1024)
	if _, _, sizeErr := harness.BuildHandoverPacket(oversized); sizeErr == nil {
		t.Fatalf("expected error for irrecoverably oversized handover packet")
	} else if _, ok := errors.AsType[*schemas.ValidationError](sizeErr); !ok {
		t.Fatalf("expected *schemas.ValidationError, got %T: %v", sizeErr, sizeErr)
	}
}

func assertHandoverPacketPreserved(t *testing.T, pkt, decoded schemas.HandoverPacket) {
	t.Helper()
	if decoded.FailoverCount != 1 || len(decoded.TriedHarnesses) != 1 || decoded.TriedHarnesses[0] != "harness-a" {
		t.Fatalf("decoded failover fields = %+v", decoded)
	}
	if len(decoded.SteeringDirectives) != 1 || decoded.SteeringDirectives[0].Directive != "Keep changes minimal" {
		t.Fatalf("steering_directives lost: %+v", decoded.SteeringDirectives)
	}
	if len(decoded.ReviewAnnotations) != 1 || decoded.ReviewAnnotations[0].Comment != "Check nil guard" {
		t.Fatalf("review_annotations lost: %+v", decoded.ReviewAnnotations)
	}
	if len(pkt.WorkspaceSnapshot.DirtyFiles) != 2 || pkt.WorkspaceSnapshot.DirtyFiles[0] != "a.go" {
		t.Fatalf("DirtyFiles = %v, want [a.go b.go]", pkt.WorkspaceSnapshot.DirtyFiles)
	}
	if !strings.Contains(pkt.WorkspaceSnapshot.DiffStat, "2 files changed") {
		t.Fatalf("DiffStat = %q, want 2 files changed", pkt.WorkspaceSnapshot.DiffStat)
	}
}
