package l0

import (
	"regexp"
	"strings"
)

// RedactedSecretPlaceholder replaces detected credentials and API keys in sanitized text.
const RedactedSecretPlaceholder = "[REDACTED_SECRET]"

const (
	secretCaptureGroupCount = 4
	secretPrefixGroup       = 1
	secretValueGroup        = 2
	secretSuffixGroup       = 3
)

var (
	secretPEMPrivateKey = regexp.MustCompile(
		`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`,
	)
	secretAnthropicKey  = regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{16,}\b`)
	secretSKKey         = regexp.MustCompile(`\bsk-(?:proj-|live-|test-|or-v1-)?[A-Za-z0-9_-]{16,}\b`)
	secretGitHubClassic = regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs|ghr)_[A-Za-z0-9]{20,}\b`)
	secretGitHubFine    = regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`)
	secretGoogleAPIKey  = regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{30,}\b`)
	secretAWSAccessKey  = regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`)
	secretSlackToken    = regexp.MustCompile(`\bxox[baprs]-[0-9A-Za-z-]{10,}\b`)
	secretTelegramToken = regexp.MustCompile(`\d{5,12}:[A-Za-z0-9_-]{35,}\b`)

	secretAuthBearer = regexp.MustCompile(
		`(?i)(["']?authorization["']?\s*:\s*["']?bearer\s+)([^\s"'` + "`" + `,;]{12,})(["']?)`,
	)
	secretBareBearer = regexp.MustCompile(
		`(?i)(\bbearer\s+)([^\s"'` + "`" + `,;]{12,})(["']?)`,
	)
	secretGenericKV = regexp.MustCompile(
		`(?i)((?:api[_-]?key|secret[_-]?access[_-]?key|secret[_-]?key|access[_-]?token|auth[_-]?token|` +
			`private[_-]?key|password|passwd|client[_-]?secret)\s*[:=]\s*["']?)` +
			`([^\s"'` + "`" + `,;]{8,})(["']?)`,
	)
)

type guardedSecretPattern struct {
	pattern *regexp.Regexp
	mayHave func(string) bool
}

func directSecretPatterns() []guardedSecretPattern {
	return []guardedSecretPattern{
		{secretPEMPrivateKey, func(s string) bool { return strings.Contains(s, "-----BEGIN ") }},
		{secretAnthropicKey, func(s string) bool { return strings.Contains(s, "sk-ant-") }},
		{secretSKKey, func(s string) bool { return strings.Contains(s, "sk-") }},
		{secretGitHubClassic, func(s string) bool { return strings.Contains(s, "gh") }},
		{secretGitHubFine, func(s string) bool { return strings.Contains(s, "github_pat_") }},
		{secretGoogleAPIKey, func(s string) bool { return strings.Contains(s, "AIza") }},
		{secretAWSAccessKey, func(s string) bool {
			return strings.Contains(s, "AKIA") || strings.Contains(s, "ASIA")
		}},
		{secretSlackToken, func(s string) bool { return strings.Contains(s, "xox") }},
		{secretTelegramToken, func(s string) bool { return strings.Contains(s, ":") }},
	}
}

func prefixSecretPatterns() []guardedSecretPattern {
	return []guardedSecretPattern{
		{secretAuthBearer, func(s string) bool { return strings.Contains(s, ":") }},
		{secretBareBearer, func(s string) bool { return strings.Contains(strings.ToLower(s), "earer") }},
		{secretGenericKV, func(s string) bool { return strings.ContainsAny(s, ":=") }},
	}
}

// RedactSecrets strips common API keys, tokens, PEM private keys, and credential assignments
// from text, returning the sanitized text and the number of redacted secret occurrences.
func RedactSecrets(text string) (redacted string, count int) {
	if text == "" {
		return "", 0
	}
	redacted = text
	for _, entry := range directSecretPatterns() {
		if !entry.mayHave(redacted) {
			continue
		}
		var n int
		redacted, n = replaceDirectSecrets(redacted, entry.pattern)
		count += n
	}
	for _, entry := range prefixSecretPatterns() {
		if !entry.mayHave(redacted) {
			continue
		}
		var n int
		redacted, n = replacePrefixSecrets(redacted, entry.pattern)
		count += n
	}
	return redacted, count
}

func replaceDirectSecrets(text string, pattern *regexp.Regexp) (redacted string, count int) {
	redacted = pattern.ReplaceAllStringFunc(text, func(match string) string {
		if match == RedactedSecretPlaceholder {
			return match
		}
		count++
		return RedactedSecretPlaceholder
	})
	return redacted, count
}

func replacePrefixSecrets(text string, pattern *regexp.Regexp) (redacted string, count int) {
	matches := pattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}
	var b strings.Builder
	last := 0
	for _, idx := range matches {
		if len(idx) < secretCaptureGroupCount*2 {
			continue
		}
		b.WriteString(text[last:idx[0]])
		prefix := text[idx[secretPrefixGroup*2]:idx[secretPrefixGroup*2+1]]
		value := text[idx[secretValueGroup*2]:idx[secretValueGroup*2+1]]
		suffix := text[idx[secretSuffixGroup*2]:idx[secretSuffixGroup*2+1]]
		if value == RedactedSecretPlaceholder || strings.Contains(value, RedactedSecretPlaceholder) {
			b.WriteString(text[idx[0]:idx[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString(RedactedSecretPlaceholder)
			b.WriteString(suffix)
			count++
		}
		last = idx[1]
	}
	b.WriteString(text[last:])
	return b.String(), count
}
