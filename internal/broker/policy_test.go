package broker

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type readFixture struct {
	context SecurityContext
	request ReadRequest
	grant   GrantState
	portal  PortalState
	policy  l1.ActivatedPolicy
	now     time.Time
}

func newReadFixture(t *testing.T) readFixture {
	t.Helper()
	policy, err := l1.LoadTrustedPolicy(SoloPortalPolicy(), "trace-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(100, 0)
	return readFixture{
		context: SecurityContext{PrincipalID: "uid:1000", TenantID: "solo-local", AuthnMethod: "so_peercred_uid"},
		request: ReadRequest{
			TraceID: "trace-1", Alias: "docs", Action: leaf.ActionKindRead, GrantID: "grant-1", Path: "guide.md",
		},
		grant: GrantState{
			Found: true,
			Grant: Grant{
				ID: "grant-1", PrincipalID: "uid:1000", TenantID: "solo-local",
				PolicyRevision: leaf.Digest(policy.Revision()), Alias: "docs", Generation: 7,
				Action: leaf.ActionKindRead, ExpiresAt: now.Add(time.Second),
			},
		},
		portal: PortalState{Configured: true, Eligible: true, Active: true, Generation: 7},
		policy: policy,
		now:    now,
	}
}

func TestAuthorizePortalReadFailsClosed(t *testing.T) {
	base := newReadFixture(t)
	got := AuthorizePortalRead(base.context, base.request, base.grant, base.portal, base.policy, base.now)
	if !got.Allowed || got.Reason != "" {
		t.Fatalf("valid bindings gave %+v, want allow", got)
	}
	cases := []struct {
		name   string
		change func(*readFixture)
		want   Reason
	}{
		{"unknown portal", func(f *readFixture) { f.portal.Configured = false }, "unknown_portal"},
		{"ineligible portal", func(f *readFixture) { f.portal.Eligible = false }, "portal_ineligible"},
		{"unknown grant", func(f *readFixture) { f.grant.Found = false }, "grant_not_found"},
		{"wrong grant returned", func(f *readFixture) { f.grant.Grant.ID = "grant-other" }, "grant_not_found"},
		{"other principal", func(f *readFixture) { f.context.PrincipalID = "uid:1001" }, "principal_mismatch"},
		{"other tenant", func(f *readFixture) { f.context.TenantID = "other" }, "principal_mismatch"},
		{"revoked grant", func(f *readFixture) { f.grant.Revoked = true }, "grant_revoked"},
		{"at expiry", func(f *readFixture) { f.now = f.grant.Grant.ExpiresAt }, "grant_expired"},
		{"after expiry", func(f *readFixture) { f.now = f.grant.Grant.ExpiresAt.Add(time.Second) }, "grant_expired"},
		{"other portal", func(f *readFixture) { f.grant.Grant.Alias = "other" }, "grant_portal_mismatch"},
		{"write request", func(f *readFixture) { f.request.Action = leaf.ActionKindWrite }, "unregistered_action"},
		{"grant for write", func(f *readFixture) {
			f.grant.Grant.Action = leaf.ActionKindWrite
		}, "unregistered_action"},
		{"inactive portal", func(f *readFixture) { f.portal.Active = false }, "portal_inactive"},
		{"stale generation", func(f *readFixture) { f.portal.Generation++ }, "stale_generation"},
		{"wrong revision", func(f *readFixture) { f.grant.Grant.PolicyRevision = "old" }, "policy_denied"},
		{"unloaded policy", func(f *readFixture) { f.policy = l1.ActivatedPolicy{} }, "policy_denied"},
		{"empty principal in both bindings", func(f *readFixture) {
			f.context.PrincipalID, f.grant.Grant.PrincipalID = "", ""
		}, "policy_denied"},
		{"other tenant in both bindings", func(f *readFixture) {
			f.context.TenantID, f.grant.Grant.TenantID = "other", "other"
		}, "policy_denied"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := base
			tc.change(&f)
			assertReadRefused(t, tc.name, f, tc.want)
		})
	}

	t.Run("first refusal wins", func(t *testing.T) {
		f := base
		for i, tc := range slices.Backward(cases) {
			if i > 0 && tc.want == cases[i-1].want {
				continue
			}
			tc.change(&f)
			assertReadRefused(t, tc.name, f, tc.want)
		}
	})
}

func assertReadRefused(t *testing.T, name string, f readFixture, want Reason) {
	t.Helper()
	got := AuthorizePortalRead(f.context, f.request, f.grant, f.portal, f.policy, f.now)
	if got.Allowed || got.Reason != want {
		t.Errorf("%s: got %+v, want denial %q", name, got, want)
	}
}

func TestSoloPortalPolicyMatchesPinnedRevision(t *testing.T) {
	f := newReadFixture(t)
	if f.policy.Tenant() != "solo-local" || f.policy.Source() != l1.PolicySourceInstallation {
		t.Fatalf("activated source is %q for %q", f.policy.Source(), f.policy.Tenant())
	}
	snapshot := f.policy.Snapshot()
	if snapshot.PolicyID != "solo-portal-read" || snapshot.DefaultOutcome != leaf.PolicyOutcomeDeny {
		t.Fatalf("unexpected policy identity or default: %+v", snapshot)
	}
	if len(snapshot.Rules) != 1 || snapshot.Rules[0] != (schemas.PolicyRule{
		Namespace: leaf.PolicyNamespaceSecurity, Outcome: leaf.PolicyOutcomeAllow,
		Action: leaf.ActionKindRead, Resource: "portal/*",
	}) {
		t.Fatalf("unexpected policy rules: %+v", snapshot.Rules)
	}
	input, err := portalPolicyInput(f.context, f.request, f.grant.Grant, f.portal, f.policy)
	if err != nil {
		t.Fatal(err)
	}
	approved := l0.EvaluatePolicy(input)
	if approved.Outcome != l0.EvalOutcomeApproved || approved.Event.DecisionRef != leaf.DecisionID(f.request.TraceID) {
		t.Fatalf("read evaluation lost its decision reference: %+v", approved)
	}
	input.Action = leaf.ActionKindWrite
	input.RegisteredActions[leaf.ActionKindWrite] = true
	if got := l0.EvaluatePolicy(input); got.Outcome != l0.EvalOutcomeDenied {
		t.Errorf("policy approved registered write: %+v", got)
	}
	input.Action = leaf.ActionKindRead
	input.ResourceID = "workspace/docs"
	if got := l0.EvaluatePolicy(input); got.Outcome != l0.EvalOutcomeDenied {
		t.Errorf("policy approved read outside a portal: %+v", got)
	}
	binding := SoloPortalPolicy()
	binding.Bytes[0] = '!'
	if _, err := l1.LoadTrustedPolicy(SoloPortalPolicy(), "trace-2", nil); err != nil {
		t.Fatalf("changing a returned document changed the built-in policy: %v", err)
	}
}

func TestPortalEligibility(t *testing.T) {
	declared := schemas.PortalPermissions{
		Alias: "A1.docs_-", TargetPath: "/configured/docs",
		Operations: []leaf.PortalOperation{leaf.PortalOperationRead},
	}
	cases := []struct {
		name       string
		alias      string
		target     string
		operations []leaf.PortalOperation
		eligible   bool
	}{
		{"read allowed", declared.Alias, declared.TargetPath, declared.Operations, true},
		{"omitted operations", declared.Alias, declared.TargetPath, nil, true},
		{"empty operations", declared.Alias, declared.TargetPath, []leaf.PortalOperation{}, false},
		{"read absent", declared.Alias, declared.TargetPath, []leaf.PortalOperation{leaf.PortalOperationWrite}, false},
		{"relative target", declared.Alias, "relative/docs", declared.Operations, false},
		{"empty alias", "", declared.TargetPath, declared.Operations, false},
		{"leading punctuation", "-docs", declared.TargetPath, declared.Operations, false},
		{"traversal alias", "docs/../other", declared.TargetPath, declared.Operations, false},
		{"non-ASCII alias", "döcs", declared.TargetPath, declared.Operations, false},
		{
			"alias at limit", strings.Repeat("a", leaf.MaxPortalAliasBytes),
			declared.TargetPath, declared.Operations, true,
		},
		{
			"alias over limit", strings.Repeat("a", leaf.MaxPortalAliasBytes+1),
			declared.TargetPath, declared.Operations, false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			entry := schemas.PortalPermissions{Alias: tc.alias, TargetPath: tc.target, Operations: tc.operations}
			got, state := PortalEligibility([]schemas.PortalPermissions{entry}, tc.alias)
			if !state.Configured || state.Eligible != tc.eligible || state.Active || state.Generation != 0 {
				t.Fatalf("got %+v, want configured and eligible=%v with no activation", state, tc.eligible)
			}
			if tc.eligible && got.TargetPath != tc.target {
				t.Errorf("selected target %q, want %q", got.TargetPath, tc.target)
			}
		})
	}
	t.Run("duplicate alias", func(t *testing.T) {
		duplicate := declared
		duplicate.TargetPath = "/other/docs"
		_, state := PortalEligibility([]schemas.PortalPermissions{declared, duplicate}, declared.Alias)
		if state != (PortalState{Configured: true}) {
			t.Errorf("duplicate alias got %+v, want configured and ineligible", state)
		}
	})
	t.Run("unknown alias", func(t *testing.T) {
		if _, state := PortalEligibility([]schemas.PortalPermissions{declared}, "other"); state != (PortalState{}) {
			t.Errorf("unknown alias got %+v, want unconfigured", state)
		}
	})
}

// TestBindingRefusalMatchesReadRule proves that a stored binding is refused for the same reason as a read.
func TestBindingRefusalMatchesReadRule(t *testing.T) {
	const owner, other uint32 = 42, 43
	cases := []struct {
		name   string
		uid    uint32
		alias  string
		change func(f *managementFixture, grant Reply)
		grant  func(grant Reply) leaf.GrantID
		want   Reason
	}{
		{name: "live", uid: owner, alias: "docs"},
		{name: "unknown portal", uid: owner, alias: "other", want: ReasonUnknownPortal},
		{
			name: "missing grant", uid: owner, alias: "docs", want: ReasonGrantNotFound,
			grant: func(Reply) leaf.GrantID { return "grant-missing" },
		},
		{name: "other principal", uid: other, alias: "docs", want: ReasonPrincipalMismatch},
		{
			name: "revoked", uid: owner, alias: "docs", want: ReasonGrantRevoked,
			change: func(f *managementFixture, grant Reply) {
				mustPortalReply(t, f.broker.RevokeGrant(t.Context(), owner, grant.GrantID))
			},
		},
		{
			name: "expired", uid: owner, alias: "docs", want: ReasonGrantExpired,
			change: func(f *managementFixture, grant Reply) { f.now = grant.ExpiresAt },
		},
		{
			name: "inactive", uid: owner, alias: "docs", want: ReasonPortalInactive,
			change: func(f *managementFixture, _ Reply) {
				mustPortalReply(t, f.broker.Deactivate(t.Context(), owner, "docs"))
			},
		},
		{
			name: "reactivated", uid: owner, alias: "docs", want: ReasonStaleGeneration,
			change: func(f *managementFixture, _ Reply) {
				mustPortalReply(t, f.broker.Deactivate(t.Context(), owner, "docs"))
				mustPortalReply(t, f.broker.Activate(t.Context(), owner, "docs"))
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newManagementFixture(t, nil)
			mustPortalReply(t, f.broker.Activate(t.Context(), owner, "docs"))
			issued := mustPortalReply(t, f.broker.IssueGrant(t.Context(), owner, "docs", nil))
			if tc.change != nil {
				tc.change(f, issued)
			}
			grantID := issued.GrantID
			if tc.grant != nil {
				grantID = tc.grant(issued)
			}
			got := f.broker.BindingRefusal(tc.uid, grantID, tc.alias, issued.Generation)
			if got != tc.want {
				t.Fatalf("BindingRefusal = %q, want %q", got, tc.want)
			}
			read := f.broker.Read(t.Context(), tc.uid, ReadRequest{
				Alias: tc.alias, Action: leaf.ActionKindRead, GrantID: grantID, Path: "private-name",
			})
			if read.Reason != tc.want {
				t.Fatalf("Read reason = %q, BindingRefusal reason = %q", read.Reason, tc.want)
			}
		})
	}
}

// TestBindingRefusalRejectsAnotherGeneration refuses a binding recorded for a different activation.
func TestBindingRefusalRejectsAnotherGeneration(t *testing.T) {
	f := newManagementFixture(t, nil)
	mustPortalReply(t, f.broker.Activate(t.Context(), 42, "docs"))
	issued := mustPortalReply(t, f.broker.IssueGrant(t.Context(), 42, "docs", nil))
	got := f.broker.BindingRefusal(42, issued.GrantID, "docs", issued.Generation+1)
	if got != ReasonStaleGeneration {
		t.Fatalf("BindingRefusal = %q, want %q", got, ReasonStaleGeneration)
	}
}
