package platform

import (
	"context"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ConfigFileSource reads configuration files from one operator-selected directory.
// It holds the directory root open until Close. A trusted local caller opens it for one command.
type ConfigFileSource struct {
	files *rootFiles
}

// OpenConfigFileSource opens the directory that holds the configuration file.
func OpenConfigFileSource(dir string) (*ConfigFileSource, error) {
	files, err := openRootFiles(dir, false)
	if err != nil {
		return nil, err
	}
	return &ConfigFileSource{files: files}, nil
}

// ReadConfigFile returns the bytes of one regular file in the root.
// It rejects a name with a separator, a symlink, a file of another kind and a file over the decoder limit.
func (s *ConfigFileSource) ReadConfigFile(ctx context.Context, name string) ([]byte, error) {
	data, _, err := s.files.readFile(ctx, name, schemas.MaxDocumentBytes)
	return data, err
}

// Close releases the root. A later read returns the closed category. A second Close returns nil.
func (s *ConfigFileSource) Close() error { return s.files.close() }
