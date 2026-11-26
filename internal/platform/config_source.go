package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ConfigReadKind names the category of a failed configuration read.
type ConfigReadKind string

// The categories of a failed configuration read.
const (
	ConfigReadInvalidName ConfigReadKind = "invalid_name"
	ConfigReadMissing     ConfigReadKind = "missing"
	ConfigReadNotRegular  ConfigReadKind = "not_regular"
	ConfigReadSymlink     ConfigReadKind = "symlink"
	ConfigReadTooLarge    ConfigReadKind = "too_large"
	ConfigReadClosed      ConfigReadKind = "closed"
	ConfigReadUnreadable  ConfigReadKind = "unreadable"
)

// invalidNameChars cannot appear in a base file name.
const invalidNameChars = "/\\\x00"

var errOverLimit = errors.New("document exceeds the decoder byte limit")

// ConfigReadError reports a failed configuration read with its category and relative file name.
// Its text carries no host directory. The wrapped cause stays available through errors.Unwrap.
type ConfigReadError struct {
	// Name is the requested base file name. It is empty when the request was not a base name.
	Name  string
	Kind  ConfigReadKind
	cause error
}

// Error returns the category and the relative file name.
func (e *ConfigReadError) Error() string {
	if e.Name == "" {
		return "config file " + string(e.Kind)
	}
	return "config file " + string(e.Kind) + ": " + e.Name
}

// Unwrap returns the host error that caused the failure, when there is one.
func (e *ConfigReadError) Unwrap() error { return e.cause }

// ConfigFileSource reads configuration files from one operator-selected directory.
// It holds the directory root open until Close. A trusted local caller opens it for one command.
type ConfigFileSource struct {
	mu   sync.RWMutex
	root *os.Root
}

// OpenConfigFileSource opens the directory that holds the configuration file.
func OpenConfigFileSource(dir string) (*ConfigFileSource, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, &ConfigReadError{Kind: ConfigReadUnreadable, cause: err}
	}
	return &ConfigFileSource{root: root}, nil
}

// ReadConfigFile returns the bytes of one regular file in the root.
// It rejects a name with a separator, a symlink, a file of another kind and a file over the decoder limit.
func (s *ConfigFileSource) ReadConfigFile(ctx context.Context, name string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.root == nil {
		return nil, &ConfigReadError{Name: name, Kind: ConfigReadClosed}
	}
	if !isBaseName(name) {
		return nil, &ConfigReadError{Kind: ConfigReadInvalidName}
	}
	info, err := s.root.Lstat(name)
	if err != nil {
		return nil, classifyRead(name, err)
	}
	if kind := rejectedKind(info); kind != "" {
		return nil, &ConfigReadError{Name: name, Kind: kind}
	}
	return s.readRegular(name, info)
}

func (s *ConfigFileSource) readRegular(name string, listed fs.FileInfo) ([]byte, error) {
	file, err := s.root.Open(name)
	if err != nil {
		return nil, classifyRead(name, err)
	}
	defer func() { _ = file.Close() }()
	opened, err := file.Stat()
	if err != nil {
		return nil, classifyRead(name, err)
	}
	if !os.SameFile(listed, opened) {
		return nil, &ConfigReadError{Name: name, Kind: ConfigReadUnreadable}
	}
	data, err := readWithinLimit(file)
	if errors.Is(err, errOverLimit) {
		return nil, &ConfigReadError{Name: name, Kind: ConfigReadTooLarge}
	}
	if err != nil {
		return nil, classifyRead(name, err)
	}
	return data, nil
}

// readWithinLimit reads at most one byte past the decoder limit. A source that reports no size cannot exceed the cap.
func readWithinLimit(source io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(source, schemas.MaxDocumentBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > schemas.MaxDocumentBytes {
		return nil, errOverLimit
	}
	return data, nil
}

// Close releases the root. A later read returns the closed category. A second Close returns nil.
func (s *ConfigFileSource) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.root == nil {
		return nil
	}
	err := s.root.Close()
	s.root = nil
	return err
}

func isBaseName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsAny(name, invalidNameChars) && filepath.IsLocal(name)
}

func rejectedKind(info fs.FileInfo) ConfigReadKind {
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		return ConfigReadSymlink
	case !info.Mode().IsRegular():
		return ConfigReadNotRegular
	case info.Size() > schemas.MaxDocumentBytes:
		return ConfigReadTooLarge
	default:
		return ""
	}
}

func classifyRead(name string, err error) error {
	kind := ConfigReadUnreadable
	if errors.Is(err, fs.ErrNotExist) {
		kind = ConfigReadMissing
	}
	return &ConfigReadError{Name: name, Kind: kind, cause: err}
}
