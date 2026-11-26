package platform

import "context"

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
	return w.writer.Read(ctx)
}

// ReplaceConfigFile atomically replaces the bound file with content.
func (w *ConfigFileWriter) ReplaceConfigFile(ctx context.Context, content []byte) error {
	return w.writer.Replace(ctx, content)
}
