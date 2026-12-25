package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	providerGuidePath   = "../../docs/provider-egress.md"
	providerReasonsPath = "../../internal/leaf/provider_completion.go"
	providerReasonType  = "ProviderReason"
	digitGroupSize      = 3
	// The provider.retry record names its cause in this field.
	providerRetryCauseField = "cause"
)

var (
	guideTOMLBlock   = regexp.MustCompile("(?s)```toml\n(.*?)```")
	guideDecisionRef = regexp.MustCompile(`\bD-\d+`)
	guideSecretValue = regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{8,}`)
)

// TestProviderEgressGuideExamples runs the guide examples through the real decoder and checks its stated contract.
func TestProviderEgressGuideExamples(t *testing.T) {
	t.Parallel()
	data, err := os.ReadFile(providerGuidePath)
	if err != nil {
		t.Fatal(err)
	}
	guide := string(data)
	assertGuideExamplesDecode(t, guide)
	assertGuideDefaults(t)
	for _, reason := range declaredStringConstants(t, providerReasonsPath, providerReasonType) {
		if !leaf.ProviderReason(reason).Valid() || !strings.Contains(guide, "`"+reason+"`") {
			t.Errorf("guide does not document the provider reason %q", reason)
		}
	}
	bounds := []string{
		groupDigits(attempt.MaxCompletionPromptBytes), groupDigits(attempt.MaxCompletionModelBytes),
		groupDigits(attempt.MaxCompletionContentBytes), groupDigits(attempt.MaxCompletionFrameBytes),
		groupDigits(schemas.DefaultEgressMaxPayloadBytes), groupDigits(schemas.MinEgressMaxPayloadBytes),
		groupDigits(schemas.MaxEgressMaxPayloadBytes), groupDigits(leaf.OpenaiCompatibleMaxResponseBytes),
		groupDigits(credential.MaxSecretBytes),
		strconv.Itoa(int(credential.DefaultCredentialLookupTimeout.Seconds())) + " s",
		"service " + credential.KeychainServiceName + " username " + credential.EnvDeepSeekAPIKey,
		credential.EnvCompatTestAPIKey, credential.EnvDBusSessionBusAddress,
		"`" + providerRetryCauseField + "`", "`" + string(daemon.ProviderSendStageDial) + "`",
		"`cost_usd`", "`deepseek-flash`", "`deepseek-v4-pro`", "`gpt-6-luna`",
		"`" + daemon.EventProviderAdmissionRefused + "`", "`provider.admission`",
		"`" + string(leaf.ProviderPricingUnavailable) + "`", "`" + string(leaf.ProviderBudgetExceeded) + "`",
	}
	for _, bound := range bounds {
		if !strings.Contains(guide, bound) {
			t.Errorf("guide does not state %q", bound)
		}
	}
	overlay := l0.PricingOverlay()
	for _, key := range []string{"deepseek:deepseek-flash", "deepseek:deepseek-v4-pro", "openai:gpt-6-luna"} {
		if _, ok := overlay[key]; !ok {
			t.Errorf("documented priced model %q is missing from PricingOverlay", key)
		}
	}
	for _, forbidden := range []string{"Phase ", "TypeScript", "/home/", "exaix-dev-docs"} {
		if strings.Contains(guide, forbidden) {
			t.Errorf("guide must not mention %q", forbidden)
		}
	}
	if ref := guideDecisionRef.FindString(guide); ref != "" {
		t.Errorf("guide must not mention decision reference %q", ref)
	}
	assertGuideTextSafe(t, guide)
}

// assertGuideTextSafe checks that the guide is valid UTF-8 without control characters or secret values.
func assertGuideTextSafe(t *testing.T, guide string) {
	t.Helper()
	if !utf8.ValidString(guide) {
		t.Error("guide is not valid UTF-8")
	}
	for _, r := range guide {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			t.Errorf("guide contains control character %U", r)
			break
		}
	}
	if secret := guideSecretValue.FindString(guide); secret != "" {
		t.Errorf("guide contains a secret value %q", secret)
	}
}

// assertGuideExamplesDecode decodes every TOML example and resolves its route to a registered origin.
func assertGuideExamplesDecode(t *testing.T, guide string) {
	t.Helper()
	profiles := map[schemas.CompatibleChatProfile]bool{}
	openRouter := false
	for _, match := range guideTOMLBlock.FindAllStringSubmatch(guide, -1) {
		cfg, err := schemas.DecodeConfig([]byte(match[1]), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("guide example does not decode: %v\n%s", err, match[1])
		}
		if cfg.AI != nil && cfg.AI.Provider == string(leaf.ProviderMock) {
			assertGuideMockExample(t, cfg, match[1])
			continue
		}
		openRouter = assertGuideRemoteExample(t, cfg, match[1], profiles) || openRouter
	}
	for _, want := range []schemas.CompatibleChatProfile{
		schemas.CompatibleProfileLocalTest, schemas.CompatibleProfileDeepSeek,
	} {
		if !profiles[want] {
			t.Errorf("guide has no decoding example for profile %s", want)
		}
	}
	if !openRouter {
		t.Error("guide has no OpenRouter route example")
	}
}

// assertGuideRemoteExample resolves each planned route, checks its origin, and reports an OpenRouter route.
func assertGuideRemoteExample(
	t *testing.T, cfg schemas.Config, example string, profiles map[schemas.CompatibleChatProfile]bool,
) bool {
	t.Helper()
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("guide example has no route plan: %v\n%s", err, example)
	}
	selection := l0.PrimarySelection(plan, cfg.AI, env)
	if primary, primaryErr := l0.ResolveRouteForSelection(cfg, plan, selection); primaryErr != nil {
		t.Fatalf("guide example has no primary route: %v\n%s", primaryErr, example)
	} else {
		assertGuideRouteAllowed(t, cfg, primary, example)
	}
	coveredOpenRouter := false
	for _, routeID := range plan.Chain {
		routeSelection := selection
		routeSelection.Provider = routeID.Provider
		routeSelection.Model = routeID.Model
		routeSelection.RouteID = routeID
		route, resolveErr := l0.ResolveRouteForSelection(cfg, plan, routeSelection)
		if resolveErr != nil {
			t.Fatalf("guide example has no route %s: %v\n%s", routeID.Key(), resolveErr, example)
		}
		assertGuideRouteAllowed(t, cfg, route, example)
		if route.Kind == l0.RouteKindOpenRouter {
			coveredOpenRouter = true
			continue
		}
		profiles[route.Profile] = true
	}
	return coveredOpenRouter
}

// assertGuideRouteAllowed checks that one route origin is registered and allowed by allow_net.
func assertGuideRouteAllowed(
	t *testing.T, cfg schemas.Config, route l0.CompatibleRoute, example string,
) {
	t.Helper()
	origin, err := leaf.ParseCanonicalEgressOrigin(route.Origin)
	if err != nil {
		t.Fatalf("guide example route origin %q is invalid: %v\n%s", route.Origin, err, example)
	}
	registered := false
	for _, destination := range cfg.Security.Egress.Destinations {
		registered = registered || destination.Origin == route.Origin
	}
	if !registered || !origin.AllowedByNet(cfg.System.AllowNet) {
		t.Errorf("guide example for %s does not register and allow its origin %s", route.Profile, route.Origin)
	}
	if route.Kind == l0.RouteKindOpenRouter && route.Origin != l0.OpenRouterOrigin {
		t.Errorf("guide OpenRouter example origin = %q, want %q", route.Origin, l0.OpenRouterOrigin)
	}
}

// assertGuideMockExample checks that a mock example selects the recorded mock and opens no egress.
func assertGuideMockExample(t *testing.T, cfg schemas.Config, example string) {
	t.Helper()
	selection, err := l0.ResolveProviderSelection(cfg.AI, l0.SelectionEnv{})
	if err != nil || selection.Provider != leaf.ProviderMock ||
		selection.EffectiveMockStrategy() != leaf.MockStrategyRecorded ||
		len(cfg.Security.Egress.Destinations)+len(cfg.System.AllowNet) != 0 {
		t.Errorf("guide mock example = %+v, %v\n%s", selection, err, example)
	}
}

// assertGuideDefaults checks the closed defaults that the guide states for a configuration without egress.
func assertGuideDefaults(t *testing.T) {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Security.Egress.Destinations) != 0 || len(cfg.System.AllowNet) != 0 ||
		cfg.Security.Egress.MaxPayloadBytes != schemas.DefaultEgressMaxPayloadBytes {
		t.Fatalf("default egress = %+v, allow_net = %v", cfg.Security.Egress, cfg.System.AllowNet)
	}
}

// declaredStringConstants parses one Go source and returns the value of every constant of the named type.
func declaredStringConstants(t *testing.T, path, typeName string) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	var reasons []string
	ast.Inspect(file, func(node ast.Node) bool {
		spec, ok := node.(*ast.ValueSpec)
		if !ok {
			return true
		}
		typ, ok := spec.Type.(*ast.Ident)
		if !ok || typ.Name != typeName {
			return true
		}
		reasons = append(reasons, stringLiterals(t, spec.Values)...)
		return true
	})
	if len(reasons) == 0 {
		t.Fatalf("no %s constant found in %s", typeName, path)
	}
	return reasons
}

// stringLiterals returns the unquoted value of every string literal in values.
func stringLiterals(t *testing.T, values []ast.Expr) []string {
	t.Helper()
	var out []string
	for _, value := range values {
		if literal, isLiteral := value.(*ast.BasicLit); isLiteral && literal.Kind == token.STRING {
			text, err := strconv.Unquote(literal.Value)
			if err != nil {
				t.Fatal(err)
			}
			out = append(out, text)
		}
	}
	return out
}

// groupDigits formats n with a comma between each group of three digits.
func groupDigits(n int) string {
	digits := strconv.Itoa(n)
	var out strings.Builder
	for index, digit := range digits {
		if index > 0 && (len(digits)-index)%digitGroupSize == 0 {
			out.WriteByte(',')
		}
		out.WriteRune(digit)
	}
	return out.String()
}
