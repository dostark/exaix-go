package l0

import (
	"regexp"
	"strings"
)

const redactionMarker = "[REDACTED]"

var (
	privateKeyBlockPattern = regexp.MustCompile(
		`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	bearerTokenPattern = regexp.MustCompile(`\bBearer[` + jsSpaceClass + `]+[A-Za-z0-9\-._~+/]+=*`)
	controlBytePattern = regexp.MustCompile(`[\x00-\x08\x0B-\x1F\x7F]`)
)

// RedactionResult is a redacted text and the number of redactions.
type RedactionResult struct {
	Text          string `json:"text"`
	RedactedCount int    `json:"redactedCount"`
}

// StripTerminalControlBytes removes control bytes, and keeps tab and newline, to stop escape sequence injection.
func StripTerminalControlBytes(text string) string {
	return controlBytePattern.ReplaceAllString(text, "")
}

// ContainsKnownSecret reports whether text contains any non-empty secret verbatim.
func ContainsKnownSecret(text string, knownSecrets []string) bool {
	for _, secret := range knownSecrets {
		if secret != "" && strings.Contains(text, secret) {
			return true
		}
	}
	return false
}

// RedactKnownSecrets redacts each known secret value, and then private key blocks and bearer tokens.
func RedactKnownSecrets(text string, knownSecrets []string) RedactionResult {
	result := text
	redacted := 0
	for _, secret := range knownSecrets {
		if secret == "" {
			continue
		}
		count := strings.Count(result, secret)
		if count == 0 {
			continue
		}
		redacted += count
		result = strings.ReplaceAll(result, secret, redactionMarker)
	}
	for _, pattern := range []*regexp.Regexp{privateKeyBlockPattern, bearerTokenPattern} {
		result = pattern.ReplaceAllStringFunc(result, func(string) string {
			redacted++
			return redactionMarker
		})
	}
	return RedactionResult{Text: result, RedactedCount: redacted}
}
