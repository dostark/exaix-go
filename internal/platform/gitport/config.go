package gitport

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
)

const (
	injectedHooksKey    = "core.hooksPath"
	injectedHooksValue  = "/dev/null"
	injectedFMonitorKey = "core.fsmonitor"
	injectedFMonitorVal = "false"
	injectedProtocolKey = "protocol.allow"
	injectedProtocolVal = "never"
)

// CheckConfig refuses unsafe repository configuration before any Git operation.
// It reads the configuration through a strict bounded stream, so oversized,
// truncated or malformed configuration cannot be truncated into an accepted prefix.
func (p *Port) CheckConfig(ctx context.Context) error {
	if p == nil || p.runner == nil || p.gitDir == "" {
		return errGitOperation
	}
	var stdout []byte
	streamReq := hostexec.StreamRequest{
		ProcessRequest: p.runArgs(configListArgs(p.gitDir), l1.MaxProcessOutputBytes),
		OnStdout: func(chunk []byte) error {
			if len(stdout)+len(chunk) > l1.MaxProcessOutputBytes {
				return l0.ErrPortalGitConfigUnsafe
			}
			stdout = append(stdout, chunk...)
			return nil
		},
	}
	raw, err := p.runner.RunStream(ctx, streamReq)
	if err != nil {
		if errorsIsContext(err) {
			return err
		}
		if errors.Is(err, hostexec.ErrStreamOutputLimit) ||
			errors.Is(err, l0.ErrPortalGitConfigUnsafe) {
			return l0.ErrPortalGitConfigUnsafe
		}
		return errGitOperation
	}
	if raw.ExitCode != 0 {
		return l0.ErrPortalGitConfigUnsafe
	}
	entries, err := l0.ParseGitConfigListNull(stdout)
	if err != nil {
		return l0.ErrPortalGitConfigUnsafe
	}
	if err := l0.GitConfigRefusal(stripInjectedConfig(entries)); err != nil {
		return l0.ErrPortalGitConfigUnsafe
	}
	return nil
}

// stripInjectedConfig removes one copy of each config entry synthesized by the
// hardened -c flags. A repository entry with the same key stays visible because
// Git lists both the repository and command scopes.
func stripInjectedConfig(entries []l0.GitConfigEntry) []l0.GitConfigEntry {
	out := slices.Clone(entries)
	injected := []struct{ key, value string }{
		{injectedHooksKey, injectedHooksValue},
		{injectedFMonitorKey, injectedFMonitorVal},
		{injectedProtocolKey, injectedProtocolVal},
	}
	for _, item := range injected {
		last := -1
		for index, entry := range out {
			if strings.EqualFold(entry.Key, item.key) && entry.HasValue && entry.Value == item.value {
				last = index
			}
		}
		if last >= 0 {
			out = slices.Delete(out, last, last+1)
		}
	}
	return out
}

func (p *Port) run(ctx context.Context, args []string) (l1.RawProcessOutput, error) {
	if p == nil || p.runner == nil || p.gitDir == "" {
		return l1.RawProcessOutput{}, errGitOperation
	}
	raw, err := p.runner.Run(ctx, p.runArgs(args, l1.MaxProcessOutputBytes))
	if err != nil {
		if errorsIsContext(err) {
			return raw, err
		}
		return raw, errGitOperation
	}
	return raw, nil
}
