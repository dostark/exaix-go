package l0

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestGitConfigRefusalList(t *testing.T) {
	t.Parallel()
	refused := []GitConfigEntry{
		{Key: "filter.evil.clean", Value: "sh -c echo", HasValue: true},
		{Key: "Filter.Evil.Smudge", Value: "cat", HasValue: true},
		{Key: "core.fsmonitor", Value: "true", HasValue: true},
		{Key: "core.hooksPath", Value: "/tmp/hooks", HasValue: true},
		{Key: "include.path", Value: "../other", HasValue: true},
		{Key: "includeIf.gitdir:/x/.path", Value: "y", HasValue: true},
		{Key: "extensions.partialClone", HasValue: false},
		{Key: "extensions.partialClone", Value: "false", HasValue: true},
		{Key: "remote.origin.promisor", HasValue: false},
		{Key: "remote.origin.promisor", Value: "true", HasValue: true},
		{Key: "remote.origin.promisor", Value: "yes", HasValue: true},
		{Key: "remote.origin.promisor", Value: "ON", HasValue: true},
		{Key: "remote.origin.promisor", Value: "1", HasValue: true},
		{Key: "remote.origin.promisor", Value: "maybe", HasValue: true},
		{Key: "extensions.objectFormat", Value: "sha512", HasValue: true},
		{Key: "extensions.objectFormat", Value: "", HasValue: true},
		{Key: "extensions.objectFormat", HasValue: false},
		{Key: "extensions.objectFormat", Value: "sha1", HasValue: false},
	}
	for _, entry := range refused {
		err := GitConfigRefusal([]GitConfigEntry{entry})
		if !errors.Is(err, ErrPortalGitConfigUnsafe) || err == nil ||
			err.Error() != "portal_git_config_unsafe" {
			t.Errorf("GitConfigRefusal(%+v) = %v, want portal_git_config_unsafe", entry, err)
		}
	}
	accepted := []GitConfigEntry{
		{Key: "extensions.objectFormat", Value: "sha1", HasValue: true},
		{Key: "extensions.objectFormat", Value: "sha256", HasValue: true},
		{Key: "remote.origin.promisor", Value: "false", HasValue: true},
		{Key: "remote.origin.promisor", Value: "no", HasValue: true},
		{Key: "remote.origin.promisor", Value: "off", HasValue: true},
		{Key: "remote.origin.promisor", Value: "0", HasValue: true},
		{Key: "remote.origin.promisor", Value: "False", HasValue: true},
		{Key: "remote.origin.promisor", Value: "", HasValue: true},
		{Key: "user.name", Value: "Exaix", HasValue: true},
		{Key: "core.autocrlf", Value: "false", HasValue: true},
	}
	if err := GitConfigRefusal(accepted); err != nil {
		t.Errorf("GitConfigRefusal(accepted) = %v, want nil", err)
	}
}

func TestParseGitConfigListNull(t *testing.T) {
	t.Parallel()
	entries, err := ParseGitConfigListNull(nil)
	if err != nil || len(entries) != 0 {
		t.Fatalf("empty input = %+v, %v", entries, err)
	}
	entries, err = ParseGitConfigListNull([]byte(
		"user.name\nAlice\x00core.bare\x00section.key\nline1\nline2\x00remote.origin.promisor\nfalse\x00",
	))
	if err != nil {
		t.Fatalf("parse records: %v", err)
	}
	want := []GitConfigEntry{
		{Key: "user.name", Value: "Alice", HasValue: true},
		{Key: "core.bare", HasValue: false},
		{Key: "section.key", Value: "line1\nline2", HasValue: true},
		{Key: "remote.origin.promisor", Value: "false", HasValue: true},
	}
	if !slices.Equal(entries, want) {
		t.Errorf("entries = %+v, want %+v", entries, want)
	}
	for _, data := range []string{"user.name\nAlice", "\x00", "user.name\nAlice\x00\x00", "\nvalue\x00"} {
		if _, err := ParseGitConfigListNull([]byte(data)); err == nil {
			t.Errorf("ParseGitConfigListNull(%q) accepted malformed data", data)
		}
	}
}

func TestParseGitConfigListNullRejectsMalformedKeys(t *testing.T) {
	t.Parallel()
	malformed := []string{
		"key\nv\x00",
		"\nvalue\x00",
		".name\nv\x00",
		"section.\nv\x00",
		"section..name\nv\x00",
		"section .name\nv\x00",
		"section.na me\nv\x00",
		"section.name/\nv\x00",
		"section.name\x01\nv\x00",
		"section.\xff\nv\x00",
		"9section.name\nv\x00",
		"section.9name\nv\x00",
		"section.sub\x01sec.name\nv\x00",
		"section.sub\u0085sec.name\nv\x00",
		"section.sub\u202esec.name\nv\x00",
		"section.sub\u2028sec.name\nv\x00",
		"section.sub\u2029sec.name\nv\x00",
	}
	for _, data := range malformed {
		if _, err := ParseGitConfigListNull([]byte(data)); err == nil {
			t.Errorf("ParseGitConfigListNull(%q) accepted a malformed key", data)
		}
	}
}

func TestParseGitConfigListNullBounds(t *testing.T) {
	t.Parallel()
	records := strings.Repeat("a.b\x00", 4096)
	entries, err := ParseGitConfigListNull([]byte(records))
	if err != nil || len(entries) != 4096 {
		t.Fatalf("4096 records = %d entries, %v", len(entries), err)
	}
	overRecords := strings.Repeat("a.b\x00", 4097)
	if _, parseErr := ParseGitConfigListNull([]byte(overRecords)); parseErr == nil {
		t.Error("ParseGitConfigListNull accepted 4097 records")
	}
	exactValue := strings.Repeat("v", (1<<20)-len("a.b\n")-1)
	exact := []byte("a.b\n" + exactValue + "\x00")
	if len(exact) != 1<<20 {
		t.Fatalf("exact input length = %d, want %d", len(exact), 1<<20)
	}
	entries, err = ParseGitConfigListNull(exact)
	if err != nil || len(entries) != 1 || entries[0].Value != exactValue {
		t.Fatalf("1 MiB input = %d entries, %v", len(entries), err)
	}
	overValue := strings.Repeat("v", (1<<20)-len("a.b\n"))
	over := []byte("a.b\n" + overValue + "\x00")
	if len(over) != (1<<20)+1 {
		t.Fatalf("over input length = %d, want %d", len(over), (1<<20)+1)
	}
	if _, err := ParseGitConfigListNull(over); err == nil {
		t.Error("ParseGitConfigListNull accepted input over 1 MiB")
	}
}
