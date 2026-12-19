//layercheck:host-test opens real configuration files in temporary directories to check startup selection

package l1_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

type fakeEnv map[string]string

func (e fakeEnv) Lookup(key string) (string, bool) {
	value, found := e[key]
	return value, found
}

func mustRegisterGuardrail(t *testing.T) *l1.ConfigRegistry {
	t.Helper()
	return l1.NewAdminConfigRegistry()
}

func guardrailOverride(value string) l1.ConfigOverride {
	return l1.ConfigOverride{Key: l1.GuardrailScreenTimeoutKey, Value: &value}
}

func TestConfigRegistryRejectsDuplicateKey(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	definition, found := registry.Definition(l1.GuardrailScreenTimeoutKey)
	if !found {
		t.Fatal("guardrail definition missing")
	}
	err := registry.Register(definition)
	var duplicate *l1.DuplicateConfigKeyError
	if !errors.As(err, &duplicate) || duplicate.Key != l1.GuardrailScreenTimeoutKey {
		t.Fatalf("got %v, want a duplicate key error", err)
	}
	definition, found = registry.Definition(l1.GuardrailScreenTimeoutKey)
	if !found || definition.Description == "" {
		t.Fatal("the first definition was replaced")
	}
	value, resolveErr := registry.Resolve(l1.GuardrailScreenTimeoutKey, l1.ConfigSources{})
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if milliseconds, ok := value.Int(); !ok || milliseconds != l1.GuardrailScreenTimeoutDefault {
		t.Errorf("got %v, want the first default", value)
	}
}

func TestConfigRegistryResolvesGuardrailTimeout(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	definition, _ := registry.Definition(l1.GuardrailScreenTimeoutKey)
	if definition.Swap != l1.SwapRestart {
		t.Errorf("swap %q, want restart", definition.Swap)
	}
	if tier := registry.ResolveTier(l1.GuardrailScreenTimeoutKey); tier != l1.ConfigTierDangerous {
		t.Errorf("tier %q, want dangerous", tier)
	}
	tests := []struct {
		name    string
		sources l1.ConfigSources
		want    int
	}{
		{"default", l1.ConfigSources{}, 10_000},
		{"override", l1.ConfigSources{Overrides: []l1.ConfigOverride{
			guardrailOverride("2500"),
		}}, 2500},
		{"minimum", l1.ConfigSources{Overrides: []l1.ConfigOverride{
			guardrailOverride("100"),
		}}, 100},
		{"maximum", l1.ConfigSources{Overrides: []l1.ConfigOverride{
			guardrailOverride("60000"),
		}}, 60_000},
		{"toml is not a bound source", l1.ConfigSources{
			TOML: map[string]l1.ConfigValue{l1.GuardrailScreenTimeoutKey: l1.NumberValue(9999)},
		}, l1.GuardrailScreenTimeoutDefault},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := registry.Resolve(l1.GuardrailScreenTimeoutKey, tt.sources)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := value.Int(); !ok || got != tt.want {
				t.Errorf("got %v, want %d", value, tt.want)
			}
		})
	}
}

func TestGuardrailConfigOverrideReachesConsumer(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	tests := []struct {
		name    string
		sources l1.ConfigSources
		want    time.Duration
	}{
		{"default", l1.ConfigSources{}, 10 * time.Second},
		{"typed override", l1.ConfigSources{Overrides: []l1.ConfigOverride{
			guardrailOverride("2500"),
		}}, 2500 * time.Millisecond},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings, err := l1.ResolveGuardrailSettings(registry, tt.sources)
			if err != nil {
				t.Fatal(err)
			}
			if settings.ScreenTimeout != tt.want {
				t.Errorf("got %s, want %s", settings.ScreenTimeout, tt.want)
			}
		})
	}
}

func TestConfigRegistryAcceptsDecimalTextOnly(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	for _, test := range []struct {
		raw  string
		want time.Duration
	}{
		{"  +2500 ", 2500 * time.Millisecond},
		{"25.00e+2", 2500 * time.Millisecond},
		{"250000E-2", 2500 * time.Millisecond},
		{"0100", 100 * time.Millisecond},
		{"60000.0", 60 * time.Second},
	} {
		t.Run(test.raw, func(t *testing.T) {
			settings, err := l1.ResolveGuardrailSettings(registry, guardrailSources(test.raw))
			if err != nil || settings.ScreenTimeout != test.want {
				t.Fatalf("got %s, %v, want %s", settings.ScreenTimeout, err, test.want)
			}
		})
	}
}

func TestConfigRegistryRejectsInvalidGuardrailTimeout(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	for _, test := range []struct {
		raw  string
		want string
	}{
		{"99", l1.ConfigValueOutOfRange},
		{"60001", l1.ConfigValueOutOfRange},
		{"-2500", l1.ConfigValueOutOfRange},
		{"", l1.ConfigValueNotANumber},
		{"0x9C4", l1.ConfigValueNotANumber},
		{"2_500", l1.ConfigValueNotANumber},
		{"0x9C4p0", l1.ConfigValueNotANumber},
		{"1000.5", l1.ConfigValueNotANumber},
		{"bad", l1.ConfigValueNotANumber},
		{".5", l1.ConfigValueNotANumber},
		{"2500.", l1.ConfigValueNotANumber},
		{"1e9999", l1.ConfigValueNotANumber},
		{"Inf", l1.ConfigValueNotANumber},
		{"NaN", l1.ConfigValueNotANumber},
	} {
		t.Run(test.raw, func(t *testing.T) {
			_, err := l1.ResolveGuardrailSettings(registry, guardrailSources(test.raw))
			expectTimeoutError(t, err, test.want)
		})
	}
	_, boundsErr := registry.Resolve(l1.GuardrailScreenTimeoutKey, guardrailSources("99"))
	expectTimeoutError(t, boundsErr, l1.ConfigValueOutOfRange)
	_, err := l1.ResolveGuardrailSettings(registry, l1.ConfigSources{
		Overrides: []l1.ConfigOverride{{Key: l1.GuardrailScreenTimeoutKey}},
	})
	expectTimeoutError(t, err, l1.ConfigValueNull)
}

func guardrailSources(raw string) l1.ConfigSources {
	return l1.ConfigSources{Overrides: []l1.ConfigOverride{guardrailOverride(raw)}}
}

func expectTimeoutError(t *testing.T, err error, want string) {
	t.Helper()
	var invalid *l1.ConfigValueError
	if !errors.As(err, &invalid) || invalid.Key != l1.GuardrailScreenTimeoutKey || invalid.Category != want {
		t.Fatalf("got %v, want config value error %q", err, want)
	}
	expected := (&l1.ConfigValueError{Key: l1.GuardrailScreenTimeoutKey, Category: want}).Error()
	if err.Error() != expected {
		t.Fatalf("got %q, want redacted %q", err, expected)
	}
}

func TestConfigOverrideCannotChangeDecoderLimits(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	_, err := registry.Resolve(l1.GuardrailScreenTimeoutKey, l1.ConfigSources{Overrides: []l1.ConfigOverride{
		guardrailOverride("2000"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	filler := bytes.Repeat([]byte("# padding\n"), schemas.MaxDocumentBytes/10+1)
	_, err = l1.LoadConfigFile(t.Context(), fakeReader{name: inputName, data: filler}, inputName)
	var validation *schemas.ValidationError
	if !errors.As(err, &validation) || len(validation.Issues) != 1 {
		t.Fatalf("got %v, want one validation issue", err)
	}
	if validation.Issues[0].Code != schemas.IssueLimitExceeded {
		t.Errorf("code %q, want %q", validation.Issues[0].Code, schemas.IssueLimitExceeded)
	}
	if got := schemas.DefaultLimits(); got.MaxDocumentBytes != schemas.MaxDocumentBytes {
		t.Errorf("limits changed to %+v", got)
	}
}

func TestStartupConfigFilePrecedence(t *testing.T) {
	startupDir := t.TempDir()
	files := map[string]string{
		"exa.config.toml": "[system]\nroot = \"DefaultWS\"\n",
		"env.toml":        "[system]\nroot = \"EnvWS\"\n",
		"explicit.toml":   "[system]\nroot = \"ExplicitWS\"\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(startupDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	tests := []struct {
		name      string
		selection l1.StartupConfigSelection
		wantBase  string
		wantRoot  string
		wantFrom  l1.ConfigSourceCategory
	}{
		{
			"explicit wins",
			l1.StartupConfigSelection{
				ExplicitPath: "explicit.toml", Environment: fakeEnv{l1.EnvConfigPath: "env.toml"},
				StartupDir: startupDir,
			},
			"explicit.toml", "ExplicitWS", l1.ConfigSourceExplicitFile,
		},
		{
			"environment wins over the default",
			l1.StartupConfigSelection{Environment: fakeEnv{l1.EnvConfigPath: "env.toml"}, StartupDir: startupDir},
			"env.toml", "EnvWS", l1.ConfigSourceEnvironmentFile,
		},
		{
			"default file",
			l1.StartupConfigSelection{StartupDir: startupDir},
			"exa.config.toml", "DefaultWS", l1.ConfigSourceDefaultFile,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			checkStartupSelection(t, tt.selection, tt.wantBase, tt.wantRoot, tt.wantFrom)
		})
	}
}

func checkStartupSelection(
	t *testing.T, selection l1.StartupConfigSelection, wantBase, wantRoot string, wantFrom l1.ConfigSourceCategory,
) {
	t.Helper()
	path, source := selection.Select()
	if filepath.Base(path) != wantBase || source != wantFrom {
		t.Fatalf("got %q (%s), want %q (%s)", path, source, wantBase, wantFrom)
	}
	reader, err := platform.OpenConfigFileSource(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()
	result, err := l1.LoadConfigFile(t.Context(), reader, filepath.Base(path))
	if err != nil {
		t.Fatal(err)
	}
	if result.Root != wantRoot {
		t.Errorf("root %q, want %q", result.Root, wantRoot)
	}
}

type recordingLifecycle struct {
	loaded []l1.ConfigLoadedRecord
	failed []l1.ConfigLoadFailedRecord
}

func (r *recordingLifecycle) ConfigLoaded(record l1.ConfigLoadedRecord) {
	r.loaded = append(r.loaded, record)
}

func (r *recordingLifecycle) ConfigLoadFailed(record l1.ConfigLoadFailedRecord) {
	r.failed = append(r.failed, record)
}

func TestConfigStartupRecordsAreCorrelatedAndRedacted(t *testing.T) {
	const traceID = "trace-9"
	input := referenceInput(t, "config-explicit-root")
	lifecycle := &recordingLifecycle{}
	reader := fakeReader{name: inputName, data: input}
	startup, err := l1.ActivateStartupConfig(
		t.Context(), reader, inputName, l1.ConfigSourceExplicitFile, traceID, lifecycle,
	)
	if err != nil {
		t.Fatal(err)
	}
	checkTypedStartupRecord(t, startup, lifecycle, input, traceID)

	failed := &recordingLifecycle{}
	invalid := referenceInput(t, "config-invalid-field")
	invalidReader := fakeReader{name: inputName, data: invalid}
	if _, err := l1.ActivateStartupConfig(
		t.Context(), invalidReader, inputName, l1.ConfigSourceDefaultFile, traceID, failed,
	); err == nil {
		t.Fatal("an invalid file was accepted")
	}
	if len(failed.failed) != 1 || len(failed.loaded) != 0 {
		t.Fatalf("got %+v, want one failure record", failed)
	}
	record := failed.failed[0]
	if record.TraceID != traceID || record.Category != "invalid_value" || record.Generation != "unavailable" {
		t.Errorf("got %+v, want the trace, category and no generation", record)
	}
	if bytes.Contains([]byte(record.Category), []byte("verbose")) {
		t.Errorf("the category %q carries the authored value", record.Category)
	}
}

func checkTypedStartupRecord(
	t *testing.T, startup l1.StartupConfig, lifecycle *recordingLifecycle, input []byte, traceID string,
) {
	t.Helper()
	if startup.Config.System.Root == "" || startup.Source != l1.ConfigSourceExplicitFile {
		t.Fatalf("typed startup result does not retain root and source: %+v", startup)
	}

	if len(lifecycle.loaded) != 1 || len(lifecycle.failed) != 0 {
		t.Fatalf("got %+v, want one success record", lifecycle)
	}
	loaded := lifecycle.loaded[0]
	digest := sha256.Sum256(input)
	if loaded.TraceID != traceID || loaded.Source != l1.ConfigSourceExplicitFile {
		t.Errorf("got %+v, want the trace and source", loaded)
	}
	if loaded.Generation != hex.EncodeToString(digest[:]) || len(loaded.Generation) != 64 {
		t.Errorf("generation %q, want the file checksum", loaded.Generation)
	}

	if startup.Generation != loaded.Generation {
		t.Fatal("typed startup result differs from the recorded generation")
	}
}

func TestSlogConfigLifecycleNamesAndLevels(t *testing.T) {
	var buffer bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buffer, nil))
	lifecycle := l1.SlogConfigLifecycle{Logger: logger}
	lifecycle.ConfigLoaded(l1.ConfigLoadedRecord{
		TraceID: "trace-9", Source: l1.ConfigSourceDefaultFile, Generation: "abc",
	})
	lifecycle.ConfigLoadFailed(l1.ConfigLoadFailedRecord{
		TraceID: "trace-9", Source: l1.ConfigSourceDefaultFile, Generation: "unavailable", Category: "invalid_value",
	})
	lines := bytes.Split(bytes.TrimSpace(buffer.Bytes()), []byte("\n"))
	if len(lines) != 2 {
		t.Fatalf("got %d records, want two", len(lines))
	}
	want := []struct{ message, level string }{
		{"config.loaded", "INFO"},
		{"config.load_failed", "WARN"},
	}
	for index, expected := range want {
		var record map[string]any
		if err := json.Unmarshal(lines[index], &record); err != nil {
			t.Fatal(err)
		}
		if record["msg"] != expected.message || record["level"] != expected.level {
			t.Errorf("got %v, want %s at %s", record, expected.message, expected.level)
		}
		for _, key := range []string{"trace_id", "source", "generation"} {
			if _, found := record[key]; !found {
				t.Errorf("%s lacks %q", expected.message, key)
			}
		}
	}
	if bytes.Contains(buffer.Bytes(), []byte("workspace")) {
		t.Error("a record carries an authored value")
	}
}

func TestBootEnvironmentModes(t *testing.T) {
	tests := []struct {
		name     string
		env      fakeEnv
		wantCI   bool
		wantTest bool
	}{
		{"empty", fakeEnv{}, false, false},
		{"ci flag", fakeEnv{l1.EnvCI: "true"}, true, false},
		{"explicit ci wins", fakeEnv{l1.EnvCI: "false", l1.EnvCIMode: "yes"}, true, false},
		{"explicit ci false", fakeEnv{l1.EnvCI: "true", l1.EnvCIMode: "0"}, false, false},
		{"test mode", fakeEnv{l1.EnvTestMode: "1"}, false, true},
		{"test cli mode", fakeEnv{l1.EnvTestCLIMode: "1"}, false, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := l1.IsCIMode(tt.env); got != tt.wantCI {
				t.Errorf("CI %v, want %v", got, tt.wantCI)
			}
			if got := l1.IsTestMode(tt.env); got != tt.wantTest {
				t.Errorf("test mode %v, want %v", got, tt.wantTest)
			}
		})
	}
}

type fakeBudgetOverrides struct {
	value int
	found bool
}

func (f fakeBudgetOverrides) GetInt(string) (int, bool) { return f.value, f.found }

func TestResolveEffectiveBudgetPolicyPrecedence(t *testing.T) {
	legacy := &schemas.BudgetPolicy{
		Cloud: false, Local: true, Enabled: schemas.Set(true), CostTargetTokens: schemas.Set(1000),
	}
	budget := &schemas.BudgetConfig{CostTargetTokensPerRequest: schemas.Set(2000)}
	tests := []struct {
		name      string
		config    schemas.Config
		overrides l1.BudgetOverrideReader
		want      int
		wantSet   bool
		wantCloud bool
	}{
		{"defaults", schemas.Config{}, nil, 0, false, true},
		{"legacy", schemas.Config{BudgetEnforcement: legacy}, nil, 1000, true, false},
		{"budget wins over legacy", schemas.Config{BudgetEnforcement: legacy, Budget: budget}, nil, 2000, true, false},
		{
			"override wins",
			schemas.Config{BudgetEnforcement: legacy, Budget: budget},
			fakeBudgetOverrides{value: 3000, found: true},
			3000, true, false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			policy := l1.ResolveEffectiveBudgetPolicy(tt.config, tt.overrides)
			if policy.Cloud != tt.wantCloud || !policy.Local {
				t.Errorf("got cloud=%v local=%v", policy.Cloud, policy.Local)
			}
			if policy.CostTargetTokens.IsSet() != tt.wantSet {
				t.Fatalf("got %+v, want set=%v", policy.CostTargetTokens, tt.wantSet)
			}
			if tt.wantSet && policy.CostTargetTokens.Value != tt.want {
				t.Errorf("got %d, want %d", policy.CostTargetTokens.Value, tt.want)
			}
		})
	}
}

func TestDefaultPathsMatchThePinnedLayout(t *testing.T) {
	paths := l1.DefaultPaths()
	if paths.Workspace != "Workspace" || paths.Runtime != ".exa" || paths.Memory != "Memory" {
		t.Errorf("got %+v, want the pinned base paths", paths)
	}
	if paths.Flows != "Blueprints/Flows" || paths.MemoryProjects != "Memory/Projects" {
		t.Errorf("got %+v, want the pinned composite paths", paths)
	}
}

func TestConfigRegistryTypedSourcesAndTiers(t *testing.T) {
	registry := mustRegisterGuardrail(t)
	textDefinition := l1.ConfigDefinition{
		Key: "ui.theme", Description: "Theme name", Value: l1.TextValue("dark"),
		Allowed: []string{"dark", "light"}, Swap: l1.SwapHot, Sources: l1.SourceAuthoredTOML,
	}
	if err := registry.Register(textDefinition); err != nil {
		t.Fatal(err)
	}
	value, err := registry.Resolve("ui.theme", l1.ConfigSources{TOML: map[string]l1.ConfigValue{
		"ui.theme": l1.TextValue("light"),
	}})
	if err != nil || value.Text != "light" {
		t.Errorf("got %v, %v, want the authored text", value, err)
	}
	if _, rejectedErr := registry.Resolve("ui.theme", l1.ConfigSources{TOML: map[string]l1.ConfigValue{
		"ui.theme": l1.TextValue("neon"),
	}}); rejectedErr == nil {
		t.Error("a value outside the allowed list was accepted")
	}
	booleanDefinition := l1.ConfigDefinition{
		Key: "feature.enabled", Description: "Feature switch", Value: l1.BoolValue(false),
		Swap: l1.SwapHot, Sources: l1.SourceBootEnvironment, EnvKey: "EXA_FEATURE",
	}
	if registerErr := registry.Register(booleanDefinition); registerErr != nil {
		t.Fatal(registerErr)
	}
	enabled, err := registry.Resolve("feature.enabled", l1.ConfigSources{Environment: fakeEnv{"EXA_FEATURE": "true"}})
	if err != nil || !enabled.Boolean {
		t.Errorf("got %v, %v, want the environment boolean", enabled, err)
	}
	if _, envErr := registry.Resolve("feature.enabled", l1.ConfigSources{Environment: fakeEnv{
		"EXA_FEATURE": "maybe",
	}}); envErr == nil {
		t.Error("a non-boolean environment value was accepted")
	}

	if _, found := registry.Definition(l1.GuardrailScreenTimeoutKey); !found {
		t.Error("the guardrail definition is missing")
	}
	const fallbackTier l1.ConfigTier = "leaf"
	if tier := registry.ResolveTier("unknown.key"); tier != fallbackTier {
		t.Errorf("unknown tier %q, want leaf", tier)
	}
	if tier := registry.ResolveTier("ui.theme"); tier != l1.ConfigTierLeaf {
		t.Errorf("hot tier %q, want leaf", tier)
	}
	if _, unknownErr := registry.Resolve("missing.key", l1.ConfigSources{}); unknownErr == nil {
		t.Error("an unknown key resolved")
	} else if _, ok := errors.AsType[*l1.ConfigKeyNotFoundError](unknownErr); !ok {
		t.Errorf("got %v, want a key-not-found error", unknownErr)
	}
}

func TestConfigRegistryPreservesNullableTOMLAndRejectsNaN(t *testing.T) {
	registry := l1.NewConfigRegistry()
	defs := []l1.ConfigDefinition{
		{
			Key: "budget.cap", Description: "Optional numeric cap",
			Value: l1.NumberValue(10), Nullable: true, HasBounds: true, Min: 1, Max: 100,
			Sources: l1.SourceAuthoredTOML,
		},
		{
			Key: "ui.accent", Description: "Optional accent",
			Value: l1.TextValue("blue"), Nullable: true, Allowed: []string{"blue", "green"},
			Sources: l1.SourceAuthoredTOML,
		},
		{
			Key: "budget.required", Description: "Non-nullable bounded number",
			Value: l1.NumberValue(5), HasBounds: true, Min: 1, Max: 10,
			Sources: l1.SourceAuthoredTOML,
		},
	}
	for _, def := range defs {
		if err := registry.Register(def); err != nil {
			t.Fatal(err)
		}
	}
	nullNum := l1.ConfigValue{Kind: l1.ConfigValueNumber, Null: true}
	numSources := l1.ConfigSources{TOML: map[string]l1.ConfigValue{"budget.cap": nullNum}}
	gotNum, err := registry.Resolve("budget.cap", numSources)
	if err != nil || !gotNum.Null || gotNum.Kind != l1.ConfigValueNumber {
		t.Errorf("nullable number = %+v, err = %v; want Null number", gotNum, err)
	}
	nullText := l1.ConfigValue{Kind: l1.ConfigValueText, Null: true}
	textSources := l1.ConfigSources{TOML: map[string]l1.ConfigValue{"ui.accent": nullText}}
	gotText, err := registry.Resolve("ui.accent", textSources)
	if err != nil || !gotText.Null || gotText.Kind != l1.ConfigValueText {
		t.Errorf("nullable text = %+v, err = %v; want Null text", gotText, err)
	}
	if _, nullErr := registry.Resolve("budget.required", l1.ConfigSources{
		TOML: map[string]l1.ConfigValue{"budget.required": nullNum},
	}); nullErr == nil {
		t.Error("non-nullable null was accepted")
	} else if valErr, ok := errors.AsType[*l1.ConfigValueError](nullErr); !ok || valErr.Category != l1.ConfigValueNull {
		t.Errorf("non-nullable null error = %v; want category %q", nullErr, l1.ConfigValueNull)
	}
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		_, badErr := registry.Resolve("budget.required", l1.ConfigSources{
			TOML: map[string]l1.ConfigValue{"budget.required": l1.NumberValue(bad)},
		})
		valErr, ok := errors.AsType[*l1.ConfigValueError](badErr)
		if !ok || valErr.Category != l1.ConfigValueNotANumber {
			t.Errorf("value %v error = %v; want category %q", bad, badErr, l1.ConfigValueNotANumber)
		}
	}
}

func TestZeroValueConfigRegistryRegisterDoesNotPanic(t *testing.T) {
	var registry l1.ConfigRegistry
	err := registry.Register(l1.ConfigDefinition{
		Key: "zero.key", Description: "Zero value registry key", Value: l1.TextValue("ok"),
	})
	if err != nil {
		t.Fatalf("Register on zero-value ConfigRegistry failed: %v", err)
	}
	got, resolveErr := registry.Resolve("zero.key", l1.ConfigSources{})
	if resolveErr != nil || got.Text != "ok" {
		t.Errorf("Resolve(zero.key) = %+v, err = %v; want ok", got, resolveErr)
	}
}

func TestGuardrailHasOneRegistryDefinition(t *testing.T) {
	registry := l1.NewAdminConfigRegistry()
	definition, found := registry.Definition(l1.GuardrailScreenTimeoutKey)
	if !found || definition.Swap != l1.SwapRestart {
		t.Fatalf("guardrail definition = %+v, found = %v", definition, found)
	}
	if tier := registry.ResolveTier(l1.GuardrailScreenTimeoutKey); tier != l1.ConfigTierDangerous {
		t.Fatalf("guardrail tier = %q, want dangerous", tier)
	}
	err := registry.Register(definition)
	var duplicate *l1.DuplicateConfigKeyError
	if !errors.As(err, &duplicate) || duplicate.Key != l1.GuardrailScreenTimeoutKey {
		t.Fatalf("second guardrail registration = %v, want duplicate key error", err)
	}
}
