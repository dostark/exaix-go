package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/configstore"
)

const (
	configWord             = "config"
	configGetWord          = "get"
	configGetSyntax        = "exactl config get <key> [--config <path>] [-o <text|json>]"
	configErrorPrefix      = "config error: "
	configStoreErrorPrefix = "config store error: "
	configValueErrorPrefix = "config value error: "
	configPathFlag         = "--config"
	configOutputShort      = "-o"
	configOutputLong       = "--output"
	configText             = "text"
	configJSON             = "json"
	configKeyNotFound      = "config key not found"
	exitConfigKeyNotFound  = 3
)

type configQueryOptions struct {
	key     string
	startup string
	output  string
	limit   int
}

type configGetOutput struct {
	Path    string  `json:"path"`
	Value   any     `json:"value"`
	Profile *string `json:"profile"`
}

func configQueryWords(verb string) []string { return []string{configWord, verb} }

func isConfigQuery(args []string, verb string) bool {
	words := configQueryWords(verb)
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func runConfigGet(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigQuery(args, configGetWord)
	if !valid {
		return writeLine(stderr, "usage: "+configGetSyntax, exitUsage)
	}
	registry, status := checkConfigKey(opts.key, stderr)
	if status != exitOK {
		return status
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	return executeConfigGet(ctx, opts, registry, latestConfigSources, out, stderr)
}

func checkConfigKey(key string, stderr io.Writer) (registry *l1.ConfigRegistry, status int) {
	registry = l1.NewAdminConfigRegistry()
	if _, found := registry.Definition(key); !found {
		return nil, writeLine(stderr, configKeyNotFound, exitConfigKeyNotFound)
	}
	return registry, exitOK
}

type configLatest func(context.Context, string, string) (l1.ConfigSources, error)

func executeConfigGet(
	ctx context.Context, opts configQueryOptions, registry *l1.ConfigRegistry, latest configLatest,
	out, stderr io.Writer,
) int {
	root, err := loadConfigQueryRoot(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	sources, err := latest(ctx, root, opts.key)
	if err != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(err)), exitFailure)
	}
	value, err := registry.Resolve(opts.key, sources)
	if err != nil {
		category := "unknown"
		if invalid, ok := errors.AsType[*l1.ConfigValueError](err); ok {
			category = invalid.Category
		}
		return writeLine(stderr, configValueErrorPrefix+category, exitFailure)
	}
	return writeConfigGet(out, opts, value)
}

func latestConfigSources(ctx context.Context, root, key string) (l1.ConfigSources, error) {
	var sources l1.ConfigSources
	store, err := configstore.OpenRead(ctx, root)
	if err != nil {
		if configstore.KindOf(err) == configstore.NotFound {
			return sources, nil
		}
		return sources, err
	}
	defer func() { _ = store.Close() }()
	row, found, err := store.Latest(ctx, key)
	if err != nil {
		return sources, err
	}
	if found && row.Value != nil {
		sources.Overrides = []l1.ConfigOverride{{Key: key, Value: row.Value}}
	}
	return sources, nil
}

func loadConfigQueryRoot(ctx context.Context, explicit string) (string, error) {
	_, root, err := loadConfigQueryStartup(ctx, explicit)
	return root, err
}

func loadConfigQueryStartup(ctx context.Context, explicit string) (l1.StartupConfig, string, error) {
	if err := ctx.Err(); err != nil {
		return l1.StartupConfig{}, "", err
	}
	dir, err := os.Getwd()
	if err != nil {
		return l1.StartupConfig{}, "", err
	}
	selection := l1.StartupConfigSelection{
		ExplicitPath: explicit, StartupDir: dir, Environment: platform.SnapshotBootEnvironment(l1.EnvConfigPath),
	}
	path, source := selection.Select()
	dir = filepath.Dir(path)
	reader, err := platform.OpenConfigFileSource(dir)
	if err != nil {
		return l1.StartupConfig{}, "", err
	}
	defer func() { _ = reader.Close() }()
	startup, err := l1.ActivateStartupConfig(
		ctx, reader, filepath.Base(path), source, rand.Text(), l1.SlogConfigLifecycle{},
	)
	if err != nil {
		return l1.StartupConfig{}, "", err
	}
	root, err := platform.ResolveWorkspaceRoot(dir, startup.Config.System.Root)
	if err != nil {
		return l1.StartupConfig{}, "", err
	}
	return startup, root, nil
}

func configQueryCategory(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return l1.ConfigFailureCategory(ctx.Err())
	case errors.Is(err, platform.ErrWorkspaceRootMissing), errors.Is(err, platform.ErrWorkspaceRootInvalid):
		return err.Error()
	}
	if _, ok := errors.AsType[*configstore.Error](err); ok {
		return string(configstore.KindOf(err))
	}
	return l1.ConfigFailureCategory(err)
}

func parseConfigQuery(args []string, verb string) (configQueryOptions, bool) {
	var opts configQueryOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			if arg == "" || opts.key != "" {
				return opts, false
			}
			opts.key = arg
			continue
		}
		var option, value string
		option, value, args = takeConfigOption(arg, args)
		if !opts.set(verb, option, value) {
			return opts, false
		}
	}
	return opts, opts.key != ""
}

func takeConfigOption(arg string, args []string) (option, value string, remaining []string) {
	if name, value, assigned := strings.Cut(arg, "="); assigned {
		return name, value, args
	}
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return arg, "", args
	}
	return arg, args[0], args[1:]
}

func (opts *configQueryOptions) set(verb, option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		nativeOutput := configText
		if verb == configHistoryWord {
			nativeOutput = configTable
		}
		if value == nativeOutput || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	case listLimitShort, listLimitLong:
		return verb == configHistoryWord && opts.setHistoryLimit(value)
	}
	return false
}

func (opts *configQueryOptions) setHistoryLimit(value string) bool {
	limit, err := strconv.Atoi(value)
	if opts.limit != 0 || err != nil || limit < 1 || limit > configstore.MaxHistoryLimit {
		return false
	}
	opts.limit = limit
	return true
}

func writeConfigGet(out io.Writer, opts configQueryOptions, value l1.ConfigValue) int {
	if opts.output != configJSON {
		return writeLine(out, value.Display(), exitOK)
	}
	return writeConfigJSON(out, configGetOutput{Path: opts.key, Value: value.JSONValue()})
}

func writeConfigJSON(out io.Writer, value any) int {
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", listIndent)
	if err := encoder.Encode(value); err != nil {
		return exitFailure
	}
	return exitOK
}
