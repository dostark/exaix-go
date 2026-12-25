package l1

import (
	"encoding/json"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ConfigValueKind names the typed value of a registered setting.
type ConfigValueKind string

const falseText = "false"

// The typed value kinds a registration supports.
const (
	ConfigValueBoolean ConfigValueKind = "boolean"
	ConfigValueNumber  ConfigValueKind = "number"
	ConfigValueText    ConfigValueKind = "text"
	ConfigValueArray   ConfigValueKind = "array"
)

// SwapClass names when a resolved setting takes effect.
type SwapClass string

// The swap classes of a registered setting.
const (
	SwapHot     SwapClass = "hot"
	SwapRestart SwapClass = "restart"
)

// ConfigTier names the approval tier of a registered setting.
type ConfigTier string

// The approval tiers of a registered setting.
const (
	ConfigTierSafe      ConfigTier = "safe"
	ConfigTierLeaf      ConfigTier = "leaf"
	ConfigTierDangerous ConfigTier = "dangerous"
)

// ConfigSourceMask names the inputs that a registration may resolve from.
type ConfigSourceMask uint8

// The resolution sources of a registration. The registered default is always the last source.
const (
	SourceExplicitOverride ConfigSourceMask = 1 << iota
	SourceBootEnvironment
	SourceAuthoredTOML
)

const (
	// GuardrailScreenTimeoutKey names the guardrail evaluation timeout.
	GuardrailScreenTimeoutKey = "guardrail.screen_timeout_ms"
	// GuardrailScreenTimeoutDefault is the default timeout in milliseconds.
	GuardrailScreenTimeoutDefault = 10_000
	// GuardrailScreenTimeoutMin is the smallest accepted timeout in milliseconds.
	GuardrailScreenTimeoutMin = 100
	// GuardrailScreenTimeoutMax is the largest accepted timeout in milliseconds.
	GuardrailScreenTimeoutMax = 60_000

	// ConfigValueNull reports an explicit null for a non-nullable setting.
	ConfigValueNull = "explicit_null"
	// ConfigValueNotANumber reports text that is not a number.
	ConfigValueNotANumber = "not_a_number"
	// ConfigValueNotABoolean reports text that is not a boolean.
	ConfigValueNotABoolean = "not_a_boolean"
	// ConfigValueNotText reports a value that is not text.
	ConfigValueNotText = "not_a_text"
	// ConfigValueNotAList reports text that is not a string list.
	ConfigValueNotAList = "not_a_list"

	trueText = "true"
	nullText = "null"
	// ConfigValueOutOfRange reports a number outside its bounds.
	ConfigValueOutOfRange = "out_of_range"
	// ConfigValueNotAllowed reports text outside its allowed list.
	ConfigValueNotAllowed = "not_allowed"
	// ConfigValueKindMismatch reports a typed source value of the wrong kind.
	ConfigValueKindMismatch = "kind_mismatch"

	maxConfigInteger = 1<<31 - 1
)

// ConfigValue is one typed setting. Only the field of Kind is set. Null marks an explicit null.
type ConfigValue struct {
	Kind    ConfigValueKind
	Null    bool
	Boolean bool
	Number  float64
	Text    string
	Items   []string
}

// BoolValue returns a boolean setting value.
func BoolValue(value bool) ConfigValue {
	return ConfigValue{Kind: ConfigValueBoolean, Boolean: value}
}

// NumberValue returns a number setting value.
func NumberValue(value float64) ConfigValue {
	return ConfigValue{Kind: ConfigValueNumber, Number: value}
}

// TextValue returns a text setting value.
func TextValue(value string) ConfigValue {
	return ConfigValue{Kind: ConfigValueText, Text: value}
}

// ArrayValue returns a string-list setting value.
func ArrayValue(items []string) ConfigValue {
	return ConfigValue{Kind: ConfigValueArray, Items: slices.Clone(items)}
}

// Display renders the value in the kept text form.
func (v ConfigValue) Display() string {
	if v.Null {
		return nullText
	}
	switch v.Kind {
	case ConfigValueBoolean:
		if v.Boolean {
			return trueText
		}
		return falseText
	case ConfigValueNumber:
		return strconv.FormatFloat(v.Number, 'f', -1, 64)
	case ConfigValueText:
		return v.Text
	case ConfigValueArray:
		return strings.Join(v.Items, ",")
	default:
		return ""
	}
}

// JSONValue returns the value in its JSON form.
func (v ConfigValue) JSONValue() any {
	if v.Null {
		return nil
	}
	switch v.Kind {
	case ConfigValueBoolean:
		return v.Boolean
	case ConfigValueNumber:
		return v.Number
	case ConfigValueText:
		return v.Text
	case ConfigValueArray:
		return slices.Clone(v.Items)
	default:
		return nil
	}
}

// Int returns the value as an integer when it is a whole number.
func (v ConfigValue) Int() (int, bool) {
	if v.Kind != ConfigValueNumber || v.Null || math.IsNaN(v.Number) || math.IsInf(v.Number, 0) {
		return 0, false
	}
	if math.Trunc(v.Number) != v.Number || math.Abs(v.Number) > maxConfigInteger {
		return 0, false
	}
	return int(v.Number), true
}

// ConfigDefinition describes one registered setting.
type ConfigDefinition struct {
	Key         string
	Description string
	Value       ConfigValue
	Min         float64
	Max         float64
	HasBounds   bool
	Integer     bool
	Allowed     []string
	Swap        SwapClass
	Edition     []string
	Tier        ConfigTier
	Sources     ConfigSourceMask
	EnvKey      string
	Nullable    bool
}

// ConfigOverride is one explicit startup override. A nil Value is an explicit null.
type ConfigOverride struct {
	Key   string
	Value *string
}

// ConfigSources holds the inputs of one resolution.
type ConfigSources struct {
	Overrides   []ConfigOverride
	Environment BootEnvironment
	TOML        map[string]ConfigValue
}

// ConfigRegistry holds the settings registered once at startup.
type ConfigRegistry struct {
	definitions map[string]ConfigDefinition
	order       []string
}

// NewConfigRegistry returns an empty registry.
func NewConfigRegistry() *ConfigRegistry {
	return &ConfigRegistry{definitions: map[string]ConfigDefinition{}}
}

func (r *ConfigRegistry) clone() *ConfigRegistry {
	return &ConfigRegistry{
		definitions: maps.Clone(r.definitions),
		order:       slices.Clone(r.order),
	}
}

//nolint:gochecknoglobals // Immutable admin config registry initialized once.
var cachedAdminConfigRegistry = sync.OnceValue(func() *ConfigRegistry {
	registry := NewConfigRegistry()
	if err := RegisterAdminConfigSettings(registry); err != nil {
		panic("admin config settings: " + err.Error())
	}
	return registry
})

// NewAdminConfigRegistry returns a copy of the cached registry holding the kept configurable() settings.
func NewAdminConfigRegistry() *ConfigRegistry {
	return cachedAdminConfigRegistry().clone()
}

// ConfigKeyNotFoundError reports an unregistered configuration key.
type ConfigKeyNotFoundError struct {
	Key string
}

// Error returns the key and no value.
func (e *ConfigKeyNotFoundError) Error() string { return "config key not found: " + e.Key }

// DuplicateConfigKeyError reports a second registration of the same key.
type DuplicateConfigKeyError struct {
	Key string
}

// Error returns the duplicated key and no value.
func (e *DuplicateConfigKeyError) Error() string { return "config key already registered: " + e.Key }

// ConfigValueError reports an invalid setting value. It carries a bounded category and no value.
type ConfigValueError struct {
	Key      string
	Category string
}

// Error returns the key and the category.
func (e *ConfigValueError) Error() string {
	return "invalid config value for " + e.Key + ": " + e.Category
}

// Register adds one definition. A duplicate key is rejected and the first definition stays.
func (r *ConfigRegistry) Register(def ConfigDefinition) error {
	if err := validateDefinition(def); err != nil {
		return err
	}
	if r.definitions == nil {
		r.definitions = map[string]ConfigDefinition{}
	}
	if _, found := r.definitions[def.Key]; found {
		return &DuplicateConfigKeyError{Key: def.Key}
	}
	r.definitions[def.Key] = def
	r.order = append(r.order, def.Key)
	return nil
}

// Definition returns the registered definition, including a matching pattern definition.
func (r *ConfigRegistry) Definition(key string) (ConfigDefinition, bool) {
	return r.definitionFor(key)
}

func (r *ConfigRegistry) definitionFor(key string) (ConfigDefinition, bool) {
	if def, found := r.definitions[key]; found {
		return def, true
	}
	keyParts := strings.Split(key, ".")
	for _, registeredKey := range r.order {
		def := r.definitions[registeredKey]
		if !strings.Contains(def.Key, "*") || !patternKeyMatches(def.Key, keyParts) {
			continue
		}
		def.Key = key
		return def, true
	}
	return ConfigDefinition{}, false
}

func patternKeyMatches(pattern string, keyParts []string) bool {
	patternParts := strings.Split(pattern, ".")
	if len(patternParts) != len(keyParts) {
		return false
	}
	for index, part := range patternParts {
		if part != "*" && part != keyParts[index] {
			return false
		}
	}
	return true
}

// ResolveTier returns the approval tier of a registered key. An unknown key is leaf.
func (r *ConfigRegistry) ResolveTier(key string) ConfigTier {
	def, found := r.definitionFor(key)
	if !found {
		return ConfigTierLeaf
	}
	if def.Tier != "" {
		return def.Tier
	}
	if def.Swap == SwapRestart || slices.Contains(def.Edition, "team") {
		return ConfigTierDangerous
	}
	return ConfigTierLeaf
}

// Resolve returns the setting value from the first present permitted source.
func (r *ConfigRegistry) Resolve(key string, sources ConfigSources) (ConfigValue, error) {
	def, found := r.definitionFor(key)
	if !found {
		return ConfigValue{}, &ConfigKeyNotFoundError{Key: key}
	}
	if def.Sources&SourceExplicitOverride != 0 {
		if override, present := explicitOverride(sources.Overrides, key); present {
			return resolveOverride(def, override)
		}
	}
	if def.Sources&SourceBootEnvironment != 0 && def.EnvKey != "" && sources.Environment != nil {
		if raw, present := sources.Environment.Lookup(def.EnvKey); present {
			return parseTextValue(def, raw)
		}
	}
	if def.Sources&SourceAuthoredTOML != 0 {
		if value, present := sources.TOML[key]; present {
			return validateTypedValue(def, value)
		}
	}
	return def.Value, nil
}

// GuardrailSettings is the startup view of the guardrail guard.
type GuardrailSettings struct {
	ScreenTimeout time.Duration
}

// ResolveGuardrailSettings resolves the guardrail timeout and converts it to a duration.
func ResolveGuardrailSettings(registry *ConfigRegistry, sources ConfigSources) (GuardrailSettings, error) {
	value, err := registry.Resolve(GuardrailScreenTimeoutKey, sources)
	if err != nil {
		return GuardrailSettings{}, err
	}
	milliseconds, ok := value.Int()
	if !ok {
		return GuardrailSettings{}, &ConfigValueError{
			Key: GuardrailScreenTimeoutKey, Category: ConfigValueNotANumber,
		}
	}
	return GuardrailSettings{ScreenTimeout: time.Duration(milliseconds) * time.Millisecond}, nil
}

func validateDefinition(def ConfigDefinition) error {
	if def.Key == "" || def.Description == "" {
		return &ConfigValueError{Key: def.Key, Category: ConfigValueKindMismatch}
	}
	switch def.Value.Kind {
	case ConfigValueBoolean, ConfigValueNumber, ConfigValueText, ConfigValueArray:
	default:
		return &ConfigValueError{Key: def.Key, Category: ConfigValueKindMismatch}
	}
	if def.HasBounds && def.Min > def.Max {
		return &ConfigValueError{Key: def.Key, Category: ConfigValueOutOfRange}
	}
	return nil
}

func explicitOverride(overrides []ConfigOverride, key string) (ConfigOverride, bool) {
	for _, override := range overrides {
		if override.Key == key {
			return override, true
		}
	}
	return ConfigOverride{}, false
}

func resolveOverride(def ConfigDefinition, override ConfigOverride) (ConfigValue, error) {
	if override.Value == nil {
		if def.Nullable {
			return ConfigValue{Kind: def.Value.Kind, Null: true}, nil
		}
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNull}
	}
	return parseTextValue(def, *override.Value)
}

func parseTextValue(def ConfigDefinition, raw string) (ConfigValue, error) {
	text := strings.TrimSpace(raw)
	switch def.Value.Kind {
	case ConfigValueBoolean:
		value, ok := parseBoolean(text)
		if !ok {
			return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotABoolean}
		}
		return BoolValue(value), nil
	case ConfigValueNumber:
		return parseDecimalValue(def, text)
	case ConfigValueText:
		if len(def.Allowed) > 0 && !slices.Contains(def.Allowed, raw) {
			return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotAllowed}
		}
		return TextValue(raw), nil
	case ConfigValueArray:
		items, ok := parseStringList(text)
		if !ok {
			return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotAList}
		}
		return ArrayValue(items), nil
	default:
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueKindMismatch}
	}
}

// parseStringList parses a JSON string array or a comma-separated list.
func parseStringList(text string) ([]string, bool) {
	if strings.HasPrefix(text, "[") {
		var items []string
		if err := json.Unmarshal([]byte(text), &items); err != nil || items == nil {
			return nil, false
		}
		return items, true
	}
	if text == "" {
		return []string{}, true
	}
	parts := strings.Split(text, ",")
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		item := strings.TrimSpace(part)
		if item != "" {
			items = append(items, item)
		}
	}
	return items, true
}

// Go regular expressions treat \d as ASCII decimal digits.
const decimalNumberPattern = `^[+-]?\d+(\.\d+)?([eE][+-]?\d+)?$`

var decimalNumber = regexp.MustCompile(decimalNumberPattern)

func parseDecimalValue(def ConfigDefinition, text string) (ConfigValue, error) {
	if !decimalNumber.MatchString(text) {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotANumber}
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotANumber}
	}
	return validateNumber(def, value)
}

func validateTypedValue(def ConfigDefinition, value ConfigValue) (ConfigValue, error) {
	if value.Kind != def.Value.Kind {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueKindMismatch}
	}
	if value.Null {
		if !def.Nullable {
			return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNull}
		}
		return ConfigValue{Kind: def.Value.Kind, Null: true}, nil
	}
	if value.Kind == ConfigValueNumber {
		return validateNumber(def, value.Number)
	}
	if value.Kind == ConfigValueText && len(def.Allowed) > 0 && !slices.Contains(def.Allowed, value.Text) {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotAllowed}
	}
	if value.Kind == ConfigValueArray {
		return ArrayValue(value.Items), nil
	}
	return value, nil
}

func validateNumber(def ConfigDefinition, value float64) (ConfigValue, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotANumber}
	}
	if def.Integer && math.Trunc(value) != value {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueNotANumber}
	}
	if def.HasBounds && (value < def.Min || value > def.Max) {
		return ConfigValue{}, &ConfigValueError{Key: def.Key, Category: ConfigValueOutOfRange}
	}
	return NumberValue(value), nil
}

func parseBoolean(text string) (value, ok bool) {
	switch strings.ToLower(text) {
	case "true", "1":
		return true, true
	case falseText, "0":
		return false, true
	default:
		return false, false
	}
}
