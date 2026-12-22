package gitport

import (
	"context"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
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
func (p *Port) CheckConfig(ctx context.Context) error {
	raw, err := p.run(ctx, configListArgs(p.gitDir))
	if err != nil {
		return err
	}
	if raw.ExitCode != 0 {
		return errGitOperation
	}
	entries, err := l0.ParseGitConfigListNull([]byte(raw.Stdout))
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
