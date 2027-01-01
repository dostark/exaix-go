package ingress

import (
	"bytes"
	"context"
	"errors"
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
