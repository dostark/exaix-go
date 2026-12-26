package gitport

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

func configTestPort(t *testing.T, output []byte) *Port {
	t.Helper()
	return configTestPortWithResult(t, 0, output, nil)
}

func configTestPortWithResult(
	t *testing.T, exitCode int, output []byte, runErr error,
) *Port {
	t.Helper()
	runner := &fakeGitRunner{
		runStream: func(_ context.Context, req hostexec.StreamRequest) (l1.RawProcessOutput, error) {
			if !containsCommand(req.Args, "config") {
				return l1.RawProcessOutput{ExitCode: 1}, nil
			}
			if runErr != nil {
				return l1.RawProcessOutput{}, runErr
			}
			if req.OnStdout != nil && len(output) > 0 {
				if err := req.OnStdout(output); err != nil {
					return l1.RawProcessOutput{ExitCode: -1}, err
				}
			}
			return l1.RawProcessOutput{ExitCode: exitCode}, nil
		},
	}
	port, err := NewPort("/repo/.git", nil)
	if err == nil || port != nil {
		t.Fatalf("NewPort(nil runner) = %v, %v, want refusal", port, err)
	}
	return &Port{gitDir: "/repo/.git", runner: runner}
}

func boundaryConfigOutput(t *testing.T, hidden string) []byte {
	t.Helper()
	const target = 1 << 20
	const header = "user.name\n"
	padding := strings.Repeat("a", target-len(header)-1)
	prefix := make([]byte, 0, target)
	prefix = append(prefix, header...)
	prefix = append(prefix, padding...)
	prefix = append(prefix, 0)
	if len(prefix) != target {
		t.Fatalf("boundary config prefix length = %d, want %d", len(prefix), target)
	}
	return append(prefix, []byte(hidden)...)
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

	t.Run("non-zero config exit refuses config unsafe", checkConfigNonZeroExit)
	t.Run("oversized boundary aligned config hides unsafe key", checkConfigOversizedBoundary)
	t.Run("oversized truncated config refuses config unsafe", checkConfigOversizedTruncated)
	t.Run("config at exact output cap accepts", checkConfigExactCap)
	t.Run("stream output limit refuses config unsafe", checkConfigStreamOutputLimit)
	t.Run("real malformed config refuses config unsafe", checkConfigMalformedRepo)
}

// TestObjectFormatRefusesUnsafeConfig requires the refusal before any process other than the config read.
func TestObjectFormatRefusesUnsafeConfig(t *testing.T) {
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	runner := &countingGitRunner{runner: hostGitRunner(t)}
	port := realPort(t, repo)
	port.runner = runner
	if format, err := port.ObjectFormat(t.Context()); err != nil || format != l0.GitObjectFormatSHA1 {
		t.Fatalf("ObjectFormat(safe) = %q, %v, want sha1", format, err)
	}
	gitIn(t, repo, nil, "config", "core.fsmonitor", "false")
	runner.commands = nil
	format, err := port.ObjectFormat(t.Context())
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) || format != "" {
		t.Fatalf("ObjectFormat(unsafe) = %q, %v, want %v", format, err, l0.ErrPortalGitConfigUnsafe)
	}
	if !slices.Equal(runner.commands, []string{gitConfigCommand}) {
		t.Fatalf("commands = %v, want only the config read", runner.commands)
	}
}

func checkConfigNonZeroExit(t *testing.T) {
	t.Helper()
	t.Parallel()
	port := configTestPortWithResult(t, 128, configOutput("user.name\nok"), nil)
	err := port.CheckConfig(context.Background())
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
		t.Fatalf("CheckConfig(exit 128) = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
	}
}

func checkConfigOversizedBoundary(t *testing.T) {
	t.Helper()
	t.Parallel()
	output := boundaryConfigOutput(t, "include.path\n../outside\x00")
	if len(output) <= 1<<20 {
		t.Fatalf("output length = %d, want over 1 MiB", len(output))
	}
	port := configTestPort(t, output)
	err := port.CheckConfig(context.Background())
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
		t.Fatalf("CheckConfig(oversized boundary) = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
	}
}

func checkConfigOversizedTruncated(t *testing.T) {
	t.Helper()
	t.Parallel()
	output := boundaryConfigOutput(t, "include.path")
	port := configTestPort(t, output)
	err := port.CheckConfig(context.Background())
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
		t.Fatalf("CheckConfig(truncated) = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
	}
}

func checkConfigExactCap(t *testing.T) {
	t.Helper()
	t.Parallel()
	port := configTestPort(t, boundaryConfigOutput(t, ""))
	if err := port.CheckConfig(context.Background()); err != nil {
		t.Fatalf("CheckConfig(exact cap) = %v, want nil", err)
	}
}

func checkConfigStreamOutputLimit(t *testing.T) {
	t.Helper()
	t.Parallel()
	port := configTestPortWithResult(t, 0, nil, hostexec.ErrStreamOutputLimit)
	err := port.CheckConfig(context.Background())
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
		t.Fatalf("CheckConfig(output limit) = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
	}
}

func checkConfigMalformedRepo(t *testing.T) {
	t.Helper()
	t.Parallel()
	repo := newRealRepo(t, l0.GitObjectFormatSHA1)
	writeRepoFile(t, repo, ".git/config", "[core\nbroken", 0o600)
	port := realPort(t, repo)
	err := port.CheckConfig(context.Background())
	if !errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
		t.Fatalf("CheckConfig(malformed repo) = %v, want %v", err, l0.ErrPortalGitConfigUnsafe)
	}
}
