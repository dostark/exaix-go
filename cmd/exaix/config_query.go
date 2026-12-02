package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	configWord             = "config"
	configGetWord          = "get"
	configGetSyntax        = "exaix exactl config get <key> [--config <path>] [-o <text|json>]"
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
	configRuntimeDirectory = ".exa"
	configDatabaseFile     = "config.db"
)

type configGetOptions struct {
	key     string
	startup string
	output  string
}

type configGetOutput struct {
	Path    string  `json:"path"`
	Value   int     `json:"value"`
	Profile *string `json:"profile"`
}

func configGetWords() []string { return []string{exactlWord, configWord, configGetWord} }

func isConfigGet(args []string) bool {
	words := configGetWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

func runConfigGet(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigGet(args)
	if !valid {
		return writeLine(stderr, "usage: "+configGetSyntax, exitUsage)
	}
	registry := l1.NewConfigRegistry()
	if err := l1.RegisterGuardrailScreenTimeout(registry); err != nil {
		return writeLine(stderr, configErrorPrefix+"unknown", exitFailure)
	}
	if _, found := registry.Definition(opts.key); !found {
		return writeLine(stderr, configKeyNotFound, exitConfigKeyNotFound)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	root, err := loadConfigQueryRoot(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	if category := pendingConfigStore(root); category != "" {
		return writeLine(stderr, configStoreErrorPrefix+category, exitFailure)
	}
	setting, err := l1.ResolveGuardrailSettings(registry, l1.ConfigSources{})
	if err != nil {
		return writeLine(stderr, configValueErrorPrefix+"unknown", exitFailure)
	}
	return writeConfigGet(out, opts, int(setting.ScreenTimeout/time.Millisecond))
}

func loadConfigQueryRoot(ctx context.Context, explicit string) (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	selection := l1.StartupConfigSelection{
		ExplicitPath: explicit, StartupDir: dir, Environment: platform.SnapshotBootEnvironment(l1.EnvConfigPath),
	}
	path, source := selection.Select()
	dir = filepath.Dir(path)
	reader, err := platform.OpenConfigFileSource(dir)
	if err != nil {
		return "", err
	}
	defer func() { _ = reader.Close() }()
	startup, err := l1.ActivateStartupConfig(
		ctx, reader, filepath.Base(path), source, rand.Text(), l1.SlogConfigLifecycle{},
	)
	if err != nil {
		return "", err
	}
	return platform.ResolveWorkspaceRoot(dir, startup.Config.System.Root)
}

func configQueryCategory(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return l1.ConfigFailureCategory(ctx.Err())
	case errors.Is(err, platform.ErrWorkspaceRootMissing), errors.Is(err, platform.ErrWorkspaceRootInvalid):
		return err.Error()
	default:
		return l1.ConfigFailureCategory(err)
	}
}

func pendingConfigStore(root string) string {
	dir := filepath.Join(root, configRuntimeDirectory)
	if category, present := pendingConfigPath(dir, fs.ModeDir); category != "" || !present {
		return category
	}
	category, present := pendingConfigPath(filepath.Join(dir, configDatabaseFile), 0)
	if category != "" || !present {
		return category
	}
	return "not_supported"
}

func pendingConfigPath(path string, kind fs.FileMode) (string, bool) {
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", false
	case err != nil:
		return "open_failed", false
	case info.Mode()&fs.ModeSymlink != 0:
		return "symlink", false
	case info.Mode().Type() != kind:
		return "not_regular", false
	default:
		return "", true
	}
}

func parseConfigGet(args []string) (configGetOptions, bool) {
	var opts configGetOptions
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
		if !opts.set(option, value) {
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

func (opts *configGetOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		if opts.startup == "" && value != "" {
			opts.startup = value
			return true
		}
	case configOutputShort, configOutputLong:
		if opts.output == "" && (value == configText || value == configJSON) {
			opts.output = value
			return true
		}
	}
	return false
}

func writeConfigGet(out io.Writer, opts configGetOptions, millis int) int {
	if opts.output != configJSON {
		return writeLine(out, strconv.Itoa(millis), exitOK)
	}
	encoder := json.NewEncoder(out)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(configGetOutput{Path: opts.key, Value: millis}); err != nil {
		return exitFailure
	}
	return exitOK
}
