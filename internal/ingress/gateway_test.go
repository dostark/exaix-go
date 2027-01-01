package ingress

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fakeResolver struct {
	principal VerifiedPrincipal
	err       error
	calls     int
}

func (r *fakeResolver) ResolvePrincipal(
	_ context.Context, _, _ string,
) (VerifiedPrincipal, error) {
	r.calls++
	return r.principal, r.err
}

type fakeAdmission struct {
	result AdmissionResult
	err    error
	calls  int
	last   AdmissionRequest
}

func (a *fakeAdmission) AdmitIngress(
	_ context.Context, req AdmissionRequest,
) (AdmissionResult, error) {
	a.calls++
	a.last = req
	return a.result, a.err
}

func testEnvelope() schemas.IngressEnvelope {
	return schemas.IngressEnvelope{
		AdapterID: "telegram-phone-bridge", ExternalEventID: "update-7",
		Text: "Fix the parser.", SenderClaim: "mallory-admin",
		RouteID: "42", Trust: leaf.ContentTrustUntrusted,
	}
}

func newTestGateway(
	t *testing.T, resolver *fakeResolver, admission *fakeAdmission, logs *bytes.Buffer,
) *Gateway {
	t.Helper()
	gateway, err := NewGateway(resolver, admission,
		slog.New(slog.NewJSONHandler(logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return gateway
}

func operatorPrincipal() VerifiedPrincipal {
	return VerifiedPrincipal{PrincipalID: "operator-1", TenantID: "solo-local"}
}

func TestGatewayAdmitsVerifiedPrincipalAndIgnoresSenderClaim(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	resolver := &fakeResolver{principal: operatorPrincipal()}
	admission := &fakeAdmission{result: AdmissionResult{
		RunID: "run-1", RequestID: "ingress-abc", IngressKey: strings.Repeat("a", 64),
	}}
	gateway := newTestGateway(t, resolver, admission, logs)

	result, err := gateway.Handle(t.Context(), testEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	if result.RunID != "run-1" || result.Duplicate || result.Dropped {
		t.Fatalf("result = %+v", result)
	}
	// The sender claim is provenance only; identity comes from the resolver.
	if admission.last.PrincipalID != "operator-1" || admission.last.TenantID != "solo-local" {
		t.Fatalf("admission identity = %+v, want verified operator", admission.last)
	}
	if admission.last.SenderClaim != "mallory-admin" {
		t.Fatalf("sender claim = %q, want claim-only provenance", admission.last.SenderClaim)
	}
	if !strings.Contains(logs.String(), EventIngressAdmitted) {
		t.Fatalf("logs = %s, want %s record", logs.String(), EventIngressAdmitted)
	}
	if strings.Contains(logs.String(), "Fix the parser") {
		t.Fatalf("log carries message text: %s", logs.String())
	}
}

func TestGatewayDropsDuplicateEventAtAdmission(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	resolver := &fakeResolver{principal: operatorPrincipal()}
	admission := &fakeAdmission{result: AdmissionResult{
		IngressKey: strings.Repeat("b", 64), Duplicate: true,
	}}
	gateway := newTestGateway(t, resolver, admission, logs)

	result, err := gateway.Handle(t.Context(), testEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	if !result.Duplicate || result.RunID != "" {
		t.Fatalf("result = %+v, want duplicate drop without a run", result)
	}
	if !strings.Contains(logs.String(), EventIngressDuplicateDropped) {
		t.Fatalf("logs = %s, want %s record", logs.String(), EventIngressDuplicateDropped)
	}
}

func TestGatewayRefusesUnknownPrincipalMapping(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	resolver := &fakeResolver{err: errors.New("no mapping")}
	admission := &fakeAdmission{}
	gateway := newTestGateway(t, resolver, admission, logs)

	_, err := gateway.Handle(t.Context(), testEnvelope())
	if !errors.Is(err, ErrUnknownPrincipal) {
		t.Fatalf("error = %v, want ErrUnknownPrincipal", err)
	}
	if admission.calls != 0 {
		t.Fatalf("admission calls = %d, want 0 on unknown mapping", admission.calls)
	}
}

func TestGatewayRefusesForeignThreadReply(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	principal := operatorPrincipal()
	principal.ThreadID = "operator-thread"
	resolver := &fakeResolver{principal: principal}
	admission := &fakeAdmission{}
	gateway := newTestGateway(t, resolver, admission, logs)
	envelope := testEnvelope()
	envelope.ThreadID = "foreign-thread"

	_, err := gateway.Handle(t.Context(), envelope)
	if !errors.Is(err, ErrForeignThread) {
		t.Fatalf("error = %v, want ErrForeignThread", err)
	}
	if admission.calls != 0 {
		t.Fatalf("admission calls = %d, want 0 on foreign thread", admission.calls)
	}
}

func TestGatewayDropsBotAndSelfSenders(t *testing.T) {
	t.Parallel()
	for _, edit := range []func(*schemas.IngressEnvelope){
		func(env *schemas.IngressEnvelope) { env.SenderIsBot = true },
		func(env *schemas.IngressEnvelope) { env.SenderIsSelf = true },
	} {
		logs := &bytes.Buffer{}
		resolver := &fakeResolver{principal: operatorPrincipal()}
		admission := &fakeAdmission{}
		gateway := newTestGateway(t, resolver, admission, logs)
		envelope := testEnvelope()
		edit(&envelope)

		result, err := gateway.Handle(t.Context(), envelope)
		if err != nil {
			t.Fatal(err)
		}
		if !result.Dropped || result.Reason == "" {
			t.Fatalf("result = %+v, want dropped with a bounded reason", result)
		}
		if resolver.calls != 0 || admission.calls != 0 {
			t.Fatalf("bot/self sender reached resolver=%d admission=%d, want 0/0",
				resolver.calls, admission.calls)
		}
	}
}

func TestGatewayRejectsClaimedTrustAndInvalidEnvelopes(t *testing.T) {
	t.Parallel()
	cases := map[string]func(*schemas.IngressEnvelope){
		"operator authored claim": func(env *schemas.IngressEnvelope) {
			env.Trust = leaf.ContentTrustOperatorAuthored
		},
		"missing trust":    func(env *schemas.IngressEnvelope) { env.Trust = "" },
		"empty event":      func(env *schemas.IngressEnvelope) { env.ExternalEventID = "" },
		"blank adapter":    func(env *schemas.IngressEnvelope) { env.AdapterID = " " },
		"empty route":      func(env *schemas.IngressEnvelope) { env.RouteID = "" },
		"empty text":       func(env *schemas.IngressEnvelope) { env.Text = "  " },
		"control in event": func(env *schemas.IngressEnvelope) { env.ExternalEventID = "bad\x00id" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logs := &bytes.Buffer{}
			resolver := &fakeResolver{principal: operatorPrincipal()}
			admission := &fakeAdmission{}
			gateway := newTestGateway(t, resolver, admission, logs)
			envelope := testEnvelope()
			edit(&envelope)

			if _, err := gateway.Handle(t.Context(), envelope); !errors.Is(err, ErrInvalidEnvelope) {
				t.Fatalf("error = %v, want ErrInvalidEnvelope", err)
			}
			if admission.calls != 0 {
				t.Fatalf("admission calls = %d, want 0", admission.calls)
			}
		})
	}
}

func TestOperatorResolverFailsClosed(t *testing.T) {
	t.Parallel()
	cfg := schemas.PhoneBridgeConfig{
		Enabled: true, OperatorChatID: "42",
		PrincipalID: "operator-1", TenantID: "solo-local",
	}
	resolver := NewOperatorResolver(cfg)
	got, err := resolver.ResolvePrincipal(t.Context(), "telegram-phone-bridge", "42")
	if err != nil || got.PrincipalID != "operator-1" || got.TenantID != "solo-local" {
		t.Fatalf("operator resolve = %+v, %v", got, err)
	}
	if _, err = resolver.ResolvePrincipal(t.Context(), "telegram-phone-bridge", "99"); err == nil {
		t.Fatal("foreign chat resolved to the operator principal")
	}
	disabled := NewOperatorResolver(schemas.PhoneBridgeConfig{OperatorChatID: "42"})
	if _, err = disabled.ResolvePrincipal(t.Context(), "telegram-phone-bridge", "42"); err == nil {
		t.Fatal("disabled binding resolved to a principal")
	}
}

func TestOperatorResolverRejectsWrongAdapter(t *testing.T) {
	t.Parallel()
	cfg := schemas.PhoneBridgeConfig{
		Enabled: true, OperatorChatID: "42",
		PrincipalID: "operator-1", TenantID: "solo-local",
	}
	resolver := NewOperatorResolver(cfg)
	if _, err := resolver.ResolvePrincipal(t.Context(), "other-adapter", "42"); !errors.Is(err, ErrUnknownPrincipal) {
		t.Fatalf("wrong adapter error = %v, want ErrUnknownPrincipal", err)
	}
}

func TestGatewayBoundsInvalidIdentityInLogs(t *testing.T) {
	t.Parallel()
	oversized := strings.Repeat("a", 4096)
	cases := []struct {
		name        string
		edit        func(*schemas.IngressEnvelope)
		wantDropped bool
	}{
		{name: "oversized adapter", edit: func(env *schemas.IngressEnvelope) { env.AdapterID = oversized }},
		{name: "control char adapter", edit: func(env *schemas.IngressEnvelope) { env.AdapterID = "bad\x00adapter" }},
		{name: "oversized bot adapter", edit: func(env *schemas.IngressEnvelope) {
			env.AdapterID = oversized
			env.SenderIsBot = true
		}, wantDropped: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			runInvalidIdentityCase(t, tc.edit, tc.wantDropped, oversized)
		})
	}
}

func runInvalidIdentityCase(
	t *testing.T, edit func(*schemas.IngressEnvelope), wantDropped bool, oversized string,
) {
	t.Helper()
	logs := &bytes.Buffer{}
	resolver := &fakeResolver{principal: operatorPrincipal()}
	admission := &fakeAdmission{}
	gateway := newTestGateway(t, resolver, admission, logs)
	envelope := testEnvelope()
	edit(&envelope)

	result, err := gateway.Handle(t.Context(), envelope)
	if wantDropped {
		if err != nil || !result.Dropped {
			t.Fatalf("bot result = %+v, %v, want dropped without error", result, err)
		}
	} else if !errors.Is(err, ErrInvalidEnvelope) {
		t.Fatalf("error = %v, want ErrInvalidEnvelope", err)
	}
	if admission.calls != 0 {
		t.Fatalf("admission calls = %d, want 0", admission.calls)
	}
	requireBoundedIdentityLog(t, logs, oversized)
}

func requireBoundedIdentityLog(t *testing.T, logs *bytes.Buffer, oversized string) {
	t.Helper()
	if strings.Contains(logs.String(), oversized) {
		t.Fatalf("logs carry raw oversized adapter (%d bytes)", logs.Len())
	}
	if logs.Len() > 1024 {
		t.Fatalf("log record = %d bytes, want bounded", logs.Len())
	}
	if !strings.Contains(logs.String(), "[invalid-identity]") {
		t.Fatalf("logs = %s, want bounded placeholder", logs.String())
	}
}

func TestGatewayReturnsGenericErrorOnAdmissionFailure(t *testing.T) {
	t.Parallel()
	logs := &bytes.Buffer{}
	resolver := &fakeResolver{principal: operatorPrincipal()}
	admission := &fakeAdmission{err: errors.New("journal exploded detail xyz")}
	gateway := newTestGateway(t, resolver, admission, logs)

	_, err := gateway.Handle(t.Context(), testEnvelope())
	if err == nil {
		t.Fatal("admission failure returned nil error")
	}
	if strings.Contains(err.Error(), "exploded detail") {
		t.Fatalf("boundary error leaks admission detail: %v", err)
	}
	if !errors.Is(err, ErrAdmissionRefused) {
		t.Fatalf("error = %v, want generic ErrAdmissionRefused", err)
	}
}

func TestFixGatewayClassifiesPermanentAdmissionRefusalGenerically(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		admissionErr  error
		wantPermanent bool
	}{
		"permanent refusal": {
			admissionErr:  fmt.Errorf("%w: journal exploded detail xyz", ErrAdmissionPermanentRefusal),
			wantPermanent: true,
		},
		"infra failure": {
			admissionErr:  errors.New("journal exploded detail xyz"),
			wantPermanent: false,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			logs := &bytes.Buffer{}
			resolver := &fakeResolver{principal: operatorPrincipal()}
			admission := &fakeAdmission{err: tc.admissionErr}
			gateway := newTestGateway(t, resolver, admission, logs)

			_, err := gateway.Handle(t.Context(), testEnvelope())
			if err == nil {
				t.Fatal("admission failure returned nil error")
			}
			if strings.Contains(err.Error(), "exploded detail") {
				t.Fatalf("boundary error leaks admission detail: %v", err)
			}
			if !errors.Is(err, ErrAdmissionRefused) {
				t.Fatalf("error = %v, want generic ErrAdmissionRefused", err)
			}
			if got := errors.Is(err, ErrAdmissionPermanentRefusal); got != tc.wantPermanent {
				t.Fatalf("error = %v, permanent classification = %v, want %v", err, got, tc.wantPermanent)
			}
		})
	}
}

func TestRedactOutboundProbeCases(t *testing.T) {
	t.Parallel()
	telegramToken := "123456789:" + strings.Repeat("A", 35)
	cases := []struct {
		name            string
		input           string
		mustNotContain  string
		wantPlaceholder string
	}{
		{
			name: "workspaces path", input: "see /workspaces/exaix/secret.go now",
			mustNotContain: "/workspaces", wantPlaceholder: HostPathPlaceholder,
		},
		{
			name: "data users path", input: "see /data/users/alice/x now",
			mustNotContain: "/data/users", wantPlaceholder: HostPathPlaceholder,
		},
		{
			name: "usr local lib path", input: "see /usr/local/lib/x now",
			mustNotContain: "/usr/local/lib", wantPlaceholder: HostPathPlaceholder,
		},
		{
			name: "tilde user path", input: "see ~alice/x now",
			mustNotContain: "~alice", wantPlaceholder: HostPathPlaceholder,
		},
		{
			name: "unc path", input: `see \\server\share\x now`,
			mustNotContain: `\\server\share`, wantPlaceholder: HostPathPlaceholder,
		},
		{
			name: "windows forward slash path", input: "see C:/Users/alice/file.txt now",
			mustNotContain: "C:/Users", wantPlaceholder: HostPathPlaceholder,
		},
		{
			name:            "bare bearer token",
			input:           "send Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig now",
			mustNotContain:  "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
			wantPlaceholder: "[REDACTED_SECRET]",
		},
		{
			name: "telegram bot token", input: "bot " + telegramToken + " leaked",
			mustNotContain: telegramToken, wantPlaceholder: "[REDACTED_SECRET]",
		},
		{
			name:            "uppercase bare bearer token",
			input:           "send BEARER eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig now",
			mustNotContain:  "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
			wantPlaceholder: "[REDACTED_SECRET]",
		},
		{
			name:            "lowercase bare bearer token",
			input:           "send bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig now",
			mustNotContain:  "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
			wantPlaceholder: "[REDACTED_SECRET]",
		},
		{
			name:            "mixed case bare bearer token",
			input:           "send BeArEr eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig now",
			mustNotContain:  "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
			wantPlaceholder: "[REDACTED_SECRET]",
		},
		{
			name:            "glued telegram bot token",
			input:           "bot" + telegramToken + " leaked",
			mustNotContain:  telegramToken,
			wantPlaceholder: "[REDACTED_SECRET]",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RedactOutbound(tc.input)
			if strings.Contains(got, tc.mustNotContain) {
				t.Fatalf("redacted text %q still contains %q", got, tc.mustNotContain)
			}
			if !strings.Contains(got, tc.wantPlaceholder) {
				t.Fatalf("redacted text %q missing %q", got, tc.wantPlaceholder)
			}
		})
	}
}

func TestRedactOutboundStripsSecretsAndHostPaths(t *testing.T) {
	t.Parallel()
	text := "failed at /home/alice/work/secret.go with sk-abcdefghijklmnopqrstuvwxyz0123456789"
	got := RedactOutbound(text)
	if strings.Contains(got, "/home/alice") || strings.Contains(got, "sk-abcdefghij") {
		t.Fatalf("redacted text leaks host data: %s", got)
	}
	if !strings.Contains(got, "[host-path]") || !strings.Contains(got, "[REDACTED_SECRET]") {
		t.Fatalf("redacted text = %s, want host-path and secret placeholders", got)
	}
	win := RedactOutbound(`see C:\Users\alice\file.txt now`)
	if strings.Contains(win, `C:\Users\alice`) || !strings.Contains(win, "[host-path]") {
		t.Fatalf("windows redaction = %s", win)
	}
}
