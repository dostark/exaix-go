package ingress

import (
	"regexp"

	"github.com/dostark/exaix-go/internal/core/l0"
)

// HostPathPlaceholder replaces host filesystem paths in outbound text.
const HostPathPlaceholder = "[host-path]"

const hostPathTail = `[^\s"'` + "`" + `)\]]*`

var (
	hostUnixPathPattern = regexp.MustCompile(
		`/[A-Za-z0-9._-]+(?:/` + hostPathTail + `)+`)
	hostHomePathPattern    = regexp.MustCompile(`~(?:[A-Za-z][A-Za-z0-9._-]*)?(?:/` + hostPathTail + `)+`)
	hostWindowsPathPattern = regexp.MustCompile(`(?:[A-Za-z]:[\\/]|\\\\)` + hostPathTail)
)

// RedactOutbound strips secrets and host paths from outbound text before delivery.
// Secrets reuse l0.RedactSecrets and are never rebuilt here.
func RedactOutbound(text string) string {
	redacted, _ := l0.RedactSecrets(text)
	redacted = hostWindowsPathPattern.ReplaceAllString(redacted, HostPathPlaceholder)
	redacted = hostHomePathPattern.ReplaceAllString(redacted, HostPathPlaceholder)
	return hostUnixPathPattern.ReplaceAllString(redacted, HostPathPlaceholder)
}
