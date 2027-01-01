package broker

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func destinationEgressFixture(t *testing.T) (schemas.SecurityEgressConfig, []string, EgressDestinationRequest) {
	t.Helper()
	cfg := schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "go-registry", Origin: l0.RegistryOriginGo,
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		}},
	}
	return cfg, []string{"proxy.golang.org"}, EgressDestinationRequest{
		AttemptID: "dependency-run-1", TraceID: "run-1", ConfigGeneration: "gen-1",
		Origin: l0.RegistryOriginGo, Purpose: leaf.EgressPurposeGeneration,
		Classification: leaf.DataClassificationInternal, Ordinal: 1,
		Body: []byte("dependency-prefetch:go"),
	}
}

func TestAuthorizeDestinationEgressBindsRegistryEntry(t *testing.T) {
	t.Parallel()
	cfg, allowNet, req := destinationEgressFixture(t)
	binding, decision := AuthorizeDestinationEgress(cfg, allowNet, req)
	if !decision.Allowed || !binding.Valid() || decision.DestinationID != "go-registry" ||
		binding.DestinationID() != "go-registry" || binding.Origin() != l0.RegistryOriginGo ||
		binding.Purpose() != leaf.EgressPurposeGeneration ||
		binding.Classification() != leaf.DataClassificationInternal {
		t.Fatalf("binding = %+v, decision = %+v", binding, decision)
	}
}

func TestAuthorizeDestinationEgressRefusals(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		mutate     func(*schemas.SecurityEgressConfig, *[]string, *EgressDestinationRequest)
		wantReason leaf.ProviderReason
	}{
		{
			name: "unregistered origin",
			mutate: func(_ *schemas.SecurityEgressConfig, _ *[]string, req *EgressDestinationRequest) {
				req.Origin = l0.RegistryOriginNpm
			},
			wantReason: leaf.ProviderDestinationUnregistered,
		},
		{
			name: "allow_net missing host",
			mutate: func(_ *schemas.SecurityEgressConfig, allowNet *[]string, _ *EgressDestinationRequest) {
				*allowNet = []string{"127.0.0.1:43210"}
			},
			wantReason: leaf.ProviderNetPermissionDenied,
		},
		{
			name: "purpose not allowed",
			mutate: func(cfg *schemas.SecurityEgressConfig, _ *[]string, _ *EgressDestinationRequest) {
				cfg.Destinations[0].Purposes = []leaf.EgressPurpose{leaf.EgressPurpose("other")}
			},
			wantReason: leaf.ProviderPurposeNotAllowed,
		},
		{
			name: "classification ceiling",
			mutate: func(_ *schemas.SecurityEgressConfig, _ *[]string, req *EgressDestinationRequest) {
				req.Classification = leaf.DataClassificationRestricted
			},
			wantReason: leaf.ProviderClassificationDenied,
		},
		{
			name: "malformed origin",
			mutate: func(_ *schemas.SecurityEgressConfig, _ *[]string, req *EgressDestinationRequest) {
				req.Origin = "https://proxy.golang.org/"
			},
			wantReason: leaf.ProviderProfileMismatch,
		},
		{
			name: "mismatched body digest",
			mutate: func(_ *schemas.SecurityEgressConfig, _ *[]string, req *EgressDestinationRequest) {
				req.BodySHA256 = leaf.Digest(strings.Repeat("a", 64))
			},
			wantReason: leaf.ProviderScopeDenied,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, allowNet, req := destinationEgressFixture(t)
			tc.mutate(&cfg, &allowNet, &req)
			binding, decision := AuthorizeDestinationEgress(cfg, allowNet, req)
			if decision.Allowed || binding.Valid() || decision.Reason != tc.wantReason {
				t.Fatalf("decision = %+v, binding=%+v, want %s", decision, binding, tc.wantReason)
			}
		})
	}
}

func TestAuthorizeDestinationEgressBindsCanonicalQueryDigest(t *testing.T) {
	t.Parallel()
	cfg, allowNet, req := destinationEgressFixture(t)
	req.Body = nil
	req.Query = "timeout=25&offset=7"
	binding, decision := AuthorizeDestinationEgress(cfg, allowNet, req)
	sum := sha256.Sum256([]byte("offset=7&timeout=25"))
	want := leaf.Digest(hex.EncodeToString(sum[:]))
	if !decision.Allowed || !binding.Valid() || binding.BodySHA256() != want {
		t.Fatalf("decision = %+v, digest = %q, want canonical query digest %q",
			decision, binding.BodySHA256(), want)
	}
}

func TestAuthorizeDestinationEgressRefusesEmptyBodyAndQuery(t *testing.T) {
	t.Parallel()
	cfg, allowNet, req := destinationEgressFixture(t)
	req.Body = nil
	binding, decision := AuthorizeDestinationEgress(cfg, allowNet, req)
	if decision.Allowed || binding.Valid() || decision.Reason != leaf.ProviderScopeDenied {
		t.Fatalf("decision = %+v, binding valid = %v, want scope denied", decision, binding.Valid())
	}
	cfg, allowNet, req = destinationEgressFixture(t)
	req.BodySHA256 = leaf.Digest(strings.Repeat("a", 64))
	req.Body = nil
	req.Query = "timeout=25"
	_, decision = AuthorizeDestinationEgress(cfg, allowNet, req)
	if decision.Allowed || decision.Reason != leaf.ProviderScopeDenied {
		t.Fatalf("mismatched query digest decision = %+v, want scope denied", decision)
	}
}

func TestAuthorizeDestinationEgressAllowsRestrictedCeiling(t *testing.T) {
	t.Parallel()
	cfg, allowNet, req := destinationEgressFixture(t)
	cfg.Destinations[0].MaxClassification = leaf.DataClassificationRestricted
	req.Classification = leaf.DataClassificationRestricted
	binding, decision := AuthorizeDestinationEgress(cfg, allowNet, req)
	if !decision.Allowed || !binding.Valid() ||
		binding.Classification() != leaf.DataClassificationRestricted {
		t.Fatalf("binding = %+v, decision = %+v", binding, decision)
	}
}
