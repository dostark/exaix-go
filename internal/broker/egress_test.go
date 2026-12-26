package broker

import (
	"bytes"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type egressFixture struct {
	cfg      schemas.SecurityEgressConfig
	allowNet []string
	req      EgressRequest
}

func newEgressFixture(t *testing.T) egressFixture {
	t.Helper()
	route, err := l0.ResolveCompatibleRoute(&schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat),
		Compatible: &schemas.CompatibleChatOverride{
			Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
			Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
			AllowInsecureLoopback: schemas.Set(true),
		},
	})
	if err != nil {
		t.Fatalf("ResolveCompatibleRoute: %v", err)
	}
	chatReq, err := l0.BuildCompatibleChatRequest(route, "hello broker")
	if err != nil {
		t.Fatalf("BuildCompatibleChatRequest: %v", err)
	}
	return egressFixture{
		cfg: schemas.SecurityEgressConfig{
			MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
			Destinations: []schemas.EgressDestination{{
				ID:                "local-fixture",
				Origin:            "http://127.0.0.1:43210",
				Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
				MaxClassification: leaf.DataClassificationInternal,
			}},
		},
		allowNet: []string{"127.0.0.1:43210"},
		req: EgressRequest{
			AttemptID:        "attempt-1",
			TraceID:          "trace-1",
			ConfigGeneration: "gen-1",
			Route:            route,
			Purpose:          leaf.EgressPurposeGeneration,
			Classification:   leaf.DataClassificationInternal,
			Ordinal:          1,
			Body:             chatReq.Body,
			BodySHA256:       chatReq.SHA256,
		},
	}
}

func TestAuthorizeEgressDecisionTable(t *testing.T) {
	t.Parallel()

	if (EgressPermit{}).Valid() {
		t.Fatal("zero EgressPermit must not be valid")
	}

	testAuthorizeEgressApprovedAndImmutable(t)
	testAuthorizeEgressRefusalOrder(t)
	testAuthorizeEgressDefaultPortAndIncompleteInputs(t)
}

func testAuthorizeEgressApprovedAndImmutable(t *testing.T) {
	t.Helper()

	fx := newEgressFixture(t)
	origBody := bytes.Clone(fx.req.Body)
	permit, decision := AuthorizeEgress(fx.cfg, fx.allowNet, fx.req)
	if !decision.Allowed || decision.Reason != "" || decision.DestinationID != "local-fixture" {
		t.Fatalf("AuthorizeEgress decision = %+v, want allowed local-fixture", decision)
	}
	if !permit.Valid() {
		t.Fatal("approved permit must be valid")
	}
	fx.req.Body[0] ^= 0xff
	gotCopy := permit.Body()
	gotCopy[0] ^= 0xff
	if !bytes.Equal(permit.Body(), origBody) {
		t.Fatalf("permit body mutated: got %q, want %q", permit.Body(), origBody)
	}
	if permit.AttemptID() != "attempt-1" || permit.TraceID() != "trace-1" ||
		permit.ConfigGeneration() != "gen-1" || permit.DestinationID() != "local-fixture" ||
		permit.Origin() != "http://127.0.0.1:43210" || permit.CredentialRef() != "EXA_COMPAT_TEST_API_KEY" ||
		permit.Ordinal() != 1 || permit.BodyLen() != len(origBody) || permit.BodySHA256() != fx.req.BodySHA256 {
		t.Fatalf("unexpected permit accessors: %+v", permit)
	}
}

func testAuthorizeEgressRefusalOrder(t *testing.T) {
	t.Helper()

	cases := []struct {
		name       string
		mutate     func(*egressFixture)
		wantReason leaf.ProviderReason
		wantDestID string
	}{
		{
			name: "empty registry defaults deny before allow_net or class",
			mutate: func(fx *egressFixture) {
				fx.cfg = schemas.SecurityEgressConfig{}
				fx.allowNet = nil
				fx.req.Classification = "unknown"
			},
			wantReason: leaf.ProviderDestinationUnregistered,
		},
		{
			name: "canonical duplicate in unvalidated config fails closed",
			mutate: func(fx *egressFixture) {
				dup := fx.cfg.Destinations[0]
				dup.ID = "local-fixture-2"
				dup.Origin = "http://127.0.0.1:043210"
				fx.cfg.Destinations = append(fx.cfg.Destinations, dup)
			},
			wantReason: leaf.ProviderDestinationUnregistered,
		},
		{
			name: "absent allow_net denies after destination match",
			mutate: func(fx *egressFixture) {
				fx.allowNet = nil
				fx.req.Purpose = "mcp"
				fx.req.Classification = leaf.DataClassificationRestricted
			},
			wantReason: leaf.ProviderNetPermissionDenied,
			wantDestID: "local-fixture",
		},
		{
			name: "host-only allow_net does not grant nondefault port",
			mutate: func(fx *egressFixture) {
				fx.allowNet = []string{"127.0.0.1"}
			},
			wantReason: leaf.ProviderNetPermissionDenied,
			wantDestID: "local-fixture",
		},
		{
			name: "purpose mismatch precedes class ceiling",
			mutate: func(fx *egressFixture) {
				fx.req.Purpose = "embedding"
				fx.req.Classification = leaf.DataClassificationRestricted
			},
			wantReason: leaf.ProviderPurposeNotAllowed,
			wantDestID: "local-fixture",
		},
		{
			name: "class exceeding destination precedes payload cap",
			mutate: func(fx *egressFixture) {
				fx.req.Classification = leaf.DataClassificationConfidential
				fx.cfg.MaxPayloadBytes = 1024
				fx.req.Body = []byte(strings.Repeat("x", 1025))
				fx.req.BodySHA256 = ""
			},
			wantReason: leaf.ProviderClassificationDenied,
			wantDestID: "local-fixture",
		},
		{
			name: "invalid class fails closed",
			mutate: func(fx *egressFixture) {
				fx.req.Classification = "unclassified"
			},
			wantReason: leaf.ProviderClassificationDenied,
			wantDestID: "local-fixture",
		},
		{
			name: "explicit nondefault payload cap rejects oversized body",
			mutate: func(fx *egressFixture) {
				fx.cfg.MaxPayloadBytes = 1024
				fx.req.Body = []byte(strings.Repeat("x", 1025))
				fx.req.BodySHA256 = ""
			},
			wantReason: leaf.ProviderPayloadTooLarge,
			wantDestID: "local-fixture",
		},
		{
			name: "default four MiB cap applies when zero",
			mutate: func(fx *egressFixture) {
				fx.cfg.MaxPayloadBytes = 0
				fx.req.Body = make([]byte, schemas.DefaultEgressMaxPayloadBytes+1)
				fx.req.BodySHA256 = ""
			},
			wantReason: leaf.ProviderPayloadTooLarge,
			wantDestID: "local-fixture",
		},
		{
			name: "self-hosted profile refused",
			mutate: func(fx *egressFixture) {
				fx.req.Route.Profile = schemas.CompatibleProfileSelfHosted
			},
			wantReason: leaf.ProviderProfileUnsupported,
		},
		{
			name: "forged credential reference refused",
			mutate: func(fx *egressFixture) {
				fx.req.Route.KeyEnv = "OTHER_KEY"
			},
			wantReason: leaf.ProviderProfileMismatch,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fx := newEgressFixture(t)
			tc.mutate(&fx)
			permit, decision := AuthorizeEgress(fx.cfg, fx.allowNet, fx.req)
			if decision.Allowed || permit.Valid() {
				t.Fatalf("got allowed permit %+v, decision %+v", permit, decision)
			}
			if decision.Reason != tc.wantReason || decision.DestinationID != tc.wantDestID {
				t.Errorf("decision = %+v, want reason %q dest %q", decision, tc.wantReason, tc.wantDestID)
			}
		})
	}
}

func testAuthorizeEgressDefaultPortAndIncompleteInputs(t *testing.T) {
	t.Helper()

	route, err := l0.ResolveCompatibleRoute(&schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat),
		Compatible: &schemas.CompatibleChatOverride{
			Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
			Endpoint:              schemas.Set("http://127.0.0.1:80/v1/chat/completions"),
			AllowInsecureLoopback: schemas.Set(true),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	fx := newEgressFixture(t)
	fx.req.Route = route
	fx.cfg.Destinations[0].Origin = "http://127.0.0.1"
	fx.allowNet = []string{"127.0.0.1"}

	permit, decision := AuthorizeEgress(fx.cfg, fx.allowNet, fx.req)
	if !decision.Allowed || !permit.Valid() {
		t.Fatalf("default HTTP port host-only allow_net failed: %+v", decision)
	}

	incomplete := []func(*egressFixture){
		func(f *egressFixture) { f.req.AttemptID = "" },
		func(f *egressFixture) { f.req.TraceID = "" },
		func(f *egressFixture) { f.req.ConfigGeneration = "" },
		func(f *egressFixture) { f.req.Ordinal = 0 },
		func(f *egressFixture) { f.req.Body = nil },
		func(f *egressFixture) { f.req.BodySHA256 = leaf.Digest(strings.Repeat("a", 64)) },
	}
	for i, mutate := range incomplete {
		bad := newEgressFixture(t)
		mutate(&bad)
		gotPermit, gotDecision := AuthorizeEgress(bad.cfg, bad.allowNet, bad.req)
		if gotDecision.Allowed || gotPermit.Valid() || gotDecision.Reason != leaf.ProviderScopeDenied {
			t.Errorf("case %d: got %+v, want scope_denied", i, gotDecision)
		}
	}
}

func TestDestinationCeilingMatchesAuthorizeEgress(t *testing.T) {
	t.Parallel()
	fx := newEgressFixture(t)
	fx.cfg.Destinations = []schemas.EgressDestination{
		{
			ID: "public-dest", Origin: "https://api.openai.com",
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationPublic,
		},
		{
			ID: "internal-dest", Origin: "https://api.deepseek.com",
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		},
		{
			ID: "confidential-dest", Origin: "https://api.example.com",
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationConfidential,
		},
		{
			ID: "restricted-dest", Origin: "https://api.secure.example",
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationRestricted,
		},
		{
			ID: "no-purpose", Origin: "https://api.embed.example",
			Purposes:          nil,
			MaxClassification: leaf.DataClassificationRestricted,
		},
	}
	routes := []l0.CompatibleRoute{
		{
			Kind:    l0.RouteKindCompatibleChat,
			Profile: schemas.CompatibleProfileOpenAI, ProviderID: "openai-chat-gpt-6-luna",
			Model: "gpt-6-luna", Endpoint: "https://api.openai.com/v1/chat/completions",
			Origin: "https://api.openai.com", KeyEnv: "OPENAI_API_KEY", MaxResponseBytes: 4096,
		},
		{
			Kind:    l0.RouteKindCompatibleChat,
			Profile: schemas.CompatibleProfileDeepSeek, ProviderID: "openai-chat-deepseek-flash",
			Model: "deepseek-flash", Endpoint: "https://api.deepseek.com/v1/chat/completions",
			Origin: "https://api.deepseek.com", KeyEnv: "DEEPSEEK_API_KEY", MaxResponseBytes: 4096,
		},
		{
			Kind:    l0.RouteKindCompatibleChat,
			Profile: schemas.CompatibleProfileOpenAI, ProviderID: "openai-chat-gpt-6-luna",
			Model: "gpt-6-luna", Endpoint: "https://api.example.com/v1/chat/completions",
			Origin: "https://api.example.com", KeyEnv: "OPENAI_API_KEY", MaxResponseBytes: 4096,
		},
		{
			Kind:    l0.RouteKindCompatibleChat,
			Profile: schemas.CompatibleProfileOpenAI, ProviderID: "openai-chat-gpt-6-luna",
			Model: "gpt-6-luna", Endpoint: "https://api.secure.example/v1/chat/completions",
			Origin: "https://api.secure.example", KeyEnv: "OPENAI_API_KEY", MaxResponseBytes: 4096,
		},
		{
			Kind:    l0.RouteKindCompatibleChat,
			Profile: schemas.CompatibleProfileOpenAI, ProviderID: "openai-chat-gpt-6-luna",
			Model: "gpt-6-luna", Endpoint: "https://api.embed.example/v1/chat/completions",
			Origin: "https://api.embed.example", KeyEnv: "OPENAI_API_KEY", MaxResponseBytes: 4096,
		},
		{
			Kind:    l0.RouteKindCompatibleChat,
			Profile: schemas.CompatibleProfileOpenAI, ProviderID: "openai-chat-gpt-6-luna",
			Model: "gpt-6-luna", Endpoint: "https://unregistered.example/v1/chat/completions",
			Origin: "https://unregistered.example", KeyEnv: "OPENAI_API_KEY", MaxResponseBytes: 4096,
		},
	}
	allowNets := [][]string{
		{"api.openai.com"},
		{"api.deepseek.com"},
		{"api.example.com"},
		{"api.secure.example"},
		{"api.embed.example"},
		{"unregistered.example"},
		nil,
	}
	classifications := []leaf.DataClassification{
		leaf.DataClassificationPublic, leaf.DataClassificationInternal,
		leaf.DataClassificationConfidential, leaf.DataClassificationRestricted,
	}
	for _, route := range routes {
		for _, allowNet := range allowNets {
			ceiling, allowed := DestinationCeiling(fx.cfg, allowNet, route)
			for _, classification := range classifications {
				req := fx.req
				req.Route = route
				req.Classification = classification
				req.Body = []byte(`{"model":"probe"}`)
				req.BodySHA256 = ""
				_, decision := AuthorizeEgress(fx.cfg, allowNet, req)
				wantAllowed := allowed && !classification.Exceeds(ceiling)
				if decision.Allowed != wantAllowed {
					t.Fatalf("route=%s allowNet=%v class=%s: AuthorizeEgress allowed=%t, DestinationCeiling=(%q,%t)",
						route.Endpoint, allowNet, classification, decision.Allowed, ceiling, allowed)
				}
			}
		}
	}
}

func TestValidateEgressRouteOpenRouterPinsOrigin(t *testing.T) {
	t.Parallel()
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot=\".\"\n[ai]\nprovider=\"openrouter\"\n"+
		"[ai_openrouter]\napi_key_env=\"MY_OPENROUTER_KEY\"\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	route, err := l0.ResolveOpenRouterRoute(cfg, l0.ProviderSelection{Provider: leaf.ProviderOpenRouter})
	if err != nil {
		t.Fatal(err)
	}
	egressCfg := schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "openrouter", Origin: l0.OpenRouterOrigin,
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		}},
	}
	req := EgressRequest{
		AttemptID: "attempt-openrouter", TraceID: "trace-openrouter", ConfigGeneration: "gen-openrouter",
		Route: route, Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
		Ordinal: 1, Body: []byte(`{"model":"openai/gpt-4o-mini","messages":[]}`),
	}
	permit, decision := AuthorizeEgress(egressCfg, []string{"openrouter.ai"}, req)
	if !decision.Allowed || decision.Reason != "" || decision.DestinationID != "openrouter" || !permit.Valid() {
		t.Fatalf("AuthorizeEgress = %+v, permit valid=%t", decision, permit.Valid())
	}
	if evaluated := EvaluateEgress(egressCfg, []string{"openrouter.ai"}, req); evaluated != decision {
		t.Fatalf("EvaluateEgress = %+v, want same decision %+v", evaluated, decision)
	}
	cases := map[string]func(*l0.CompatibleRoute){
		"altered origin": func(r *l0.CompatibleRoute) {
			r.Origin = "https://api.openai.com"
			r.Endpoint = r.Origin + l0.OpenRouterChatPath
		},
		"altered path":        func(r *l0.CompatibleRoute) { r.Endpoint = l0.OpenRouterOrigin + "/api/v1/other" },
		"altered profile":     func(r *l0.CompatibleRoute) { r.Profile = schemas.CompatibleProfileOpenAI },
		"altered provider id": func(r *l0.CompatibleRoute) { r.ProviderID = "openrouter-other" },
		"invalid key env":     func(r *l0.CompatibleRoute) { r.KeyEnv = "lowercase_key" },
		"empty key env":       func(r *l0.CompatibleRoute) { r.KeyEnv = "" },
		"empty model":         func(r *l0.CompatibleRoute) { r.Model = "" },
		"zero response cap":   func(r *l0.CompatibleRoute) { r.MaxResponseBytes = 0 },
		"empty site name":     func(r *l0.CompatibleRoute) { r.OpenRouterSiteName = "" },
		"control site name":   func(r *l0.CompatibleRoute) { r.OpenRouterSiteName = "Exaix\r\nX" },
		"control site url":    func(r *l0.CompatibleRoute) { r.OpenRouterSiteURL = "https://exaix.dev\r\nX: y" },
		"unknown route kind":  func(r *l0.CompatibleRoute) { r.Kind = "" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			bad := route
			mutate(&bad)
			badReq := req
			badReq.Route = bad
			badPermit, gotDecision := AuthorizeEgress(egressCfg, []string{"openrouter.ai"}, badReq)
			if gotDecision.Allowed || badPermit.Valid() || gotDecision.Reason != leaf.ProviderProfileMismatch {
				t.Fatalf("AuthorizeEgress = %+v, permit valid=%t; want profile_mismatch",
					gotDecision, badPermit.Valid())
			}
			if evaluated := EvaluateEgress(egressCfg, []string{"openrouter.ai"}, badReq); evaluated != gotDecision {
				t.Fatalf("EvaluateEgress = %+v, want %+v", evaluated, gotDecision)
			}
		})
	}
}
