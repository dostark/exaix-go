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

// PortalGrantTTL validates an optional TTL in seconds and returns the effective duration.
func PortalGrantTTL(seconds *int64) (time.Duration, bool) {
	if seconds == nil {
		return DefaultPortalGrantTTL, true
	}
	if *seconds < 1 || *seconds > int64(MaxPortalGrantTTL/time.Second) {
		return 0, false
	}
	return time.Duration(*seconds) * time.Second, true
}
