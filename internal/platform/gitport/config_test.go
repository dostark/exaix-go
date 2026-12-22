package gitport

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

func configTestPort(t *testing.T, output []byte) *Port {
	t.Helper()
	runner := &fakeGitRunner{
		run: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			if containsCommand(req.Args, "config") {
				return l1.RawProcessOutput{ExitCode: 0, Stdout: string(output)}, nil
			}
			return l1.RawProcessOutput{ExitCode: 1}, nil
		},
	}
	port, err := NewPort("/repo/.git", nil)
	if err == nil || port != nil {
		t.Fatalf("NewPort(nil runner) = %v, %v, want refusal", port, err)
	}
	return &Port{gitDir: "/repo/.git", runner: runner}
}

func containsCommand(args []string, command string) bool {
	return slices.Contains(args, command)
}

func TestUnsafePortalGitConfigRefused(t *testing.T) {
	t.Parallel()

	unsafeEntries := []string{
		"filter.evil.clean\ntrue",
		"core.fsmonitor\ntrue",
		"core.hooksPath\n/tmp/hooks",
		"include.path\n../outside",
		"includeIf.gitdir:/tmp/.path\n/tmp/other",
		"extensions.partialClone\norigin",
		"remote.origin.promisor",
		"remote.origin.promisor\ntrue",
		"remote.origin.promisor\nYES",
		"remote.origin.promisor\nOn",
		"remote.origin.promisor\n1",
		"remote.origin.promisor\nmaybe",
		"extensions.objectFormat\nsha512",
		"extensions.objectFormat",
	}
	for _, entry := range unsafeEntries {
		t.Run(entry, func(t *testing.T) {
			t.Parallel()
			port := configTestPort(t, configOutput(entry))
			err := port.CheckConfig(context.Background())
			if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
				t.Fatalf("CheckConfig(%q) = %v, want %v", entry, err, l0.ErrPortalGitConfigUnsafe)
			}
			if err.Error() != "portal_git_config_unsafe" {
				t.Fatalf("CheckConfig(%q) error text = %q, want portal_git_config_unsafe", entry, err.Error())
			}
		})
	}

	accepted := [][]string{
		{"extensions.objectFormat\nsha1"},
		{"extensions.objectFormat\nsha256"},
		{"remote.origin.promisor\nfalse", "extensions.objectFormat\nsha1"},
		{"remote.origin.promisor\nno", "extensions.objectFormat\nsha256"},
		{"remote.origin.promisor\noff"},
		{"remote.origin.promisor\n0"},
		{"remote.origin.promisor\n"},
		{"user.name\ntester"},
	}
	for _, entries := range accepted {
		t.Run("accepted_"+entries[0], func(t *testing.T) {
			t.Parallel()
			port := configTestPort(t, configOutput(entries...))
			if err := port.CheckConfig(context.Background()); err != nil {
				t.Fatalf("CheckConfig(%v) = %v, want nil", entries, err)
			}
		})
	}

	t.Run("malformed output refuses config unsafe", func(t *testing.T) {
		t.Parallel()
		port := configTestPort(t, []byte("bad key\nvalue\x00"))
		err := port.CheckConfig(context.Background())
		if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
			t.Fatalf("CheckConfig(malformed) = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
		}
	})
}
