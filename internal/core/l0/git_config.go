package l0

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	gitConfigListBytesCap  = 1 << 20
	gitConfigListRecordCap = 4096

	gitConfigValueTrue  = "true"
	gitConfigValueYes   = "yes"
	gitConfigValueOn    = "on"
	gitConfigValueOne   = "1"
	gitConfigValueFalse = "false"
	gitConfigValueNo    = "no"
	gitConfigValueOff   = "off"
	gitConfigValueZero  = "0"
)

// ErrPortalGitConfigUnsafe reports a repository configuration that can execute
// code, fetch lazily or change object identity.
var ErrPortalGitConfigUnsafe = errors.New("portal_git_config_unsafe")

// GitConfigEntry is one record of `git config --list --null`.
type GitConfigEntry struct {
	Key      string
	Value    string
	HasValue bool
}

// ParseGitConfigListNull parses NUL-delimited `git config --list --null`
// output. The first newline separates the key from the value. A record with no
// newline is a valueless key. One empty trailing record is allowed.
func ParseGitConfigListNull(data []byte) ([]GitConfigEntry, error) {
	if len(data) > gitConfigListBytesCap {
		return nil, fmt.Errorf("git config output exceeds %d bytes", gitConfigListBytesCap)
	}
	if len(data) == 0 {
		return nil, nil
	}
	records := strings.Split(string(data), "\x00")
	if records[len(records)-1] != "" {
		return nil, errors.New("git config output is not NUL terminated")
	}
	records = records[:len(records)-1]
	if len(records) > gitConfigListRecordCap {
		return nil, fmt.Errorf("git config output has %d records, over %d",
			len(records), gitConfigListRecordCap)
	}
	entries := make([]GitConfigEntry, 0, len(records))
	for _, record := range records {
		if record == "" {
			return nil, errors.New("git config output has an empty record")
		}
		key, value, hasValue := strings.Cut(record, "\n")
		if !validGitConfigKey(key) {
			return nil, errors.New("git config output has a malformed key")
		}
		entries = append(entries, GitConfigEntry{Key: key, Value: value, HasValue: hasValue})
	}
	return entries, nil
}

func validGitConfigKey(key string) bool {
	if key == "" || !utf8.ValidString(key) {
		return false
	}
	first := strings.IndexByte(key, '.')
	last := strings.LastIndexByte(key, '.')
	if first <= 0 || last == len(key)-1 {
		return false
	}
	if !validGitConfigName(key[:first]) || !validGitConfigName(key[last+1:]) {
		return false
	}
	if first != last {
		subsection := key[first+1 : last]
		if subsection == "" {
			return false
		}
		for _, r := range subsection {
			if isForbiddenUnicodeRune(r) {
				return false
			}
		}
	}
	return true
}

func validGitConfigName(name string) bool {
	if !isASCIILetter(name[0]) {
		return false
	}
	for i := range len(name) {
		c := name[i]
		if isASCIILetter(c) || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return false
	}
	return true
}

func isASCIILetter(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// GitConfigRefusal reports an unsafe repository configuration. It accepts
// sha1 and sha256 object formats and false or empty promisor values.
func GitConfigRefusal(entries []GitConfigEntry) error {
	if slices.ContainsFunc(entries, unsafeGitConfig) {
		return ErrPortalGitConfigUnsafe
	}
	return nil
}

func unsafeGitConfig(entry GitConfigEntry) bool {
	key := strings.ToLower(entry.Key)
	switch {
	case strings.HasPrefix(key, "filter."):
		return true
	case key == "core.fsmonitor", key == "core.hookspath":
		return true
	case strings.HasPrefix(key, "include."), strings.HasPrefix(key, "includeif."):
		return true
	case key == "extensions.partialclone":
		return true
	case strings.HasPrefix(key, "remote.") && strings.HasSuffix(key, ".promisor"):
		return promisorUnsafe(entry)
	case key == "extensions.objectformat":
		if !entry.HasValue {
			return true
		}
		return entry.Value != string(GitObjectFormatSHA1) && entry.Value != string(GitObjectFormatSHA256)
	default:
		return false
	}
}

func promisorUnsafe(entry GitConfigEntry) bool {
	if !entry.HasValue {
		return true
	}
	switch strings.ToLower(entry.Value) {
	case gitConfigValueTrue, gitConfigValueYes, gitConfigValueOn, gitConfigValueOne:
		return true
	case gitConfigValueFalse, gitConfigValueNo, gitConfigValueOff, gitConfigValueZero, "":
		return false
	default:
		return true
	}
}
