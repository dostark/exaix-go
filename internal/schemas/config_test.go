package schemas

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func TestAbsentModelsDeriveFromAI(t *testing.T) {
	t.Parallel()

	t.Run("derives from explicit ai section", func(t *testing.T) {
		t.Parallel()
		raw := []byte("[system]\nroot = \"/workspace\"\n\n[ai]\n" +
			"provider = \"anthropic\"\nmodel = \"claude-sonnet-4-6\"\n" +
			"timeout_ms = 45000\nmax_tokens = 4096\ntemperature = 0.2\n" +
			"base_url = \"https://api.anthropic.com\"\n")
		cfg := mustDecodeConfig(t, raw)
		want := NamedModelConfig{
			Provider: "anthropic", Model: "claude-sonnet-4-6", TimeoutMs: Set(45000.0),
			MaxTokens: Set(4096.0), Temperature: Set(0.2), BaseURL: Set("https://api.anthropic.com"),
		}
		assertModelBindings(t, cfg.Models, map[string]NamedModelConfig{
			"default": want, "fast": want, "local": {Provider: "ollama", Model: "llama3.2", TimeoutMs: Set(120000.0)},
		})
	})

	t.Run("uses historical defaults when ai and models are absent", func(t *testing.T) {
		t.Parallel()
		cfg := mustDecodeConfig(t, []byte("[system]\nroot = \"/workspace\"\n"))
		want := NamedModelConfig{Provider: "google", Model: "gemini-3.8-flash", TimeoutMs: Set(30000.0)}
		assertModelBindings(t, cfg.Models, map[string]NamedModelConfig{
			"default": want, "fast": want, "local": {Provider: "ollama", Model: "llama3.2", TimeoutMs: Set(120000.0)},
		})
	})

	t.Run("openai-chat omits derived model when ai.model is absent", func(t *testing.T) {
		t.Parallel()
		raw := []byte("[system]\nroot = \"/workspace\"\n\n[ai]\nprovider = \"openai-chat\"\n" +
			"[ai.compatible]\nprofile = \"openai\"\n")
		cfg := mustDecodeConfig(t, raw)
		want := NamedModelConfig{
			Provider:   "openai-chat",
			Compatible: &CompatibleChatOverride{Profile: Set(CompatibleChatProfile("openai"))},
		}
		assertModelBindings(t, cfg.Models, map[string]NamedModelConfig{
			"default": want, "fast": want, "local": {Provider: "ollama", Model: "llama3.2", TimeoutMs: Set(120000.0)},
		})
	})
}

func TestSuppliedModelsAreKeptUnchanged(t *testing.T) {
	t.Parallel()
	raw := []byte("[system]\nroot = \"/workspace\"\n\n" +
		"[ai]\nprovider = \"anthropic\"\nmodel = \"claude-sonnet-4-6\"\n\n" +
		"[models.default]\nprovider = \"mock\"\nmodel = \"mock-model\"\ntimeout_ms = 5000\n\n" +
		"[models.custom]\nprovider = \"openai\"\nmodel = \"gpt-5\"\n")
	cfg := mustDecodeConfig(t, raw)
	assertModelBindings(t, cfg.Models, map[string]NamedModelConfig{
		"default": {Provider: "mock", Model: "mock-model", TimeoutMs: Set(5000.0)},
		"custom":  {Provider: "openai", Model: "gpt-5"},
	})
	empty := mustDecodeConfig(t, []byte("[system]\n[ai]\nprovider = 'mock'\n[models]"))
	assertModelBindings(t, empty.Models, map[string]NamedModelConfig{})
}

func assertModelBindings(t *testing.T, got, want map[string]NamedModelConfig) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("model bindings: got %+v, want %+v", got, want)
	}
}

func TestRealConfigurationFilesDecode(t *testing.T) {
	t.Parallel()
	dir := filepath.Join("testdata", "config")
	files := listTOMLFixtures(t, dir)
	decoder := registeredDecoder(t, "config.ConfigSchema")
	reference := readOperationalReference(t)
	if want := slices.Sorted(maps.Keys(reference.Fixtures)); !slices.Equal(files, want) {
		t.Fatalf("fixture names: got %v, reference has %v", files, want)
	}
	for _, name := range files {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			val, err := decoder(raw, DefaultLimits())
			if err != nil {
				t.Fatalf("ConfigSchema rejected %s: %v", name, err)
			}
			cfg, ok := val.(Config)
			if !ok {
				t.Fatalf("decoded %s as %T, want Config", name, val)
			}
			want := maps.Clone(reference.Defaults)
			maps.Copy(want, reference.Fixtures[name])
			got := operationalProjection(cfg)
			maps.Copy(got, configFileProjection(cfg))
			assertOperationalValues(t, got, want)
		})
	}
}

// configFileProjection holds the sections that real configuration files author: system, agents, the
// derived or supplied model bindings, and the ai section. Keys match the wire names of the reference.
func configFileProjection(cfg Config) map[string]any {
	system := map[string]any{
		"root": cfg.System.Root, "log_level": string(cfg.System.LogLevel), "schema_version": cfg.System.SchemaVersion,
	}
	if cfg.System.Version.IsSet() {
		system["version"] = cfg.System.Version.Value
	}
	if cfg.System.HasAllowNet {
		system["allow_net"] = cfg.System.AllowNet
	}
	models := map[string]any{}
	for slot, m := range cfg.Models {
		entry := map[string]any{"provider": m.Provider}
		setIfPresent(entry, "model", m.Model)
		setIfSet(entry, "timeout_ms", m.TimeoutMs)
		setIfSet(entry, "max_tokens", m.MaxTokens)
		setIfSet(entry, "temperature", m.Temperature)
		setIfSet(entry, "base_url", m.BaseURL)
		if m.Compatible != nil {
			entry["compatible"] = compatibleProjection(*m.Compatible)
		}
		models[slot] = entry
	}
	out := map[string]any{
		"system": system, "models": models,
		"agents": map[string]any{
			"default_model": cfg.Agents.DefaultModel, "timeout_sec": cfg.Agents.TimeoutSec,
			"max_iterations": cfg.Agents.MaxIterations,
		},
	}
	if ai := cfg.AI; ai != nil {
		entry := map[string]any{"provider": ai.Provider}
		setIfSet(entry, "model", ai.Model)
		if ai.Compatible != nil {
			entry["compatible"] = compatibleProjection(*ai.Compatible)
		}
		if ai.Mock != nil {
			mock := map[string]any{"strategy": string(ai.Mock.Strategy)}
			setIfSet(mock, "fixtures_dir", ai.Mock.FixturesDir)
			entry["mock"] = mock
		}
		out["ai"] = entry
	}
	return out
}

func compatibleProjection(c CompatibleChatOverride) map[string]any {
	out := map[string]any{}
	if c.Profile.IsSet() {
		out["profile"] = string(c.Profile.Value)
	}
	setIfSet(out, "endpoint", c.Endpoint)
	setIfSet(out, "model", c.Model)
	setIfSet(out, "allow_insecure_loopback", c.AllowInsecureLoopback)
	return out
}

func setIfSet[T any](dst map[string]any, key string, f Field[T]) {
	if f.IsSet() {
		dst[key] = f.Value
	}
}

func setIfPresent(dst map[string]any, key, value string) {
	if value != "" {
		dst[key] = value
	}
}

func TestAIConfigAndModelIntentDecoders(t *testing.T) {
	t.Parallel()

	t.Run("accepts valid ai_config and intent values", func(t *testing.T) {
		t.Parallel()
		if got := assertDecodeOK(t, "model_intent.EffortTierSchema", `"xhigh"`); got != EffortTierXHigh {
			t.Fatalf("EffortTierSchema = %v, want %q", got, EffortTierXHigh)
		}
		if got := assertDecodeOK(t, "model_intent.EffortDeclarationSchema", `"auto"`); got != EffortDeclarationAuto {
			t.Fatalf("EffortDeclarationSchema = %v, want %q", got, EffortDeclarationAuto)
		}
		compat := "profile = \"self-hosted\"\nendpoint = \"http://localhost:8000\"\n" +
			"model = \"qwen\"\nkey_env = \"LOCAL_KEY\"\n"
		assertDecodeOK(t, "ai_config.CompatibleChatConfigSchema", compat)
		assertDecodeOK(t, "ai_config.CompatibleChatOverrideSchema", "profile = \"openai\"\n")
		assertDecodeOK(t, "ai_config.AiConfigSchema", "provider = \"mock\"\ntemperature = 1.5\n")
	})

	t.Run("rejects invalid compatible chat and ai config", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, decoder, raw string
			code               IssueCode
		}{
			{
				"self-hosted missing endpoint", "ai_config.CompatibleChatConfigSchema",
				"profile = \"self-hosted\"\nmodel = \"qwen\"\n", IssueCustom,
			},
			{
				"non-self-hosted key_env", "ai_config.CompatibleChatConfigSchema",
				"profile = \"openai\"\nkey_env = \"MY_KEY\"\n", IssueCustom,
			},
			{
				"strict unknown override", "ai_config.CompatibleChatOverrideSchema",
				"profile = \"openai\"\nextra = 1\n", IssueUnrecognizedKeys,
			},
			{"temperature above max", "ai_config.AiConfigSchema", "temperature = 2.5\n", IssueTooBig},
			{"bad effort tier", "model_intent.EffortTierSchema", `"extreme"`, IssueInvalidValue},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				assertValidationIssue(t, tc.decoder, tc.raw, tc.code)
			})
		}
	})
}

func TestModelBindingDecoders(t *testing.T) {
	t.Parallel()

	t.Run("accepts valid binding schemas", func(t *testing.T) {
		t.Parallel()
		validCases := []struct {
			name, decoder, raw string
		}{
			{"transport", "model_binding.BindingTransportSchema", `"local"`},
			{"capability", "model_binding.ModelCapabilitySchema", `"native_tools"`},
			{"service headers", "model_binding.ServiceHeadersSchema", `{"x-client-id":"exaix","user-agent":"exaix/1"}`},
			{
				"catalog service", "model_binding.CatalogServiceSchema",
				`{"adapter":"openai-chat","transport":"local","interface":"api","serves":{"openai/gpt-5":"gpt-5"}}`,
			},
			{
				"binding catalog", "model_binding.BindingCatalogSchema",
				`{"models":{"openai/gpt-5":{"model_provider":"openai"}},"preferences":{"openai":["openai-direct"]}}`,
			},
			{
				"binding spec", "model_binding.BindingSpecSchema",
				`{"service":"openai-direct","model":"openai/gpt-5",` +
					`"transport":"cloud","effort":"auto","thinking":"true"}`,
			},
			{
				"bindings table", "model_binding.BindingsTableSchema",
				`{"default":{"service":"openai-direct"},"flow:build/step:plan":{"effort":"high"}}`,
			},
		}
		for _, tc := range validCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				assertDecodeOK(t, tc.decoder, tc.raw)
			})
		}
	})

	t.Run("rejects invalid binding inputs", func(t *testing.T) {
		t.Parallel()
		tooManyHdrs := `{"x-a":"1","x-b":"2","x-c":"3","x-d":"4","x-e":"5",` +
			`"x-f":"6","x-g":"7","x-h":"8","x-i":"9"}`
		invalidCases := []struct {
			name, decoder, raw string
			code               IssueCode
		}{
			{"credential header", "model_binding.ServiceHeadersSchema", `{"x-api-key":"secret"}`, IssueCustom},
			{"too many headers", "model_binding.ServiceHeadersSchema", tooManyHdrs, IssueCustom},
			{
				"strict unknown spec key", "model_binding.BindingSpecSchema",
				`{"service":"ok","extra":true}`, IssueUnrecognizedKeys,
			},
			{
				"bad selector key", "model_binding.BindingsTableSchema",
				`{"BAD_KEY":{"service":"ok"}}`, IssueInvalidString,
			},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				assertValidationIssue(t, tc.decoder, tc.raw, tc.code)
			})
		}
	})
}

func TestSessionDelegateAndBudgetDecoders(t *testing.T) {
	t.Parallel()
	assertDecodeOK(t, "session_delegate.SessionToolSchema", `"claude-code"`)
	assertDecodeOK(t, "session_delegate.SessionLaunchModeSchema", `"headless"`)
	assertDecodeOK(t, "session_delegate.SessionTokenBudgetSchema",
		"max_input_tokens=100\nmax_output_tokens=50\nmax_total_tokens=150\n")
	assertDecodeOK(t, "session_delegate.CliDelegateProviderToolsSchema", "codex_sandbox=\"read-only\"\n")
	assertDecodeOK(t, "session_delegate.CliDelegateConfigSchema", "tool=\"codex\"\n")
	assertDecodeOK(t, "session_delegate.SessionDelegateConfigSchema",
		"tool=\"claude-code\"\ngates=[\"code_changes\"]\n")
	bp := assertDecodeOK(t, "prompt_budget.ZBudgetPolicy", "costTargetTokens = 8000\n")
	policy, ok := bp.(BudgetPolicy)
	if !ok || !policy.Cloud || !policy.Local || policy.CostTargetTokens.Value != 8000 {
		t.Fatalf("ZBudgetPolicy = %#v, want cloud=true local=true costTarget=8000", bp)
	}
	assertValidationIssue(t, "prompt_budget.ZBudgetPolicy", "costTargetTokens = 100\n", IssueTooSmall)
	assertValidationIssue(t, "session_delegate.CliDelegateProviderToolsSchema",
		"unknown_flag = true\n", IssueUnrecognizedKeys)
}

func TestConfigSubSchemasAndRefinements(t *testing.T) {
	t.Parallel()

	t.Run("sub-schemas accept defaults and valid inputs", func(t *testing.T) {
		t.Parallel()
		assertConfigSubSchemaDefaults(t)
	})

	t.Run("rejects retired keys, stale flow path, and violated invariants", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name, decoder, raw, path string
			code                     IssueCode
		}{
			{"lint escape", "config.LintSettingsSchema", "policy_root = \"../etc\"\n", "policy_root", IssueCustom},
			{"lint strict unknown", "config.LintSettingsSchema", "extra = 1\n", "", IssueUnrecognizedKeys},
			{
				"otel bad protocol", "config.OtelExportConfigSchema",
				"protocol = \"grpc\"\n", "protocol", IssueInvalidValue,
			},
			{
				"retired model_presets", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[model_presets.S]\nmax_cost_per_mtok=1\n",
				"model_presets", IssueInvalidType,
			},
			{
				"stale paths.flows", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\nflows=\"Flows\"\n", "paths.flows", IssueCustom,
			},
			{
				"deps inside .exa", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\".exa/deps\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps traversal", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"../escape\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps absolute", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"/cache\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps unclean", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"cache//deps\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps daemon socket", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"cache/daemon.sock\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps empty", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps dot", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\".\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps control character", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"cache\\u0001deps\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps backslash", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps='cache\\deps'\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps colon", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\ndeps=\"cache:deps\"\n", "paths.deps", IssueInvalidValue,
			},
			{
				"deps inside custom runtime", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\nruntime=\"state\"\ndeps=\"state/deps\"\n",
				"paths.deps", IssueInvalidValue,
			},
			{
				"deps equal custom runtime", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\nruntime=\"state\"\ndeps=\"state\"\n",
				"paths.deps", IssueInvalidValue,
			},
			{
				"deps ancestor of custom runtime", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[paths]\nruntime=\"state/nested\"\ndeps=\"state\"\n",
				"paths.deps", IssueInvalidValue,
			},
			{
				"response calls below turn cap", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[tools]\nmax_calls_per_turn=8\nmax_response_calls=4\n",
				"tools.max_response_calls", IssueCustom,
			},
			{
				"unknown default_model", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[agents]\ndefault_model=\"missing\"\n",
				"agents.default_model", IssueCustom,
			},
			{
				"unknown fallback target", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[provider_strategy.fallback_chains]\nbad=[\"missing\"]\n",
				"provider_strategy.fallback_chains.bad[0]", IssueCustom,
			},
			{
				"dogfood reserve >= input", "config.ConfigSchema",
				"[system]\nroot=\"/w\"\n[dogfood.context]\nmax_input_tokens=1000\noutput_reserve_tokens=1000\n",
				"dogfood.context.output_reserve_tokens", IssueCustom,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				assertValidationIssueAt(t, tc.decoder, tc.raw, tc.path, tc.code)
			})
		}
	})

	t.Run("validDepsConfigPath rejects invalid UTF-8", func(t *testing.T) {
		t.Parallel()
		if validDepsConfigPath("cache/\xffdeps") {
			t.Fatal("validDepsConfigPath accepted invalid UTF-8")
		}
	})
}

func TestPathsDepsConfigDefaultsAndAcceptsLocalPaths(t *testing.T) {
	t.Parallel()
	defaults := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n"))
	if defaults.Paths.Deps != defaultPathDeps {
		t.Fatalf("default paths.deps = %q, want %q", defaults.Paths.Deps, defaultPathDeps)
	}
	if defaultPathDeps == defaultPathRuntime || strings.HasPrefix(defaultPathDeps+"/", defaultPathRuntime+"/") {
		t.Fatalf("default paths.deps %q lies under paths.runtime %q", defaultPathDeps, defaultPathRuntime)
	}
	for _, configured := range []string{"cache/deps", "deps-cache", ".exa-deps/run"} {
		cfg := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n[paths]\ndeps = \""+configured+"\"\n"))
		if cfg.Paths.Deps != configured {
			t.Fatalf("paths.deps = %q, want %q", cfg.Paths.Deps, configured)
		}
	}
	customRuntime := mustDecodeConfig(t, []byte(
		"[system]\nroot = \"/w\"\n[paths]\nruntime = \"state\"\ndeps = \"cache/deps\"\n"))
	if customRuntime.Paths.Deps != "cache/deps" || customRuntime.Paths.Runtime != "state" {
		t.Fatalf("custom paths runtime=%q deps=%q, want state/cache/deps",
			customRuntime.Paths.Runtime, customRuntime.Paths.Deps)
	}
}

func assertConfigSubSchemaDefaults(t *testing.T) {
	t.Helper()
	lintVal, ok := assertDecodeOK(t, "config.LintSettingsSchema", "").(LintSettings)
	if !ok || lintVal.PolicyRoot != "lint" {
		t.Fatalf("LintSettings.PolicyRoot = %q, want lint", lintVal.PolicyRoot)
	}
	otelVal, ok := assertDecodeOK(t, "config.OtelExportConfigSchema", "").(OtelExportConfig)
	if !ok || otelVal.Protocol != "http/json" {
		t.Fatalf("OtelExportConfig.Protocol = %q, want http/json", otelVal.Protocol)
	}
	toolsVal, ok := assertDecodeOK(t, "config.ToolsConfigSchema", "").(ToolsConfig)
	if !ok || toolsVal.ParallelCalls != leaf.ToolsRoundModeAuto {
		t.Fatalf("ToolsConfig.ParallelCalls = %q, want auto", toolsVal.ParallelCalls)
	}
	regVal, ok := assertDecodeOK(t, "config.ModelRegistryConfigSchema", "enabled = true\n").(ModelRegistryConfig)
	if !ok || !regVal.Enabled {
		t.Fatal("ModelRegistryConfig.Enabled = false, want true")
	}
}

func mustDecodeConfig(t *testing.T, raw []byte) Config {
	t.Helper()
	cfg, err := DecodeConfig(raw, DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig failed: %v", err)
	}
	return cfg
}

func listTOMLFixtures(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	var files []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".toml") {
			files = append(files, entry.Name())
		}
	}
	if len(files) == 0 {
		t.Fatalf("no .toml fixtures found in %s", dir)
	}
	return files
}

func assertDecodeOK(t *testing.T, decoderName, raw string) any {
	t.Helper()
	val, err := registeredDecoder(t, decoderName)([]byte(raw), DefaultLimits())
	if err != nil {
		t.Fatalf("%s failed: %v", decoderName, err)
	}
	return val
}

func assertValidationIssue(t *testing.T, decoderName, raw string, wantCode IssueCode) {
	t.Helper()
	_, err := registeredDecoder(t, decoderName)([]byte(raw), DefaultLimits())
	verr, ok := errors.AsType[*ValidationError](err)
	if !ok || len(verr.Issues) == 0 || verr.Issues[0].Code != wantCode {
		t.Fatalf("got %v, want ValidationError with code %q", err, wantCode)
	}
}

func assertValidationIssueAt(t *testing.T, decoderName, raw, wantPath string, wantCode IssueCode) {
	t.Helper()
	_, err := registeredDecoder(t, decoderName)([]byte(raw), DefaultLimits())
	assertIssueAt(t, err, wantPath, wantCode)
}

func assertIssueAt(t *testing.T, err error, wantPath string, wantCode IssueCode) {
	t.Helper()
	verr, ok := errors.AsType[*ValidationError](err)
	if !ok || len(verr.Issues) == 0 {
		t.Fatalf("got %v, want ValidationError with code %q at %q", err, wantCode, wantPath)
	}
	for _, iss := range verr.Issues {
		if iss.Code == wantCode && iss.Path.String() == wantPath {
			return
		}
	}
	t.Fatalf("got issues %+v, want code %q at %q", verr.Issues, wantCode, wantPath)
}

func TestOllamaAIDerivesLlamaDefaultWithoutTimeout(t *testing.T) {
	t.Parallel()
	cfg := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n[ai]\nprovider = \"ollama\"\n"))
	def, ok := cfg.Models["default"]
	if !ok || def.Provider != "ollama" || def.Model != "llama3.2" || !def.TimeoutMs.IsAbsent() {
		t.Fatalf("ollama derived default = %+v, want ollama/llama3.2 with absent timeout", def)
	}
	fast := cfg.Models["fast"]
	if fast.Provider != "ollama" || fast.Model != "llama3.2" {
		t.Fatalf("ollama derived fast = %+v, want ollama/llama3.2", fast)
	}
}

func TestConfigAuditSkillsValidation(t *testing.T) {
	t.Parallel()
	def := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n"))
	if def.Skills.MainMaxBytes != 262144 || def.Skills.ReferenceMaxCount != 16 || len(def.Skills.Roots) != 0 {
		t.Fatalf("default skills = %+v, want MainMaxBytes=262144 ReferenceMaxCount=16 empty roots", def.Skills)
	}
	withRoots := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n"+
		"[[skills.roots]]\nkind = \"dogfood\"\npath = \"/opt/skills\"\n"+
		"[[skills.roots]]\nkind = \"blueprint\"\npath = \"Blueprints/Skills\"\n"))
	if len(withRoots.Skills.Roots) != 2 || withRoots.Skills.Roots[0].Kind != leaf.SkillRootDogfood {
		t.Fatalf("skills.roots = %+v, want 2 ordered roots", withRoots.Skills.Roots)
	}
	badSkills := []string{
		"[system]\nroot=\"/w\"\n[[skills.roots]]\nkind=\"eval_overlay\"\npath=\"x\"\n",
		"[system]\nroot=\"/w\"\n[[skills.roots]]\nkind=\"learned\"\npath=\"\"\n",
		"[system]\nroot=\"/w\"\n[[skills.roots]]\nkind=\"learned\"\npath=\"x\"\nextra=true\n",
		"[system]\nroot=\"/w\"\n[skills]\nmain_max_bytes=10\n",
		"[system]\nroot=\"/w\"\n[skills]\nreference_max_count=-1\n",
		"[system]\nroot=\"/w\"\n[skills]\nfallback_max_keywords=0\n",
	}
	assertAllConfigsRejected(t, badSkills)
}

func TestConfigAuditFlowAndOpenRouterValidation(t *testing.T) {
	t.Parallel()
	cfg := mustDecodeConfig(t, []byte("[system]\nroot=\"/w\"\n[flow]\nnamespace_prompt_max_bytes=2048\n"))
	if cfg.Flow == nil || cfg.Flow.NamespacePromptMaxBytes.Value != 2048 || cfg.Flow.MaxGateEvaluations != 10 {
		t.Fatalf("flow = %+v, want namespace_prompt_max_bytes=2048 max_gate_evaluations=10", cfg.Flow)
	}
	assertAllConfigsRejected(t, []string{
		"[system]\nroot=\"/w\"\n[flow]\nnamespace_prompt_max_bytes=1023\n",
		"[system]\nroot=\"/w\"\n[flow]\nnamespace_prompt_max_bytes=65537\n",
		"[system]\nroot=\"/w\"\n[flow]\nnamespace_prompt_max_bytes=0\n",
		"[system]\nroot=\"/w\"\n[flow]\nnamespace_prompt_max_bytes=-1\n",
	})
	orCfg := mustDecodeConfig(t, []byte("[system]\nroot=\"/w\"\n"+
		"[ai_openrouter]\ncache_control=false\n"+
		"[ai_openrouter.routing.provider]\nrequire_parameters=false\nallow_fallbacks=true\n"+
		"quantizations=[\"fp8\",\"bf16\"]\n"+
		"[ai_anthropic]\ndefault_model=\"claude-sonnet-4-6\"\nmax_tokens_default=8192\n"+
		"[ai_vertex]\nregion=\"us-central1\"\n"))
	orRaw, ok := orCfg.ProviderOptions[string(leaf.ProviderOpenRouter)]
	if !ok || orRaw.Kind != KindMap || orRaw.Fields["cache_control"].Bool ||
		orRaw.Fields["routing"].Kind != KindMap {
		t.Fatalf("ProviderOptions[%q] = %+v; want cache_control=false and routing", leaf.ProviderOpenRouter, orRaw)
	}
	if _, hasAnthropic := orCfg.ProviderOptions[string(leaf.ProviderAnthropic)]; !hasAnthropic {
		t.Fatalf("missing ProviderOptions[%q]", leaf.ProviderAnthropic)
	}
	if _, hasVertex := orCfg.ProviderOptions[string(leaf.ProviderVertex)]; !hasVertex {
		t.Fatalf("missing ProviderOptions[%q]", leaf.ProviderVertex)
	}
	assertAllConfigsRejected(t, []string{
		"[system]\nroot=\"/w\"\n[ai_openrouter]\ncache_control=\"false\"\n",
		"[system]\nroot=\"/w\"\n[ai_openrouter.routing.provider]\nrequire_parameters=\"yes\"\n",
		"[system]\nroot=\"/w\"\n[ai_openrouter.routing.provider]\nallow_fallbacks=1\n",
		"[system]\nroot=\"/w\"\n[ai_openrouter.routing.provider]\nquantizations=[\"fp7\"]\n",
		"[system]\nroot=\"/w\"\n[ai_anthropic]\nmax_tokens_default=0\n",
	})
}

func TestConfigAuditHitlValidation(t *testing.T) {
	t.Parallel()
	cfg := mustDecodeConfig(t, []byte("[system]\nroot=\"/w\"\n[hitl]\nenabled=true\n"+
		"[[hitl.mandatory_rules]]\ntool=\"Write\"\npath_pattern=\"**/.env*\"\n"+
		"[[hitl.mandatory_rules]]\ntool=\"grep_search\"\npath_pattern=\"**/*.ts\"\n"))
	if !cfg.Hitl.Enabled || len(cfg.Hitl.MandatoryRules) != 2 {
		t.Fatalf("hitl = %+v, want enabled with 2 rules", cfg.Hitl)
	}
	if cfg.Hitl.MandatoryRules[0].Tool != "write_file" || cfg.Hitl.MandatoryRules[1].Tool != "search_text" {
		t.Fatalf("canonicalized tools = %+v, want write_file and search_text", cfg.Hitl.MandatoryRules)
	}
	assertAllConfigsRejected(t, []string{
		"[system]\nroot=\"/w\"\n[[hitl.mandatory_rules]]\ntool=\"list_symbols\"\n",
		"[system]\nroot=\"/w\"\n[[hitl.mandatory_rules]]\ntool=\"deno_task\"\n",
		"[system]\nroot=\"/w\"\n[[hitl.mandatory_rules]]\ntool=\"who_depends_on\"\n",
	})
}

func TestOpenRouterProviderRoutingPinsRejectBlankValues(t *testing.T) {
	t.Parallel()
	cfg := mustDecodeConfig(t, []byte("[system]\nroot=\"/w\"\n"+
		"[ai_openrouter.routing.provider]\norder=[\"OpenAI\"]\nonly=[\"openai\"]\nignore=[\"other\"]\n"))
	if _, ok := cfg.ProviderOptions[string(leaf.ProviderOpenRouter)]; !ok {
		t.Fatalf("missing openrouter provider options")
	}
	cases := []struct {
		name string
		line string
		path string
	}{
		{"blank order", `order=[""]`, "ai_openrouter.routing.provider.order[0]"},
		{"whitespace order", `order=["   "]`, "ai_openrouter.routing.provider.order[0]"},
		{"second blank only entry", `only=["openai", "\t"]`, "ai_openrouter.routing.provider.only[1]"},
		{"blank ignore", `ignore=[" "]`, "ai_openrouter.routing.provider.ignore[0]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := "[system]\nroot=\"/w\"\n[ai_openrouter.routing.provider]\n" + tc.line + "\n"
			assertValidationIssueAt(t, "config.ConfigSchema", raw, tc.path, IssueInvalidString)
		})
	}
}

//nolint:gocyclo // The test checks defaults, explicit fields and every validation rejection together.
func TestOpenRouterConfigDefaultsAndValidation(t *testing.T) {
	t.Parallel()
	defaults := DefaultAIOpenRouterConfig()
	if defaults.APIKeyEnv != "OPENROUTER_API_KEY" || defaults.SiteName != "Exaix" ||
		defaults.SiteURL != "https://exaix.dev" || !defaults.CacheControl || defaults.Routing != nil {
		t.Fatalf("DefaultAIOpenRouterConfig = %+v", defaults)
	}
	defaultCfg := mustDecodeConfig(t, []byte("[system]\nroot=\"/w\"\n"))
	fromDefaults, err := OpenRouterConfigFrom(defaultCfg)
	if err != nil || !reflect.DeepEqual(fromDefaults, defaults) {
		t.Fatalf("OpenRouterConfigFrom defaults = %+v, %v", fromDefaults, err)
	}
	authored := mustDecodeConfig(t, []byte("[system]\nroot=\"/w\"\n"+
		"[ai_openrouter]\napi_key_env=\"MY_OPENROUTER_KEY\"\nsite_name=\"Exaix Custom\"\n"+
		"site_url=\"https://example.test\"\ncache_control=false\n"+
		"[ai_openrouter.routing]\nzdr=true\ndata_collection=\"deny\"\n"+
		"[ai_openrouter.routing.provider]\norder=[\"OpenAI\"]\nonly=[\"openai\"]\nignore=[\"other\"]\n"+
		"sort=\"throughput\"\nrequire_parameters=false\nallow_fallbacks=false\nquantizations=[\"fp8\",\"bf16\"]\n"+
		"[ai_openrouter.routing.provider.max_price]\nprompt=1.0\ncompletion=2.0\nrequest=3.0\nimage=4.0\n"))
	explicit, err := OpenRouterConfigFrom(authored)
	if err != nil {
		t.Fatalf("OpenRouterConfigFrom authored: %v", err)
	}
	if explicit.APIKeyEnv != "MY_OPENROUTER_KEY" || explicit.SiteName != "Exaix Custom" ||
		explicit.SiteURL != "https://example.test" || explicit.CacheControl || explicit.Routing == nil {
		t.Fatalf("explicit OpenRouter config = %+v", explicit)
	}
	routing := explicit.Routing
	if !routing.ZDR.IsSet() || !routing.ZDR.Value || !routing.DataCollection.IsSet() ||
		routing.DataCollection.Value != "deny" || routing.Provider == nil {
		t.Fatalf("explicit routing = %+v", routing)
	}
	provider := routing.Provider
	if !slices.Equal(provider.Order, []string{"OpenAI"}) || !slices.Equal(provider.Only, []string{"openai"}) ||
		!slices.Equal(provider.Ignore, []string{"other"}) || !provider.Sort.IsSet() ||
		provider.Sort.Value != "throughput" || !provider.RequireParameters.IsSet() ||
		provider.RequireParameters.Value || !provider.AllowFallbacks.IsSet() || provider.AllowFallbacks.Value ||
		!slices.Equal(provider.Quantizations, []string{"fp8", "bf16"}) || provider.MaxPrice == nil ||
		!provider.MaxPrice.Prompt.IsSet() || provider.MaxPrice.Prompt.Value != 1 ||
		!provider.MaxPrice.Completion.IsSet() || provider.MaxPrice.Completion.Value != 2 ||
		!provider.MaxPrice.Request.IsSet() || provider.MaxPrice.Request.Value != 3 ||
		!provider.MaxPrice.Image.IsSet() || provider.MaxPrice.Image.Value != 4 {
		t.Fatalf("explicit routing provider = %+v", provider)
	}
	invalid := []struct {
		name string
		line string
		path string
	}{
		{"empty api key env", `api_key_env=""`, "ai_openrouter.api_key_env"},
		{"space api key env", `api_key_env="MY KEY"`, "ai_openrouter.api_key_env"},
		{"lowercase api key env", `api_key_env="openrouter_key"`, "ai_openrouter.api_key_env"},
		{"digit api key env", `api_key_env="1OPENROUTER_KEY"`, "ai_openrouter.api_key_env"},
		{"newline api key env", `api_key_env="OPEN\nKEY"`, "ai_openrouter.api_key_env"},
		{"carriage return api key env", `api_key_env="OPEN\rKEY"`, "ai_openrouter.api_key_env"},
		{"empty site name", `site_name=""`, "ai_openrouter.site_name"},
		{"newline site name", `site_name="Exa\nix"`, "ai_openrouter.site_name"},
		{"carriage return site name", `site_name="Exa\r"`, "ai_openrouter.site_name"},
		{"control site name", `site_name="Exa\u001bix"`, "ai_openrouter.site_name"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			raw := "[system]\nroot=\"/w\"\n[ai_openrouter]\n" + tc.line + "\n"
			assertValidationIssueAt(t, "config.ConfigSchema", raw, tc.path, IssueInvalidString)
		})
	}
}

func TestOpenRouterConfigRejectsRoutingModels(t *testing.T) {
	t.Parallel()
	for name, value := range map[string]string{
		"list":   `["openai/gpt-4o-mini"]`,
		"empty":  `[]`,
		"string": `"openai/gpt-4o-mini"`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw := "[system]\nroot=\"/w\"\n[ai_openrouter.routing]\nmodels=" + value + "\n"
			_, err := DecodeConfig([]byte(raw), DefaultLimits())
			verr, ok := errors.AsType[*ValidationError](err)
			if !ok {
				t.Fatalf("DecodeConfig(%s) error = %v, want ValidationError", name, err)
			}
			found := false
			for _, issue := range verr.Issues {
				if issue.Path.String() == "ai_openrouter.routing.models" && issue.Code == IssueCustom &&
					issue.Message == "openrouter_routing_models_unsupported" {
					found = true
				}
			}
			if !found {
				t.Fatalf("issues = %+v, want openrouter_routing_models_unsupported at ai_openrouter.routing.models",
					verr.Issues)
			}
		})
	}
}

//nolint:gocognit,gocyclo // The test checks duplicate, blank, cycle, depth and unknown chain cases in one table.
func TestFallbackChainValidationRejectsCyclesDuplicatesAndDepth(t *testing.T) {
	t.Parallel()
	base := "[system]\nroot=\"/w\"\n"
	for name, tc := range map[string]struct {
		raw  string
		path string
	}{
		"duplicate targets": {
			raw:  base + "[provider_strategy.fallback_chains]\nbad=[\"openrouter\",\"openrouter\"]\n",
			path: "provider_strategy.fallback_chains.bad",
		},
		"blank target": {
			raw:  base + "[provider_strategy.fallback_chains]\nbad=[\"\"]\n",
			path: "provider_strategy.fallback_chains.bad",
		},
		"whitespace target": {
			raw:  base + "[provider_strategy.fallback_chains]\nbad=[\"   \"]\n",
			path: "provider_strategy.fallback_chains.bad",
		},
		"self cycle": {
			raw:  base + "[provider_strategy.fallback_chains]\nself=[\"self\"]\n",
			path: "provider_strategy.fallback_chains.self",
		},
		"mutual cycle": {
			raw:  base + "[provider_strategy.fallback_chains]\na=[\"b\"]\nb=[\"a\"]\n",
			path: "provider_strategy.fallback_chains.a",
		},
		"nested duplicate targets": {
			raw: base + "[provider_strategy.fallback_chains]\ninner=[\"openrouter\"]\n" +
				"outer=[\"openrouter\",\"inner\"]\n",
			path: "provider_strategy.fallback_chains.outer",
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeConfig([]byte(tc.raw), DefaultLimits())
			verr, ok := errors.AsType[*ValidationError](err)
			if !ok {
				t.Fatalf("DecodeConfig(%s) error = %v, want ValidationError", name, err)
			}
			found := false
			for _, issue := range verr.Issues {
				if issue.Path.String() == tc.path && issue.Code == IssueCustom &&
					issue.Message == "fallback_chain_invalid" {
					found = true
				}
			}
			if !found {
				t.Fatalf("issues = %+v, want fallback_chain_invalid at %s", verr.Issues, tc.path)
			}
		})
	}
	t.Run("unknown target", func(t *testing.T) {
		t.Parallel()
		raw := base + "[provider_strategy.fallback_chains]\nbad=[\"deepseek\"]\n"
		_, err := DecodeConfig([]byte(raw), DefaultLimits())
		verr, ok := errors.AsType[*ValidationError](err)
		if !ok || len(verr.Issues) == 0 {
			t.Fatalf("unknown target error = %v", err)
		}
		found := false
		for _, issue := range verr.Issues {
			if issue.Path.String() == "provider_strategy.fallback_chains.bad[0]" &&
				strings.Contains(issue.Message, "unknown fallback target") {
				found = true
			}
		}
		if !found {
			t.Fatalf("issues = %+v, want unknown fallback target at bad[0]", verr.Issues)
		}
	})
	t.Run("accepted built-in model and chain targets", func(t *testing.T) {
		t.Parallel()
		raw := base + "[models.custom]\nprovider=\"mock\"\nmodel=\"mock-model\"\n" +
			"[provider_strategy.fallback_chains]\ninner=[\"openrouter\"]\n" +
			"outer=[\"inner\",\"custom\",\"default\",\"openai\"]\n"
		if _, err := DecodeConfig([]byte(raw), DefaultLimits()); err != nil {
			t.Fatalf("valid chains rejected: %v", err)
		}
	})
	t.Run("flattened chain over bound", func(t *testing.T) {
		t.Parallel()
		var b strings.Builder
		b.WriteString(base)
		targets := make([]string, 0, MaxFallbackChainLength+1)
		for i := range MaxFallbackChainLength + 1 {
			name := fmt.Sprintf("m%d", i)
			targets = append(targets, `"`+name+`"`)
			fmt.Fprintf(&b, "[models.%s]\nprovider=\"mock\"\nmodel=\"mock-model\"\n", name)
		}
		fmt.Fprintf(&b, "[provider_strategy.fallback_chains]\nbig=[%s]\n", strings.Join(targets, ","))
		_, err := DecodeConfig([]byte(b.String()), DefaultLimits())
		verr, ok := errors.AsType[*ValidationError](err)
		if !ok {
			t.Fatalf("over-bound chain error = %v, want ValidationError", err)
		}
		found := false
		for _, issue := range verr.Issues {
			if issue.Path.String() == "provider_strategy.fallback_chains.big" && issue.Code == IssueCustom &&
				issue.Message == "fallback_chain_invalid" {
				found = true
			}
		}
		if !found {
			t.Fatalf("issues = %+v, want fallback_chain_invalid at big", verr.Issues)
		}
	})
}

func assertAllConfigsRejected(t *testing.T, inputs []string) {
	t.Helper()
	for _, raw := range inputs {
		if _, err := DecodeConfig([]byte(raw), DefaultLimits()); err == nil {
			t.Fatalf("expected config rejection for:\n%s", raw)
		}
	}
}

func TestAuditSecurityAndBoundaryContracts(t *testing.T) {
	t.Parallel()

	t.Run("service headers reject CRLF, framing headers, and uppercase names", func(t *testing.T) {
		t.Parallel()
		badHeaders := []string{
			`{"authorization":"v"}`, `{"host":"v"}`, `{"content-length":"10"}`,
			`{"cookie":"a=b"}`, `{"X-Upper":"v"}`, `{"x-trace":"a\r\nx-evil: 1"}`,
			`{"x-trace":"a\nb"}`, `{"x-trace":"tab\there"}`, `{"x-trace":"é"}`,
			`{"x-trace":"` + strings.Repeat("x", 257) + `"}`,
		}
		hdrDecoder := registeredDecoder(t, "model_binding.ServiceHeadersSchema")
		for _, raw := range badHeaders {
			if _, err := hdrDecoder([]byte(raw), DefaultLimits()); err == nil {
				t.Fatalf("expected ServiceHeadersSchema rejection for %s", raw)
			}
		}
		eight := `{"x-h0":"v","x-h1":"v","x-h2":"v","x-h3":"v","x-h4":"v","x-h5":"v","x-h6":"v","x-h7":"v"}`
		assertDecodeOK(t, "model_binding.ServiceHeadersSchema", eight)
	})

	t.Run("otel ceiling, dogfood equality, tools planning cap, registry TaskType, delegate", func(t *testing.T) {
		t.Parallel()
		assertDecodeOK(t, "config.OtelExportConfigSchema", "max_request_bytes = 4194304\n")
		assertValidationIssueAt(t, "config.OtelExportConfigSchema",
			"max_request_bytes = 4194305\n", "max_request_bytes", IssueTooBig)
		assertValidationIssueAt(t, "config.OtelExportConfigSchema",
			"headers_env = \"bad-name\"\n", "headers_env", IssueInvalidString)
		assertDecodeOK(t, "config.ConfigSchema",
			"[system]\nroot=\"/w\"\n[dogfood.context]\nmax_input_tokens=1000\n"+
				"portal_tokens=500\nmemory_tokens=500\noutput_reserve_tokens=0\n")
		assertValidationIssueAt(t, "config.ConfigSchema",
			"[system]\nroot=\"/w\"\n[dogfood.context]\nmax_input_tokens=1000\n"+
				"portal_tokens=600\nmemory_tokens=600\noutput_reserve_tokens=0\n",
			"dogfood.context.portal_tokens", IssueCustom)
		assertValidationIssueAt(t, "config.ConfigSchema",
			"[system]\nroot=\"/w\"\n[planning]\nmax_tool_calls_per_round=3\n"+
				"[tools]\nmax_calls_per_turn=2\nmax_response_calls=2\n",
			"tools.max_response_calls", IssueCustom)
		assertValidationIssue(t, "config.ModelRegistryConfigSchema",
			"[benchmark_map]\nnot_a_real_task_type = [\"gpqa\"]\n", IssueInvalidValue)
		assertValidationIssue(t, "config.ModelRegistryConfigSchema",
			"[task_type_map]\ncoder = \"not_a_real_task_type\"\n", IssueInvalidValue)
		assertValidationIssue(t, "session_delegate.SessionDelegateConfigSchema",
			"tool=\"claude-code\"\ngates=[\"code_changes\"]\npermitted_paths=[]\n", IssueTooSmall)
		assertValidationIssue(t, "session_delegate.CliDelegateProviderToolsSchema",
			"codex_sandbox=\"danger-full-access\"\n", IssueInvalidValue)
	})
}

func TestDefaultModelSizeProfilesMatchCurrentModelTiers(t *testing.T) {
	t.Parallel()

	cfg := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n"))
	want := map[string]ModelSizeProfile{
		"S":  {MaxCostPerMTok: 0.5, MinContextWindow: 32_000, SupportsThinking: false},
		"M":  {MaxCostPerMTok: 3, MinContextWindow: 128_000, SupportsThinking: true},
		"L":  {MaxCostPerMTok: 5, MinContextWindow: 200_000, SupportsThinking: true},
		"XL": {MaxCostPerMTok: 10, MinContextWindow: 1_000_000, SupportsThinking: true},
	}
	for size, profile := range want {
		got, ok := cfg.ModelSizes[size]
		if !ok {
			t.Fatalf("missing default size %q", size)
		}
		if got.MaxCostPerMTok != profile.MaxCostPerMTok ||
			got.MinContextWindow != profile.MinContextWindow ||
			got.SupportsThinking != profile.SupportsThinking {
			t.Errorf("size %s = %+v, want %+v", size, got, profile)
		}
	}
}
