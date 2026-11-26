package l1

import "github.com/dostark/exaix-go/internal/schemas"

// DefaultPaths returns the pinned workspace path defaults.
// The workspace root is separate from these defaults and does not change them.
func DefaultPaths() schemas.PathsConfig { return schemas.DefaultPaths() }
