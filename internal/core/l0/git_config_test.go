package l0

import (
	"errors"
	"slices"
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
	entries, err = ParseGitConfigListNull([]byte("user.name\nAlice\x00core.bare\x00key\nline1\nline2\x00"))
	if err != nil {
		t.Fatalf("parse records: %v", err)
	}
	want := []GitConfigEntry{
		{Key: "user.name", Value: "Alice", HasValue: true},
		{Key: "core.bare", HasValue: false},
		{Key: "key", Value: "line1\nline2", HasValue: true},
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
