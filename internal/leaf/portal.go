package leaf

import "time"

const (
	// MaxPortalReadBytes limits one portal file read.
	MaxPortalReadBytes = 1 << 20
	// MaxPortalPathBytes limits the relative file path in a portal read.
	MaxPortalPathBytes = 1024
	// MaxPortalAliasBytes limits one configured portal alias.
	MaxPortalAliasBytes = 64
	// DefaultPortalGrantTTL applies when the operator omits a lifetime.
	DefaultPortalGrantTTL = 5 * time.Minute
	// MaxPortalGrantTTL limits the lifetime of an issued grant.
	MaxPortalGrantTTL = time.Hour
)
