package platform

import (
	"context"
	"errors"
)

var errNilConfigFileWriter = errors.New("config file writer is nil")

// ConfigFileWriter reads and atomically replaces one configuration file under a scoped root.
// It exposes one bound file and never the root or a host path.
type ConfigFileWriter struct {
	writer *RootWriter
}

// NewConfigFileWriter wraps the write capability of one configuration file.
func NewConfigFileWriter(writer *RootWriter) *ConfigFileWriter {
	return &ConfigFileWriter{writer: writer}
}

// ReadConfigFile returns the bytes of the bound file. A missing file keeps its read category.
func (w *ConfigFileWriter) ReadConfigFile(ctx context.Context) ([]byte, error) {
	if w == nil || w.writer == nil {
		return nil, errNilConfigFileWriter
	}
	return w.writer.Read(ctx)
}

// ReplaceConfigFile atomically replaces the bound file with content.
func (w *ConfigFileWriter) ReplaceConfigFile(ctx context.Context, content []byte) error {
	if w == nil || w.writer == nil {
		return errNilConfigFileWriter
	}
	return w.writer.Replace(ctx, content)
}
