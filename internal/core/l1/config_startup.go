package l1

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// DefaultConfigFileName is the startup file name in the startup directory.
	DefaultConfigFileName = "exa.config.toml"

	configLoadedEvent     = "config.loaded"
	configLoadFailedEvent = "config.load_failed"
	configGenerationNone  = "unavailable"

	configCategoryInvalid    = "invalid_config"
	configCategoryReadPrefix = "read_"
	configCategoryCanceled   = "canceled"
	configCategoryDeadline   = "deadline_exceeded"
	configCategoryUnknown    = "unknown"

	logFieldCategory   = "category"
	logFieldGeneration = "generation"
	logFieldPortalID   = "portal_id"
	logFieldRevision   = "revision"
	logFieldSource     = "source"
	logFieldTenant     = "tenant"
	logFieldTraceID    = "trace_id"
)

// ConfigSourceCategory names the startup source of the configuration file.
type ConfigSourceCategory string

// The startup sources of the configuration file, in precedence order.
const (
	ConfigSourceExplicitFile    ConfigSourceCategory = "explicit"
	ConfigSourceEnvironmentFile ConfigSourceCategory = "environment"
	ConfigSourceDefaultFile     ConfigSourceCategory = "default"
	// EnvConfigPath names the startup configuration path override.
	EnvConfigPath = "EXA_CONFIG_PATH"
)

// StartupConfigSelection names the inputs that select the startup file.
type StartupConfigSelection struct {
	// ExplicitPath is the operator-supplied path. It wins over every other source.
	ExplicitPath string
	// Environment looks up a key in the allowlisted startup environment.
	Environment func(string) (string, bool)
	// StartupDir is the directory that resolves a relative path and holds the default file.
	StartupDir string
}

// Select returns the selected path and its source category.
func (s StartupConfigSelection) Select() (string, ConfigSourceCategory) {
	if s.ExplicitPath != "" {
		return resolveStartupPath(s.StartupDir, s.ExplicitPath), ConfigSourceExplicitFile
	}
	if s.Environment != nil {
		if value, found := s.Environment(EnvConfigPath); found && value != "" {
			return resolveStartupPath(s.StartupDir, value), ConfigSourceEnvironmentFile
		}
	}
	return filepath.Join(s.StartupDir, DefaultConfigFileName), ConfigSourceDefaultFile
}

// StartupConfig is the typed result of startup activation.
type StartupConfig struct {
	Config     schemas.Config
	Generation string
	Source     ConfigSourceCategory
}

// ActivateStartupConfig loads one startup file and logs the redacted outcome.
// The generation is the checksum of the accepted bytes. A rejected file logs no value or path.
func ActivateStartupConfig(
	ctx context.Context, reader ConfigFileReader, name string, source ConfigSourceCategory,
	traceID string, logger *slog.Logger,
) (StartupConfig, error) {
	result, err := decodeStartupConfig(ctx, reader, name)
	if err == nil {
		result.Source = source
	}
	logConfigOutcome(logger, traceID, source, result.Generation, err)
	if err != nil {
		return StartupConfig{}, err
	}
	return result, nil
}

func logConfigOutcome(
	logger *slog.Logger, traceID string, source ConfigSourceCategory, generation string, err error,
) {
	if logger == nil {
		return
	}
	if err != nil {
		logger.Warn(configLoadFailedEvent, logFieldTraceID, traceID, logFieldSource, string(source),
			logFieldGeneration, configGenerationNone, logFieldCategory, ConfigFailureCategory(err))
		return
	}
	logger.Info(configLoadedEvent,
		logFieldTraceID, traceID, logFieldSource, string(source), logFieldGeneration, generation)
}

func resolveStartupPath(startupDir, selected string) string {
	if filepath.IsAbs(selected) {
		return filepath.Clean(selected)
	}
	return filepath.Join(startupDir, selected)
}

// ConfigFailureCategory returns a bounded category and never an authored value or a host path.
func ConfigFailureCategory(err error) string {
	if validation, ok := errors.AsType[*schemas.ValidationError](err); ok {
		if len(validation.Issues) == 1 {
			return string(validation.Issues[0].Code)
		}
		return configCategoryInvalid
	}
	if invalid, ok := errors.AsType[*ConfigValueError](err); ok {
		return invalid.Category
	}
	var kinded interface{ ReadKind() string }
	if errors.As(err, &kinded) {
		return configCategoryReadPrefix + kinded.ReadKind()
	}
	switch {
	case errors.Is(err, context.Canceled):
		return configCategoryCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return configCategoryDeadline
	default:
		return configCategoryUnknown
	}
}
