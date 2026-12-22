package l0

import (
	"encoding/json"
	"errors"
	"io/fs"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const fallbackFixturePath = "testdata/reference/provider_fallback.json"

type fallbackFixture struct {
	Suite           string `json:"suite"`
	ReferenceParent string `json:"reference_parent"`
	LockSHA256      string `json:"lock_sha256"`
	TSObservations  []struct {
		ID         string `json:"id"`
		ProviderID string `json:"provider_id"`
	} `json:"ts_observations"`
	ChainCases             []fallbackChainCase `json:"chain_cases"`
	NamedModelExpectations []json.RawMessage   `json:"named_model_expectations"`
}

type fallbackChainCase struct {
	ID          string             `json:"id"`
	Chain       []fallbackRouteRef `json:"chain"`
	Failed      fallbackRouteRef   `json:"failed"`
	Restriction string             `json:"restriction"`
	Want        []fallbackRouteRef `json:"want"`
	WantError   bool               `json:"want_error"`
}

type fallbackRouteRef struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
}

func routeIDFromRef(ref fallbackRouteRef) RouteID {
	return RouteID{Provider: leaf.ProviderType(ref.Provider), Model: ref.Model}
}

func routesFromRefs(refs []fallbackRouteRef) []RouteID {
	if refs == nil {
		return nil
	}
	out := make([]RouteID, 0, len(refs))
	for _, ref := range refs {
		out = append(out, routeIDFromRef(ref))
	}
	return out
}

func loadFallbackFixture(t *testing.T) fallbackFixture {
	t.Helper()
	if err := verifyReferenceManifest(referenceTree); err != nil {
		t.Fatal(err)
	}
	raw, err := fs.ReadFile(referenceTree, fallbackFixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var fixture fallbackFixture
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Suite != "provider-fallback-v1" || fixture.ReferenceParent != pinnedParent ||
		fixture.LockSHA256 != openRouterLockSHA256 {
		t.Fatalf("unexpected fallback provenance: %q %q %q",
			fixture.Suite, fixture.ReferenceParent, fixture.LockSHA256)
	}
	if len(fixture.TSObservations) == 0 || len(fixture.ChainCases) == 0 ||
		len(fixture.NamedModelExpectations) == 0 {
		t.Fatal("fallback fixture lacks required sections")
	}
	return fixture
}

func TestPlanFallbackChainOrder(t *testing.T) {
	fixture := loadFallbackFixture(t)
	if len(fixture.NamedModelExpectations) == 0 {
		t.Fatal("named-model activation expectations are missing")
	}
	assertFallbackFixtureCases(t, fixture)
	assertFallbackEdgeCases(t)
	assertRestrictionValidity(t)
}

func assertFallbackFixtureCases(t *testing.T, fixture fallbackFixture) {
	t.Helper()
	for _, tc := range fixture.ChainCases {
		t.Run(tc.ID, func(t *testing.T) { assertFallbackFixtureCase(t, tc) })
	}
}

func assertFallbackFixtureCase(t *testing.T, tc fallbackChainCase) {
	t.Helper()
	got, err := PlanFallback(routesFromRefs(tc.Chain), routeIDFromRef(tc.Failed),
		RouteRequest{Restriction: leaf.RouteRestriction(tc.Restriction)})
	if tc.WantError {
		if !errors.Is(err, ErrFallbackChainInvalid) || got != nil {
			t.Fatalf("got (%v, %v), want ErrFallbackChainInvalid", got, err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	want := routesFromRefs(tc.Want)
	if (got == nil) != (want == nil) || !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func assertFallbackEdgeCases(t *testing.T) {
	t.Helper()
	valid := []RouteID{
		{Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini"},
		{Provider: leaf.ProviderMock, Model: "mock-model"},
	}
	got, err := PlanFallback(valid, valid[0], RouteRequest{})
	if err != nil || !slices.Equal(got, valid[1:]) {
		t.Fatalf("valid fallback = %v, %v", got, err)
	}
	got, err = PlanFallback(valid, valid[1], RouteRequest{})
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("failed-last fallback = %#v, %v", got, err)
	}
	over := make([]RouteID, schemas.MaxFallbackChainLength+1)
	for index := range over {
		over[index] = RouteID{Provider: leaf.ProviderMock, Model: string(rune('a' + index))}
	}
	if _, err = PlanFallback(over, over[0], RouteRequest{}); !errors.Is(err, ErrFallbackChainInvalid) {
		t.Fatalf("over-long chain error = %v", err)
	}
}

func assertRestrictionValidity(t *testing.T) {
	t.Helper()
	for _, restriction := range []leaf.RouteRestriction{
		leaf.RouteRestrictionNone, leaf.RouteRestrictionPlanningToolRound, leaf.RouteRestrictionPortalContent,
	} {
		if !restriction.Valid() {
			t.Fatalf("%q must be valid", restriction)
		}
	}
	if leaf.RouteRestriction("unknown").Valid() {
		t.Fatal("unknown route restriction accepted")
	}
}
