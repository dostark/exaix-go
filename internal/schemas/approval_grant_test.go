package schemas

import (
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	approvalDigestA = leaf.Digest("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	approvalDigestB = leaf.Digest("fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210")
)

func approvalGrantV2JSON() string {
	return `{"schema_version":2,"grant_id":"grant-1","operation_id":"op-1",` +
		`"approval_receipt_id":"123e4567-e89b-42d3-a456-426614174000",` +
		`"requirement_id":"123e4567-e89b-42d3-a456-426614174001",` +
		`"approver_subject_id":"user-2","tenant_id":"tenant-a","resource_id":"repo-1",` +
		`"policy_revision":"rev-3","content_digest":"` + string(approvalDigestA) + `",` +
		`"expires_at":"2026-02-01T00:00:00Z","plan_digest":"` + string(approvalDigestA) + `",` +
		`"validation_digest":"` + string(approvalDigestB) + `",` +
		`"repository_id":"portal/docs","portal_generation":3,"base_revision":"base-sha"}`
}

func validV2Grant() ApprovalGrant {
	return ApprovalGrant{
		GrantID: "grant-1", OperationID: "op-1",
		ApprovalReceiptID: "123e4567-e89b-42d3-a456-426614174000",
		RequirementID:     "123e4567-e89b-42d3-a456-426614174001",
		ApproverSubjectID: "user-2", TenantID: "tenant-a", ResourceID: "repo-1",
		PolicyRevision: "rev-3", ContentDigest: approvalDigestA, ExpiresAt: "2026-02-01T00:00:00Z",
		PlanDigest: approvalDigestA, ValidationDigest: approvalDigestB,
		RepositoryID: "portal/docs", PortalGeneration: 3, BaseRevision: "base-sha",
	}
}

func TestApprovalGrantV2RequiresBindingFields(t *testing.T) {
	t.Parallel()
	grant, err := DecodeApprovalGrant([]byte(approvalGrantV2JSON()), DefaultLimits())
	if err != nil {
		t.Fatalf("v2 decode: %v", err)
	}
	if want := validV2Grant(); grant != want {
		t.Fatalf("v2 grant = %+v, want %+v", grant, want)
	}
	v1, err := DecodeApprovalGrant([]byte(grantJSON("")), DefaultLimits())
	if err != nil {
		t.Fatalf("v1 decode: %v", err)
	}
	if v1.PlanDigest != "" || v1.ValidationDigest != "" || v1.RepositoryID != "" ||
		v1.PortalGeneration != 0 || v1.BaseRevision != "" {
		t.Fatalf("v1 extended fields = %+v, want zero values", v1)
	}
	for _, tc := range []struct {
		name string
		doc  string
	}{
		{"missing plan digest", dropStringField(approvalGrantV2JSON(), "plan_digest")},
		{"missing validation digest", dropStringField(approvalGrantV2JSON(), "validation_digest")},
		{"missing repository id", dropStringField(approvalGrantV2JSON(), "repository_id")},
		{"missing portal generation", strings.Replace(
			approvalGrantV2JSON(), `,"portal_generation":3`, "", 1,
		)},
		{"missing base revision", dropStringField(approvalGrantV2JSON(), "base_revision")},
		{"missing v2 old key", dropStringField(approvalGrantV2JSON(), "grant_id")},
		{"unknown v2 key", strings.Replace(approvalGrantV2JSON(), "}", `,"extra":1}`, 1)},
		{"v1 with v2 key", grantJSON(`,"plan_digest":"` + string(approvalDigestA) + `"`)},
		{"unknown version", strings.Replace(approvalGrantV2JSON(), `"schema_version":2`, `"schema_version":3`, 1)},
		{"version zero", strings.Replace(approvalGrantV2JSON(), `"schema_version":2`, `"schema_version":0`, 1)},
		{"fractional version", strings.Replace(
			approvalGrantV2JSON(), `"schema_version":2`, `"schema_version":2.5`, 1,
		)},
		{"string version", strings.Replace(
			approvalGrantV2JSON(), `"schema_version":2`, `"schema_version":"2"`, 1,
		)},
		{"missing version", strings.Replace(approvalGrantV2JSON(), `"schema_version":2,`, "", 1)},
		{"zero generation", strings.Replace(
			approvalGrantV2JSON(), `"portal_generation":3`, `"portal_generation":0`, 1,
		)},
		{"negative generation", strings.Replace(
			approvalGrantV2JSON(), `"portal_generation":3`, `"portal_generation":-1`, 1,
		)},
		{"fractional generation", strings.Replace(
			approvalGrantV2JSON(), `"portal_generation":3`, `"portal_generation":3.5`, 1,
		)},
		{"string generation", strings.Replace(
			approvalGrantV2JSON(), `"portal_generation":3`, `"portal_generation":"3"`, 1,
		)},
		{"malformed plan digest", strings.Replace(
			approvalGrantV2JSON(), `"plan_digest":"`+string(approvalDigestA)+`"`,
			`"plan_digest":"bad"`, 1,
		)},
		{"empty plan digest", strings.Replace(
			approvalGrantV2JSON(), `"plan_digest":"`+string(approvalDigestA)+`"`,
			`"plan_digest":""`, 1,
		)},
		{"malformed validation digest", strings.Replace(
			approvalGrantV2JSON(), `"validation_digest":"`+string(approvalDigestB)+`"`,
			`"validation_digest":"bad"`, 1,
		)},
		{"malformed content digest", strings.Replace(
			approvalGrantV2JSON(), `"content_digest":"`+string(approvalDigestA)+`"`,
			`"content_digest":"bad"`, 1,
		)},
		{"invalid repository id", strings.Replace(
			approvalGrantV2JSON(), `"repository_id":"portal/docs"`, `"repository_id":" "`, 1,
		)},
		{"empty repository id", strings.Replace(
			approvalGrantV2JSON(), `"repository_id":"portal/docs"`, `"repository_id":""`, 1,
		)},
		{"empty base revision", strings.Replace(
			approvalGrantV2JSON(), `"base_revision":"base-sha"`, `"base_revision":""`, 1,
		)},
		{"over-bound base revision", strings.Replace(
			approvalGrantV2JSON(), `"base_revision":"base-sha"`,
			`"base_revision":"`+strings.Repeat("a", 129)+`"`, 1,
		)},
		{"duplicate key", strings.Replace(
			approvalGrantV2JSON(), `,"base_revision":"base-sha"`,
			`,"base_revision":"base-sha","grant_id":"grant-1"`, 1,
		)},
	} {
		if _, err := DecodeApprovalGrant([]byte(tc.doc), DefaultLimits()); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	if _, err := EncodeApprovalGrant(v1); err == nil {
		t.Fatal("a decoded v1 grant was encoded as v2")
	}
}

func TestEncodeApprovalGrantCanonicalOrder(t *testing.T) {
	t.Parallel()
	grant, encoded := mustEncodeCanonicalGrant(t)
	if string(encoded) != approvalGrantV2JSON() {
		t.Fatalf("encoded bytes = %s, want %s", encoded, approvalGrantV2JSON())
	}
	assertApprovalGrantKeyOrder(t, encoded)
	assertApprovalGrantEncodeDeterministic(t, grant, encoded)
	assertApprovalGrantFieldChanges(t, grant, encoded)
	assertApprovalGrantMalformedRefuses(t, grant)
}

func mustEncodeCanonicalGrant(t *testing.T) (grant ApprovalGrant, encoded []byte) {
	t.Helper()
	var err error
	grant, err = DecodeApprovalGrant([]byte(approvalGrantV2JSON()), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = EncodeApprovalGrant(grant)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return grant, encoded
}

func assertApprovalGrantKeyOrder(t *testing.T, encoded []byte) {
	t.Helper()
	wantOrder := []string{
		"schema_version", "grant_id", "operation_id", "approval_receipt_id", "requirement_id",
		"approver_subject_id", "tenant_id", "resource_id", "policy_revision", "content_digest",
		"expires_at", "plan_digest", "validation_digest", "repository_id", "portal_generation",
		"base_revision",
	}
	last := -1
	for _, key := range wantOrder {
		at := strings.Index(string(encoded), `"`+key+`"`)
		if at < 0 || at <= last {
			t.Fatalf("key %q at %d after %d in %s", key, at, last, encoded)
		}
		last = at
	}
}

func assertApprovalGrantEncodeDeterministic(t *testing.T, grant ApprovalGrant, encoded []byte) {
	t.Helper()
	again, err := EncodeApprovalGrant(grant)
	if err != nil || string(again) != string(encoded) {
		t.Fatalf("encode is not deterministic: %v", err)
	}
}

func assertApprovalGrantFieldChanges(t *testing.T, grant ApprovalGrant, encoded []byte) {
	t.Helper()
	for _, tc := range []struct {
		name   string
		change func(*ApprovalGrant)
	}{
		{"grant id", func(g *ApprovalGrant) { g.GrantID = "grant-2" }},
		{"operation id", func(g *ApprovalGrant) { g.OperationID = "op-2" }},
		{"approval receipt id", func(g *ApprovalGrant) {
			g.ApprovalReceiptID = "123e4567-e89b-42d3-a456-426614174002"
		}},
		{"requirement id", func(g *ApprovalGrant) {
			g.RequirementID = "123e4567-e89b-42d3-a456-426614174003"
		}},
		{"approver subject id", func(g *ApprovalGrant) { g.ApproverSubjectID = "user-3" }},
		{"tenant id", func(g *ApprovalGrant) { g.TenantID = "tenant-b" }},
		{"resource id", func(g *ApprovalGrant) { g.ResourceID = "repo-2" }},
		{"policy revision", func(g *ApprovalGrant) { g.PolicyRevision = "rev-4" }},
		{"content digest", func(g *ApprovalGrant) { g.ContentDigest = approvalDigestB }},
		{"expires at", func(g *ApprovalGrant) { g.ExpiresAt = "2026-02-02T00:00:00Z" }},
		{"plan digest", func(g *ApprovalGrant) { g.PlanDigest = approvalDigestB }},
		{"validation digest", func(g *ApprovalGrant) { g.ValidationDigest = approvalDigestA }},
		{"repository id", func(g *ApprovalGrant) { g.RepositoryID = "portal/other" }},
		{"portal generation", func(g *ApprovalGrant) { g.PortalGeneration = 4 }},
		{"base revision", func(g *ApprovalGrant) { g.BaseRevision = "base-2" }},
	} {
		changed := grant
		tc.change(&changed)
		got, err := EncodeApprovalGrant(changed)
		if err != nil {
			t.Errorf("%s: encode: %v", tc.name, err)
			continue
		}
		if string(got) == string(encoded) {
			t.Errorf("%s: change did not change the encoded bytes", tc.name)
		}
		decoded, err := DecodeApprovalGrant(got, DefaultLimits())
		if err != nil || decoded != changed {
			t.Errorf("%s: round trip = %+v, %v", tc.name, decoded, err)
		}
	}
}

func assertApprovalGrantMalformedRefuses(t *testing.T, grant ApprovalGrant) {
	t.Helper()
	for _, tc := range []struct {
		name   string
		change func(*ApprovalGrant)
	}{
		{"empty grant id", func(g *ApprovalGrant) { g.GrantID = "" }},
		{"malformed receipt id", func(g *ApprovalGrant) { g.ApprovalReceiptID = "not-a-uuid" }},
		{"malformed requirement id", func(g *ApprovalGrant) { g.RequirementID = "not-a-uuid" }},
		{"malformed content digest", func(g *ApprovalGrant) { g.ContentDigest = "bad" }},
		{"malformed plan digest", func(g *ApprovalGrant) { g.PlanDigest = "bad" }},
		{"malformed validation digest", func(g *ApprovalGrant) { g.ValidationDigest = "bad" }},
		{"empty repository id", func(g *ApprovalGrant) { g.RepositoryID = "" }},
		{"zero portal generation", func(g *ApprovalGrant) { g.PortalGeneration = 0 }},
		{"empty base revision", func(g *ApprovalGrant) { g.BaseRevision = "" }},
		{"over-bound base revision", func(g *ApprovalGrant) { g.BaseRevision = strings.Repeat("a", 129) }},
		{"malformed expires at", func(g *ApprovalGrant) { g.ExpiresAt = "2026-02-01 00:00:00" }},
		{"empty operation id", func(g *ApprovalGrant) { g.OperationID = "" }},
		{"empty tenant id", func(g *ApprovalGrant) { g.TenantID = "" }},
		{"empty policy revision", func(g *ApprovalGrant) { g.PolicyRevision = "" }},
	} {
		changed := grant
		tc.change(&changed)
		if _, err := EncodeApprovalGrant(changed); err == nil {
			t.Errorf("%s: malformed grant was encoded", tc.name)
		}
	}
}

func TestEncodeApprovalGrantRejectsInvalidUTF8(t *testing.T) {
	t.Parallel()
	grant := validV2Grant()
	bad := "bad\xff"
	for _, tc := range []struct {
		name   string
		change func(*ApprovalGrant)
	}{
		{"grant id", func(g *ApprovalGrant) { g.GrantID = leaf.GrantID(bad) }},
		{"operation id", func(g *ApprovalGrant) { g.OperationID = leaf.OperationID(bad) }},
		{"approval receipt id", func(g *ApprovalGrant) { g.ApprovalReceiptID = leaf.ApprovalReceiptID(bad) }},
		{"requirement id", func(g *ApprovalGrant) { g.RequirementID = leaf.RequirementID(bad) }},
		{"approver subject id", func(g *ApprovalGrant) { g.ApproverSubjectID = leaf.SubjectID(bad) }},
		{"tenant id", func(g *ApprovalGrant) { g.TenantID = leaf.TenantID(bad) }},
		{"resource id", func(g *ApprovalGrant) { g.ResourceID = leaf.ResourceID(bad) }},
		{"policy revision", func(g *ApprovalGrant) { g.PolicyRevision = bad }},
		{"content digest", func(g *ApprovalGrant) { g.ContentDigest = leaf.Digest(bad) }},
		{"expires at", func(g *ApprovalGrant) { g.ExpiresAt = bad }},
		{"plan digest", func(g *ApprovalGrant) { g.PlanDigest = leaf.Digest(bad) }},
		{"validation digest", func(g *ApprovalGrant) { g.ValidationDigest = leaf.Digest(bad) }},
		{"repository id", func(g *ApprovalGrant) { g.RepositoryID = leaf.ResourceID(bad) }},
		{"base revision", func(g *ApprovalGrant) { g.BaseRevision = bad }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			changed := grant
			tc.change(&changed)
			got, err := EncodeApprovalGrant(changed)
			if err == nil || got != nil {
				t.Fatalf("encode = %q, err = %v; want refusal", got, err)
			}
		})
	}
	t.Run("raw invalid UTF-8 decode", func(t *testing.T) {
		t.Parallel()
		raw := strings.Replace(
			approvalGrantV2JSON(), `"policy_revision":"rev-3"`, "\"policy_revision\":\"rev-\xff\"", 1,
		)
		got, err := DecodeApprovalGrant([]byte(raw), DefaultLimits())
		if err == nil || got != (ApprovalGrant{}) {
			t.Fatalf("decode = %+v, err = %v; want refusal", got, err)
		}
	})
	t.Run("base revision bound message", func(t *testing.T) {
		t.Parallel()
		over := grant
		over.BaseRevision = strings.Repeat("a", approvalBaseRevisionMaxBytes+1)
		if _, err := EncodeApprovalGrant(over); err == nil || !strings.Contains(err.Error(), "128") {
			t.Fatalf("encode base revision error = %v, want bound 128", err)
		}
		raw := strings.Replace(
			approvalGrantV2JSON(), `"base_revision":"base-sha"`,
			`"base_revision":"`+strings.Repeat("a", approvalBaseRevisionMaxBytes+1)+`"`, 1,
		)
		if _, err := DecodeApprovalGrant([]byte(raw), DefaultLimits()); err == nil ||
			!strings.Contains(err.Error(), "128") {
			t.Fatalf("decode base revision error = %v, want bound 128", err)
		}
	})
}
