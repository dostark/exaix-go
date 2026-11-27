package l1

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	defaultConfigContent = "[system]\nroot = \".\"\nversion = \"1.0.0\"\nlog_level = \"info\""

	portalCreatedFormat = "2006-01-02T15:04:05.000Z"
	portalAliasMax      = 128
	portalPathMax       = 1024
	configReadMissing   = "missing"
)

// ConfigFileStore reads and atomically replaces one configuration file.
// Platform supplies the grant-bound implementation.
type ConfigFileStore interface {
	// ReadConfigFile returns the current bytes. A missing file keeps its read category.
	ReadConfigFile(ctx context.Context) ([]byte, error)
	// ReplaceConfigFile atomically replaces the file with content.
	ReplaceConfigFile(ctx context.Context, content []byte) error
}

// PortalConfigEntry is the authored data of one [[portals]] entry.
type PortalConfigEntry struct {
	Alias             string
	TargetPath        string
	DefaultBranch     string
	ExecutionStrategy string
}

// PortalConfigError reports invalid portal data. It names the field and no authored value.
type PortalConfigError struct {
	Field string
}

// Error returns the field name.
func (e *PortalConfigError) Error() string { return "invalid portal configuration: " + e.Field }

// EnsureConfigFile writes the bootstrap file only when the file is absent.
// An existing file is validated and never replaced. A second call changes nothing.
func EnsureConfigFile(ctx context.Context, store ConfigFileStore) error {
	if store == nil {
		return errors.New("ensure config file: missing store")
	}
	content, err := store.ReadConfigFile(ctx)
	if err == nil {
		if _, decodeErr := schemas.DecodeConfig(content, schemas.DefaultLimits()); decodeErr != nil {
			return fmt.Errorf("ensure config file: %w", decodeErr)
		}
		return nil
	}
	var kinded interface{ ReadKind() string }
	if !errors.As(err, &kinded) || kinded.ReadKind() != configReadMissing {
		return fmt.Errorf("ensure config file: %w", err)
	}
	if _, decodeErr := schemas.DecodeConfig([]byte(defaultConfigContent), schemas.DefaultLimits()); decodeErr != nil {
		return fmt.Errorf("ensure config file: %w", decodeErr)
	}
	return store.ReplaceConfigFile(ctx, []byte(defaultConfigContent))
}

// UpdatePortalConfig appends one portal entry and replaces the file atomically.
// It validates the old and the new document and preserves every unrelated field.
func UpdatePortalConfig(
	ctx context.Context, store ConfigFileStore, entry PortalConfigEntry, created time.Time,
) error {
	if store == nil {
		return errors.New("update portal config: missing store")
	}
	if err := validatePortalEntry(entry); err != nil {
		return err
	}
	content, err := store.ReadConfigFile(ctx)
	if err != nil {
		return fmt.Errorf("update portal config: %w", err)
	}
	if _, decodeErr := schemas.DecodeConfig(content, schemas.DefaultLimits()); decodeErr != nil {
		return fmt.Errorf("update portal config: %w", decodeErr)
	}
	updated := appendPortalEntry(content, entry, created)
	if _, decodeErr := schemas.DecodeConfig(updated, schemas.DefaultLimits()); decodeErr != nil {
		return fmt.Errorf("update portal config: %w", decodeErr)
	}
	return store.ReplaceConfigFile(ctx, updated)
}

func appendPortalEntry(content []byte, entry PortalConfigEntry, created time.Time) []byte {
	var builder strings.Builder
	builder.Write(content)
	builder.WriteString("\n[[portals]]\nalias = \"")
	builder.WriteString(entry.Alias)
	builder.WriteString("\"\ntarget_path = \"")
	builder.WriteString(entry.TargetPath)
	builder.WriteString("\"\ncreated = \"")
	builder.WriteString(created.UTC().Format(portalCreatedFormat))
	builder.WriteString("\"\n")
	if entry.DefaultBranch != "" {
		builder.WriteString("default_branch = \"")
		builder.WriteString(entry.DefaultBranch)
		builder.WriteString("\"\n")
	}
	if entry.ExecutionStrategy != "" {
		builder.WriteString("execution_strategy = \"")
		builder.WriteString(entry.ExecutionStrategy)
		builder.WriteString("\"\n")
	}
	return []byte(builder.String())
}

func validatePortalEntry(entry PortalConfigEntry) error {
	switch {
	case !safeTOMLText(entry.Alias) || len(entry.Alias) > portalAliasMax:
		return &PortalConfigError{Field: "alias"}
	case !safeTOMLText(entry.TargetPath) || len(entry.TargetPath) > portalPathMax:
		return &PortalConfigError{Field: "target_path"}
	case entry.DefaultBranch != "" && !safeTOMLText(entry.DefaultBranch):
		return &PortalConfigError{Field: "default_branch"}
	case entry.ExecutionStrategy != "" && !safeTOMLText(entry.ExecutionStrategy):
		return &PortalConfigError{Field: "execution_strategy"}
	default:
		return nil
	}
}

// safeTOMLText rejects text that would break out of a TOML basic string.
func safeTOMLText(value string) bool {
	if value == "" {
		return false
	}
	for _, character := range value {
		if character < 0x20 || character == 0x7f || character == '"' || character == '\\' {
			return false
		}
	}
	return true
}
