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
		`(?:/home|/Users|/root|/var|/etc|/tmp|/opt|/srv|/mnt|/private)(?:/` + hostPathTail + `)+`)
	hostHomePathPattern    = regexp.MustCompile(`~(?:/` + hostPathTail + `)+`)
	hostWindowsPathPattern = regexp.MustCompile(`[A-Za-z]:\\` + hostPathTail)
)

// RedactOutbound strips secrets and host paths from outbound text before delivery.
// Secrets reuse l0.RedactSecrets and are never rebuilt here.
func RedactOutbound(text string) string {
	redacted, _ := l0.RedactSecrets(text)
	redacted = hostWindowsPathPattern.ReplaceAllString(redacted, HostPathPlaceholder)
	redacted = hostUnixPathPattern.ReplaceAllString(redacted, HostPathPlaceholder)
	return hostHomePathPattern.ReplaceAllString(redacted, HostPathPlaceholder)
}
