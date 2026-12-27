package l1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ConfigOverridesError reports the stored overrides that the registry refuses, in key order.
type ConfigOverridesError struct {
	Refused []*ConfigValueError
}

// Error returns one line for each refused override, with its key and its category and no value.
func (e *ConfigOverridesError) Error() string {
	lines := make([]string, 0, len(e.Refused))
	for _, refused := range e.Refused {
		lines = append(lines, refused.Error())
	}
	return strings.Join(lines, "\n")
}

// Unwrap returns the first refused override.
func (e *ConfigOverridesError) Unwrap() error { return e.Refused[0] }

// LoadStartupConfigWithOverrides loads one startup file, overlays the registered config.db overrides
// and returns the merged configuration. The generation covers the TOML bytes and the override set.
//
//nolint:revive // The explicit inputs keep the startup load call sites readable.
func LoadStartupConfigWithOverrides(
	ctx context.Context, reader ConfigFileReader, name string, source ConfigSourceCategory,
	traceID string, logger *slog.Logger, registry *ConfigRegistry, overrides []ConfigOverride,
) (StartupConfig, error) {
	result, err := loadStartupConfigWithOverrides(ctx, reader, name, registry, overrides)
	if err == nil {
		result.Source = source
	}
	logConfigOutcome(logger, traceID, source, result.Generation, err)
	if err != nil {
		return StartupConfig{}, err
	}
	return result, nil
}

func loadStartupConfigWithOverrides(
	ctx context.Context, reader ConfigFileReader, name string, registry *ConfigRegistry, overrides []ConfigOverride,
) (StartupConfig, error) {
	if reader == nil {
		return StartupConfig{}, errors.New("load config file: missing reader")
	}
	raw, err := reader.ReadConfigFile(ctx, name)
	if err != nil {
		return StartupConfig{}, fmt.Errorf("load config file: %w", err)
	}
	if len(overrides) == 0 {
		config, decodeErr := schemas.DecodeConfig(raw, schemas.DefaultLimits())
		if decodeErr != nil {
			return StartupConfig{}, fmt.Errorf("load config file: %w", decodeErr)
		}
		digest := sha256.Sum256(raw)
		return StartupConfig{Config: config, Generation: hex.EncodeToString(digest[:])}, nil
	}
	value, err := schemas.DecodeTOML(raw, schemas.DefaultLimits())
	if err != nil {
		return StartupConfig{}, fmt.Errorf("load config file: %w", err)
	}
	merged, lines, err := applyConfigOverrides(value, registry, overrides)
	if err != nil {
		return StartupConfig{}, fmt.Errorf("load config file: %w", err)
	}
	config, err := schemas.DecodeConfigValue(merged, schemas.DefaultLimits())
	if err != nil {
		return StartupConfig{}, fmt.Errorf("load config file: %w", err)
	}
	if len(lines) == 0 {
		digest := sha256.Sum256(raw)
		return StartupConfig{Config: config, Generation: hex.EncodeToString(digest[:])}, nil
	}
	return StartupConfig{Config: config, Generation: overrideGeneration(raw, lines)}, nil
}

// applyConfigOverrides overlays the registered overrides on one decoded TOML value.
// Unknown keys are skipped. Refused overrides are a ConfigOverridesError.
// The returned lines describe the applied overrides in key order.
func applyConfigOverrides(
	value schemas.Value, registry *ConfigRegistry, overrides []ConfigOverride,
) (schemas.Value, []string, error) {
	sorted := slices.Clone(overrides)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	lines := make([]string, 0, len(sorted))
	var refused []*ConfigValueError
	for _, override := range sorted {
		if _, found := registry.Definition(override.Key); !found {
			continue
		}
		resolved, err := registry.Resolve(override.Key, ConfigSources{
			Overrides: []ConfigOverride{override},
		})
		if invalid, ok := errors.AsType[*ConfigValueError](err); ok {
			refused = append(refused, invalid)
			continue
		}
		if err != nil {
			return schemas.Value{}, nil, err
		}
		converted, err := configValueToSchema(resolved)
		if err != nil {
			return schemas.Value{}, nil, err
		}
		setConfigPath(&value, strings.Split(override.Key, "."), converted)
		lines = append(lines, override.Key+"="+resolved.Display())
	}
	if len(refused) > 0 {
		return schemas.Value{}, nil, &ConfigOverridesError{Refused: refused}
	}
	return value, lines, nil
}

func configValueToSchema(value ConfigValue) (schemas.Value, error) {
	if value.Null {
		return schemas.Value{Kind: schemas.KindNull}, nil
	}
	switch value.Kind {
	case ConfigValueBoolean:
		return schemas.Value{Kind: schemas.KindBool, Bool: value.Boolean}, nil
	case ConfigValueNumber:
		return schemaNumberValue(value.Number), nil
	case ConfigValueText:
		return schemas.Value{Kind: schemas.KindString, Text: value.Text}, nil
	case ConfigValueArray:
		items := make([]schemas.Value, 0, len(value.Items))
		for _, item := range value.Items {
			items = append(items, schemas.Value{Kind: schemas.KindString, Text: item})
		}
		return schemas.Value{Kind: schemas.KindList, Items: items}, nil
	default:
		return schemas.Value{}, &ConfigValueError{Key: "", Category: ConfigValueKindMismatch}
	}
}

func schemaNumberValue(number float64) schemas.Value {
	if math.Trunc(number) == number && math.Abs(number) <= 1<<53 {
		return schemas.Value{Kind: schemas.KindInt, Number: strconv.FormatInt(int64(number), 10)}
	}
	return schemas.Value{Kind: schemas.KindFloat, Number: strconv.FormatFloat(number, 'g', -1, 64)}
}

func setConfigPath(value *schemas.Value, segments []string, leaf schemas.Value) {
	if len(segments) == 0 {
		return
	}
	if value.Fields == nil {
		value.Fields = map[string]schemas.Value{}
	}
	fields := value.Fields
	for _, segment := range segments[:len(segments)-1] {
		next, found := fields[segment]
		if !found || next.Kind != schemas.KindMap {
			next = schemas.Value{Kind: schemas.KindMap, Fields: map[string]schemas.Value{}}
		}
		if next.Fields == nil {
			next.Fields = map[string]schemas.Value{}
		}
		fields[segment] = next
		fields = next.Fields
	}
	fields[segments[len(segments)-1]] = leaf
}

func overrideGeneration(raw []byte, lines []string) string {
	digest := sha256.New()
	_, _ = digest.Write(raw)
	_, _ = digest.Write([]byte("\n"))
	for _, line := range lines {
		_, _ = digest.Write([]byte(line))
		_, _ = digest.Write([]byte("\n"))
	}
	return hex.EncodeToString(digest.Sum(nil))
}
