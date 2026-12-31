package l1_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planApprovalDigestA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	planApprovalDigestB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	planApprovalBaseRev = "0123456789abcdef0123456789abcdef01234567"
)

func validPlanApprovalJSON() string {
	return `{"run_id":"run-1","trace_id":"run-1","replay_request_id":"replay-1",` +
		`"request_id":"request-1","plan_digest":"` + planApprovalDigestA + `",` +
		`"validation_digest":"` + planApprovalDigestB + `","repository_id":"portal/docs",` +
		`"portal_generation":2,"base_revision":"` + planApprovalBaseRev + `",` +
		`"approval_grant_id":"grant-1","approved_by":"uid:1000",` +
		`"approved_at":"2026-12-20T10:00:00.000Z","outcome":"approved","via":"cli"}`
}

func TestPlanApprovalStatePayloadFields(t *testing.T) {
	raw := validPlanApprovalJSON()
	want := l1.PlanApprovalState{
		RunID: leaf.RunID("run-1"), TraceID: "run-1", ReplayRequestID: "replay-1",
		RequestID: leaf.RequestID("request-1"), PlanDigest: leaf.Digest(planApprovalDigestA),
		ValidationDigest: leaf.Digest(planApprovalDigestB), RepositoryID: leaf.ResourceID("portal/docs"),
		PortalGeneration: 2, BaseRevision: planApprovalBaseRev, ApprovalGrantID: leaf.GrantID("grant-1"),
		ApprovedBy: leaf.SubjectID("uid:1000"), ApprovedAt: "2026-12-20T10:00:00.000Z",
		Outcome: "approved", Via: "cli",
	}
	got, err := l1.DecodePlanApprovalState([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("decoded state = %+v, want %+v", got, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != raw {
		t.Fatalf("encoded state = %s, want the exact 14-key order\nwant %s", encoded, raw)
	}
	decoded, err := l1.DecodePlanApprovalState(encoded, schemas.DefaultLimits())
	if err != nil || decoded != want {
		t.Fatalf("round-trip = %+v, %v; want %+v", decoded, err, want)
	}

	replace := func(old, replacement string) string {
		return strings.Replace(raw, old, replacement, 1)
	}
	tests := []struct {
		name string
		raw  string
	}{
		{name: "trace mismatch", raw: replace(`"trace_id":"run-1"`, `"trace_id":"run-2"`)},
		{
			name: "invalid run id",
			raw: replace(
				`"run_id":"run-1","trace_id":"run-1"`, `"run_id":" ","trace_id":" "`,
			),
		},
		{name: "invalid plan digest", raw: replace(planApprovalDigestA, "abc")},
		{name: "uppercase validation digest", raw: replace(planApprovalDigestB, strings.ToUpper(planApprovalDigestB))},
		{name: "empty replay request", raw: replace(`"replay_request_id":"replay-1"`, `"replay_request_id":""`)},
		{name: "empty request", raw: replace(`"request_id":"request-1"`, `"request_id":""`)},
		{name: "empty repository", raw: replace(`"repository_id":"portal/docs"`, `"repository_id":""`)},
		{name: "zero generation", raw: replace(`"portal_generation":2`, `"portal_generation":0`)},
		{name: "negative generation", raw: replace(`"portal_generation":2`, `"portal_generation":-1`)},
		{name: "fractional generation", raw: replace(`"portal_generation":2`, `"portal_generation":1.5`)},
		{name: "empty base revision", raw: replace(`"base_revision":"`+planApprovalBaseRev+`"`, `"base_revision":""`)},
		{
			name: "overlong base revision",
			raw: replace(
				`"base_revision":"`+planApprovalBaseRev+`"`,
				`"base_revision":"`+strings.Repeat("a", 129)+`"`,
			),
		},
		{name: "empty grant id", raw: replace(`"approval_grant_id":"grant-1"`, `"approval_grant_id":""`)},
		{name: "empty subject", raw: replace(`"approved_by":"uid:1000"`, `"approved_by":""`)},
		{
			name: "invalid timestamp offset",
			raw:  replace(`"approved_at":"2026-12-20T10:00:00.000Z"`, `"approved_at":"2026-12-20T10:00:00.000+01:00"`),
		},
		{
			name: "invalid timestamp seconds",
			raw:  replace(`"approved_at":"2026-12-20T10:00:00.000Z"`, `"approved_at":"2026-12-20T10:00:00Z"`),
		},
		{name: "invalid outcome", raw: replace(`"outcome":"approved"`, `"outcome":"pending"`)},
		{name: "invalid via", raw: replace(`"via":"cli"`, `"via":"api"`)},
		{name: "unknown key", raw: replace(`,"via":"cli"}`, `,"via":"cli","extra":true}`)},
		{name: "missing key", raw: replace(`,"via":"cli"`, ``)},
		{name: "duplicate key", raw: replace(`"via":"cli"`, `"via":"cli","via":"cli"`)},
		{name: "wrong type", raw: replace(`"run_id":"run-1"`, `"run_id":123`)},
		{name: "array payload", raw: `[]`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, decodeErr := l1.DecodePlanApprovalState([]byte(test.raw), schemas.DefaultLimits()); decodeErr == nil {
				t.Fatalf("payload was accepted: %s", test.raw)
			}
		})
	}
}

func TestDecodePortalSubmissionStateStrict(t *testing.T) {
	raw := `{"alias":"docs","generation":2,"grant_id":"grant-1",` +
		`"expires_at":"2026-12-20T10:00:00.123456789Z","file_sha256":"` + planApprovalDigestA + `",` +
		`"created":"2026-12-20T09:00:00Z","peer_uid":1000,"request_id":"request-1","trace_id":"trace-1"}`
	got, err := l1.DecodePortalSubmissionState([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	assertPortalSubmissionDecoded(t, got)
	withBase := strings.TrimSuffix(raw, "}") + `,"submitted_base_sha":"` + planApprovalBaseRev + `"}`
	based, err := l1.DecodePortalSubmissionState([]byte(withBase), schemas.DefaultLimits())
	if err != nil || based.SubmittedBaseSHA != planApprovalBaseRev {
		t.Fatalf("submitted base submission = %+v, %v", based, err)
	}
	for _, badBase := range []string{"abc", strings.Repeat("0", 40), strings.ToUpper(planApprovalBaseRev)} {
		bad := strings.TrimSuffix(raw, "}") + `,"submitted_base_sha":"` + badBase + `"}`
		if _, decodeErr := l1.DecodePortalSubmissionState([]byte(bad), schemas.DefaultLimits()); decodeErr == nil {
			t.Errorf("submitted_base_sha %q was accepted", badBase)
		}
	}
	portalOnly := strings.Replace(raw, `"alias":"docs"`, `"portal":"docs"`, 1)
	normalized, err := l1.DecodePortalSubmissionState([]byte(portalOnly), schemas.DefaultLimits())
	if err != nil || normalized.Alias != "docs" || normalized.Portal != "docs" {
		t.Fatalf("portal-only submission = %+v, %v", normalized, err)
	}

	replace := func(old, replacement string) string {
		return strings.Replace(raw, old, replacement, 1)
	}
	tests := []struct {
		name string
		raw  string
	}{
		{name: "unknown key", raw: replace(`,"trace_id":"trace-1"}`, `,"trace_id":"trace-1","extra":true}`)},
		{name: "duplicate alias", raw: replace(`"alias":"docs"`, `"alias":"docs","alias":"docs"`)},
		{
			name: "mismatched alias portal",
			raw:  replace(`"alias":"docs"`, `"alias":"docs","portal":"other"`),
		},
		{name: "missing alias and portal", raw: replace(`"alias":"docs",`, ``)},
		{name: "zero generation", raw: replace(`"generation":2`, `"generation":0`)},
		{name: "negative generation", raw: replace(`"generation":2`, `"generation":-1`)},
		{name: "fractional generation", raw: replace(`"generation":2`, `"generation":1.5`)},
		{name: "invalid expiry", raw: replace(`"2026-12-20T10:00:00.123456789Z"`, `"not-a-time"`)},
		{name: "zero expiry", raw: replace(`"2026-12-20T10:00:00.123456789Z"`, `"0001-01-01T00:00:00Z"`)},
		{name: "short digest", raw: replace(planApprovalDigestA, "abc")},
		{name: "uppercase digest", raw: replace(planApprovalDigestA, strings.ToUpper(planApprovalDigestA))},
		{name: "empty grant id", raw: replace(`"grant_id":"grant-1"`, `"grant_id":""`)},
		{name: "negative peer uid", raw: replace(`"peer_uid":1000`, `"peer_uid":-1`)},
		{name: "overflow peer uid", raw: replace(`"peer_uid":1000`, `"peer_uid":4294967296`)},
		{name: "fractional peer uid", raw: replace(`"peer_uid":1000`, `"peer_uid":1.5`)},
		{name: "string peer uid", raw: replace(`"peer_uid":1000`, `"peer_uid":"1000"`)},
		{name: "empty request id", raw: replace(`"request_id":"request-1"`, `"request_id":""`)},
		{name: "empty trace id", raw: replace(`"trace_id":"trace-1"`, `"trace_id":""`)},
		{
			name: "invalid UTF-8 alias",
			raw: strings.Replace(
				raw, `"alias":"docs"`, "\"alias\":\"docs\xff\"", 1,
			),
		},
		{name: "leading padded alias", raw: replace(`"alias":"docs"`, `"alias":" docs"`)},
		{name: "trailing padded alias", raw: replace(`"alias":"docs"`, `"alias":"docs "`)},
		{name: "control alias", raw: replace(`"alias":"docs"`, `"alias":"docs\n"`)},
		{name: "null payload", raw: `null`},
		{name: "array payload", raw: `[]`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, decodeErr := l1.DecodePortalSubmissionState(
				[]byte(test.raw), schemas.DefaultLimits(),
			); decodeErr == nil {
				t.Fatalf("payload was accepted: %s", test.raw)
			}
		})
	}
}

func assertPortalSubmissionDecoded(t *testing.T, got l1.PortalSubmissionState) {
	t.Helper()
	if got.Alias != "docs" || got.Portal != "" {
		t.Errorf("submission alias/portal = %q/%q", got.Alias, got.Portal)
	}
	if got.Generation != 2 || got.GrantID != "grant-1" {
		t.Errorf("submission generation/grant = %d/%q", got.Generation, got.GrantID)
	}
	wantExpiry := time.Date(2026, 12, 20, 10, 0, 0, 123456789, time.UTC)
	if !got.ExpiresAt.Equal(wantExpiry) {
		t.Errorf("submission expires_at = %v, want %v", got.ExpiresAt, wantExpiry)
	}
	if got.FileSHA256 != leaf.Digest(planApprovalDigestA) || got.Created != "2026-12-20T09:00:00Z" {
		t.Errorf("submission digest/created = %q/%q", got.FileSHA256, got.Created)
	}
	if got.PeerUID == nil || *got.PeerUID != 1000 {
		t.Errorf("submission peer_uid = %v, want 1000", got.PeerUID)
	}
	if got.RequestID != "request-1" || got.TraceID != "trace-1" {
		t.Errorf("submission request/trace = %q/%q", got.RequestID, got.TraceID)
	}
}
