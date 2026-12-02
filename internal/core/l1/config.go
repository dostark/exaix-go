package l1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"path/filepath"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ConfigFileReader reads one operator-selected configuration file by its base file name.
// The platform owns the root, the file kind checks and the byte limit.
type ConfigFileReader interface {
	// ReadConfigFile returns the exact bytes of the named regular file.
	ReadConfigFile(ctx context.Context, name string) ([]byte, error)
}

// ConfigFileResult is the redacted outcome of loading one configuration file.
// It holds no authored text other than the values below and no host path.
type ConfigFileResult struct {
	// LogLevel is the effective log level, with the schema default when the file omits it.
	LogLevel leaf.LogLevel
	// Root is the system root relative to the directory of the file, in cleaned slash form.
	// It is empty when the authored root is absolute.
	Root string
	// RootAbsolute reports an authored absolute root. The host path is not retained.
	RootAbsolute bool
	// Checksum is the lowercase SHA-256 of the file bytes. It names one startup generation.
	Checksum string
}

// LoadConfigFile reads the named file through the reader and decodes it with the bounded schema decoder.
// A read failure and a validation failure keep their types for errors.As.
func LoadConfigFile(ctx context.Context, reader ConfigFileReader, name string) (ConfigFileResult, error) {
	loaded, err := decodeStartupConfig(ctx, reader, name)
	if err != nil {
		return ConfigFileResult{}, err
	}
	config := loaded.Config
	result := ConfigFileResult{LogLevel: config.System.LogLevel, Checksum: loaded.Generation}
	if filepath.IsAbs(config.System.Root) || path.IsAbs(config.System.Root) {
		result.RootAbsolute = true
		return result, nil
	}
	result.Root = path.Clean(filepath.ToSlash(config.System.Root))
	return result, nil
}

func decodeStartupConfig(ctx context.Context, reader ConfigFileReader, name string) (StartupConfig, error) {
	if reader == nil {
		return StartupConfig{}, errors.New("load config file: missing reader")
	}
	raw, err := reader.ReadConfigFile(ctx, name)
	if err != nil {
		return StartupConfig{}, fmt.Errorf("load config file: %w", err)
	}
	config, err := schemas.DecodeConfig(raw, schemas.DefaultLimits())
	if err != nil {
		return StartupConfig{}, fmt.Errorf("load config file: %w", err)
	}
	digest := sha256.Sum256(raw)
	return StartupConfig{Config: config, Generation: hex.EncodeToString(digest[:])}, nil
}
