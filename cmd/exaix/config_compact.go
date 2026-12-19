package main

import (
	"context"
	"io"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/configstore"
)

const (
	configCompactWord     = "compact"
	configRecoverArg      = "--recover"
	configCompactSyntax   = "exactl config compact [--recover] [--config <path>] [-o <text|json>]"
	configCompactID       = "config"
	configMutationCompact = "compact"
	configStatusCompacted = "compacted"
)

type configCompactOptions struct {
	startup string
	output  string
	recover bool
}

type configCompactOutput struct {
	ID      string `json:"id"`
	Action  string `json:"action"`
	Status  string `json:"status"`
	Removed int    `json:"removed"`
}

func runConfigCompact(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigCompact(args)
	if !valid {
		return writeLine(stderr, "usage: "+configCompactSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadConfigQueryStartup(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	removed, err := executeConfigCompact(ctx, root, opts.recover)
	if err != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(err)), exitFailure)
	}
	if opts.recover {
		if reloadErr := applyConfigOverride(ctx, startup, root); reloadErr != nil {
			return writeLine(stderr, configReloadPrefix+reloadErr.Error(), exitFailure)
		}
	}
	if opts.output != configJSON {
		return exitOK
	}
	return writeConfigJSON(out, configCompactOutput{
		ID: configCompactID, Action: configMutationCompact, Status: configStatusCompacted, Removed: removed,
	})
}

func executeConfigCompact(ctx context.Context, root string, recoverMode bool) (int, error) {
	if recoverMode {
		return configstore.RecoverConfig(ctx, root, leaf.ActorTypeUser)
	}
	writer, err := configstore.OpenWrite(ctx, root)
	if err != nil {
		return 0, err
	}
	defer func() { _ = writer.Close() }()
	return writer.Compact(ctx, leaf.ActorTypeUser)
}

func parseConfigCompact(args []string) (configCompactOptions, bool) {
	var opts configCompactOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == configRecoverArg {
			if opts.recover {
				return opts, false
			}
			opts.recover = true
			continue
		}
		if !strings.HasPrefix(arg, "-") || arg == "" {
			return opts, false
		}
		option, value, remaining := takeConfigOption(arg, args)
		args = remaining
		if !opts.set(option, value) {
			return opts, false
		}
	}
	return opts, true
}

func (opts *configCompactOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		if value == configText || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	}
	return false
}
