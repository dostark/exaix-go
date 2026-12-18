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
)

// StartupConfigSelection names the inputs that select the startup file.
type StartupConfigSelection struct {
	// ExplicitPath is the operator-supplied path. It wins over every other source.
	ExplicitPath string
	// Environment is the allowlisted startup environment.
	Environment BootEnvironment
	// StartupDir is the directory that resolves a relative path and holds the default file.
	StartupDir string
}

// Select returns the selected path and its source category.
func (s StartupConfigSelection) Select() (string, ConfigSourceCategory) {
	if s.ExplicitPath != "" {
		return resolveStartupPath(s.StartupDir, s.ExplicitPath), ConfigSourceExplicitFile
	}
	if s.Environment != nil {
		if value, found := s.Environment.Lookup(EnvConfigPath); found && value != "" {
			return resolveStartupPath(s.StartupDir, value), ConfigSourceEnvironmentFile
		}
	}
	return filepath.Join(s.StartupDir, DefaultConfigFileName), ConfigSourceDefaultFile
}

// ConfigLoadedRecord is the redacted success record of one startup activation.
type ConfigLoadedRecord struct {
	TraceID    string
	Source     ConfigSourceCategory
	Generation string
}

// ConfigLoadFailedRecord is the redacted failure record of one startup activation.
type ConfigLoadFailedRecord struct {
	TraceID    string
	Source     ConfigSourceCategory
	Generation string
	Category   string
}

// ConfigLifecycle receives the redacted startup records.
type ConfigLifecycle interface {
	// ConfigLoaded records a successful activation.
	ConfigLoaded(ConfigLoadedRecord)
	// ConfigLoadFailed records a rejected activation.
	ConfigLoadFailed(ConfigLoadFailedRecord)
}

// SlogConfigLifecycle writes the startup records to a logger.
type SlogConfigLifecycle struct {
	Logger *slog.Logger
}

// ConfigLoaded records a successful activation at info level.
func (l SlogConfigLifecycle) ConfigLoaded(record ConfigLoadedRecord) {
	if l.Logger == nil {
		return
	}
	l.Logger.Info(configLoadedEvent,
		logFieldTraceID, record.TraceID, logFieldSource, string(record.Source), logFieldGeneration, record.Generation)
}

// ConfigLoadFailed records a rejected activation at warning level.
func (l SlogConfigLifecycle) ConfigLoadFailed(record ConfigLoadFailedRecord) {
	if l.Logger == nil {
		return
	}
	l.Logger.Warn(configLoadFailedEvent, logFieldTraceID, record.TraceID, logFieldSource, string(record.Source),
		logFieldGeneration, record.Generation, logFieldCategory, record.Category)
}

// StartupConfig is the typed result of startup activation.
type StartupConfig struct {
	Config     schemas.Config
	Generation string
	Source     ConfigSourceCategory
}

// ActivateStartupConfig loads one startup file and records the redacted outcome.
// The generation is the checksum of the accepted bytes. A rejected file records no value or path.
func ActivateStartupConfig(
	ctx context.Context, reader ConfigFileReader, name string, source ConfigSourceCategory,
	traceID string, lifecycle ConfigLifecycle,
) (StartupConfig, error) {
	result, err := decodeStartupConfig(ctx, reader, name)
	if err == nil {
		result.Source = source
	}
	if lifecycle == nil {
		return result, err
	}
	if err != nil {
		lifecycle.ConfigLoadFailed(ConfigLoadFailedRecord{
			TraceID: traceID, Source: source, Generation: configGenerationNone,
			Category: ConfigFailureCategory(err),
		})
		return StartupConfig{}, err
	}
	lifecycle.ConfigLoaded(ConfigLoadedRecord{TraceID: traceID, Source: source, Generation: result.Generation})
	return result, nil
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
