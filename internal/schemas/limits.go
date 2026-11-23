package schemas

import "fmt"

// Default input bounds enforced by every schema front door.
const (
	MaxDocumentBytes     = 1 << 20
	MaxNestingDepth      = 64
	MaxCollectionEntries = 10_000
	MaxYAMLAliases       = 10
)

const (
	objectCollection = "object"
	listCollection   = "list"
)

// Limits holds the byte, nesting, collection, and YAML alias bounds for a decode call.
type Limits struct {
	MaxDocumentBytes     int
	MaxNestingDepth      int
	MaxCollectionEntries int
	MaxYAMLAliases       int
}

// DefaultLimits returns the standard hostile-input bounds.
func DefaultLimits() Limits {
	return Limits{
		MaxDocumentBytes:     MaxDocumentBytes,
		MaxNestingDepth:      MaxNestingDepth,
		MaxCollectionEntries: MaxCollectionEntries,
		MaxYAMLAliases:       MaxYAMLAliases,
	}
}

func resolveLimits(in Limits) Limits {
	out := DefaultLimits()
	if in.MaxDocumentBytes > 0 {
		out.MaxDocumentBytes = in.MaxDocumentBytes
	}
	if in.MaxNestingDepth > 0 {
		out.MaxNestingDepth = in.MaxNestingDepth
	}
	if in.MaxCollectionEntries > 0 {
		out.MaxCollectionEntries = in.MaxCollectionEntries
	}
	if in.MaxYAMLAliases > 0 {
		out.MaxYAMLAliases = in.MaxYAMLAliases
	}
	return out
}

func checkDepthLimit(depth, maxDepth int) error {
	if depth <= maxDepth {
		return nil
	}
	return &ValidationError{Issues: []Issue{{
		Code:    IssueLimitExceeded,
		Message: fmt.Sprintf("nesting depth exceeds %d", maxDepth),
	}}}
}

func collectionLimitError(kind string, maxEntries int) error {
	return &ValidationError{Issues: []Issue{{
		Code:    IssueLimitExceeded,
		Message: fmt.Sprintf("%s entries exceed %d", kind, maxEntries),
	}}}
}
