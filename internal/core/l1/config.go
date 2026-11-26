package l1

import "context"

// ConfigFileReader reads one operator-selected configuration file by its base file name.
// The platform owns the root, the file kind checks and the byte limit.
type ConfigFileReader interface {
	// ReadConfigFile returns the exact bytes of the named regular file.
	ReadConfigFile(ctx context.Context, name string) ([]byte, error)
}
