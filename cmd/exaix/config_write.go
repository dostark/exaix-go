package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/configstore"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	configSetWord         = "set"
	configUnsetWord       = "unset"
	configExpectedHeadArg = "--expected-head"
	configDryRunArg       = "--dry-run"
	configSetSyntax       = "exactl config set <path> <value> [--config <path>] " +
		"[--expected-head <id>] [--dry-run] [-o <text|json>]"
	configUnsetSyntax = "exactl config unset <path> [--config <path>] " +
		"[--expected-head <id>] [--dry-run] [-o <text|json>]"

	configWritePositionalMax = 2
	configUpdatedAction      = "config.updated"
	configJournalActor       = "system"
	configMutationSet        = "set"
	configMutationUnset      = "unset"
	configReloadPrefix       = "config reload error: "
	configBoolTrue           = "true"
	configBoolFalse          = "false"
)

type configWriteOptions struct {
	key          string
	value        string
	startup      string
	output       string
	expectedHead *int64
	dryRun       bool
}

type configMutationOutput struct {
	ID     string `json:"id"`
	Action string `json:"action"`
	Status string `json:"status"`
}

type configUpdatedPayload struct {
	Key       string `json:"key"`
	Source    string `json:"source"`
	SwapClass string `json:"swap_class"`
	HistoryID int64  `json:"history_id"`
}

func isConfigWrite(args []string, verb string) bool {
	return len(args) >= 2 && args[0] == configWord && args[1] == verb
}

func runConfigSet(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigWrite(args, configSetWord)
	if !valid {
		return writeLine(stderr, "usage: "+configSetSyntax, exitUsage)
	}
	return executeConfigWrite(configSetWord, opts, out, stderr)
}

func runConfigUnset(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigWrite(args, configUnsetWord)
	if !valid {
		return writeLine(stderr, "usage: "+configUnsetSyntax, exitUsage)
	}
	return executeConfigWrite(configUnsetWord, opts, out, stderr)
}

func parseConfigWrite(args []string, verb string) (configWriteOptions, bool) {
	var opts configWriteOptions
	positional := make([]string, 0, configWritePositionalMax)
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == configDryRunArg {
			if opts.dryRun {
				return opts, false
			}
			opts.dryRun = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			option, value, remaining := takeConfigOption(arg, args)
			args = remaining
			if !opts.set(option, value) {
				return opts, false
			}
			continue
		}
		if !configWritePositionalAllowed(arg, len(positional), verb) {
			return opts, false
		}
		positional = append(positional, arg)
	}
	return opts.assignPositional(verb, positional)
}

func configWritePositionalAllowed(arg string, count int, verb string) bool {
	if count == configWritePositionalMax {
		return false
	}
	return arg != "" || (count == 1 && verb == configSetWord)
}

func (opts *configWriteOptions) assignPositional(verb string, positional []string) (configWriteOptions, bool) {
	if len(positional) == 0 {
		return *opts, false
	}
	opts.key = positional[0]
	switch {
	case (verb == configSetWord || verb == configRollbackWord) &&
		len(positional) == configWritePositionalMax:
		opts.value = positional[1]
		return *opts, true
	case verb == configUnsetWord && len(positional) == 1:
		return *opts, true
	default:
		return *opts, false
	}
}

func (opts *configWriteOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		if value == configText || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	case configExpectedHeadArg:
		return opts.setExpectedHead(value)
	}
	return false
}

func (opts *configWriteOptions) setExpectedHead(value string) bool {
	if opts.expectedHead != nil {
		return false
	}
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 0 {
		return false
	}
	opts.expectedHead = &id
	return true
}

func executeConfigWrite(verb string, opts configWriteOptions, out, stderr io.Writer) int {
	if _, status := checkConfigKey(opts.key, stderr); status != exitOK {
		return status
	}
	value := parseConfigValue(verb, opts.value)
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadConfigQueryStartup(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	writer, err := configstore.OpenWrite(ctx, root)
	if err != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(err)), exitFailure)
	}
	defer func() { _ = writer.Close() }()
	writeOpts := configstore.WriteOptions{ExpectedHead: opts.expectedHead, DryRun: opts.dryRun}
	var row configstore.OverrideRow
	if verb == configSetWord {
		row, err = writer.Set(ctx, opts.key, value, leaf.ActorTypeUser, writeOpts)
	} else {
		row, err = writer.Unset(ctx, opts.key, leaf.ActorTypeUser, writeOpts)
	}
	if err != nil {
		return reportConfigWriteError(err, stderr)
	}
	if !opts.dryRun {
		if status := commitConfigWrite(ctx, startup, root, opts.key, row, stderr); status != exitOK {
			return status
		}
	}
	return writeConfigMutation(verb, opts, out)
}

func commitConfigWrite(
	ctx context.Context, startup l1.StartupConfig, root, key string, row configstore.OverrideRow, stderr io.Writer,
) int {
	if journalErr := appendConfigJournal(ctx, startup, root, key, row); journalErr != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(journalErr)), exitFailure)
	}
	if reloadErr := applyConfigOverride(ctx, startup, root); reloadErr != nil {
		return writeLine(stderr, configReloadPrefix+reloadErr.Error(), exitFailure)
	}
	return exitOK
}

func writeConfigMutation(verb string, opts configWriteOptions, out io.Writer) int {
	if opts.output != configJSON {
		return exitOK
	}
	action, status := configMutationSet, configMutationSet
	if verb == configUnsetWord {
		action, status = configMutationUnset, configMutationUnset
	}
	return writeConfigJSON(out, configMutationOutput{ID: opts.key, Action: action, Status: status})
}

var configDecimalNumber = regexp.MustCompile(`^[+-]?(?:\d+\.?\d*|\.\d+)(?:[eE][+-]?\d+)?$`)

// parseConfigValue parses the CLI value text as the kept command does: JSON, JS Number, boolean, else text.
func parseConfigValue(verb, text string) schemas.Value {
	if verb != configSetWord {
		return schemas.Value{Kind: schemas.KindNull}
	}
	if value, err := schemas.DecodeJSON([]byte(text), schemas.DefaultLimits()); err == nil {
		return normalizeConfigValue(value)
	}
	if number, ok := parseJSNumber(text); ok {
		return number
	}
	switch text {
	case configBoolTrue:
		return schemas.Value{Kind: schemas.KindBool, Bool: true}
	case configBoolFalse:
		return schemas.Value{Kind: schemas.KindBool, Bool: false}
	default:
		return schemas.Value{Kind: schemas.KindString, Text: text}
	}
}

func normalizeConfigValue(value schemas.Value) schemas.Value {
	switch value.Kind {
	case schemas.KindInt, schemas.KindFloat:
		number, err := strconv.ParseFloat(value.Number, 64)
		if err != nil {
			return value
		}
		return jsNumberValue(number)
	case schemas.KindList:
		items := make([]schemas.Value, 0, len(value.Items))
		for _, item := range value.Items {
			items = append(items, normalizeConfigValue(item))
		}
		value.Items = items
		return value
	case schemas.KindMap:
		for key, field := range value.Fields {
			value.Fields[key] = normalizeConfigValue(field)
		}
		return value
	default:
		return value
	}
}

func parseJSNumber(text string) (schemas.Value, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return jsNumberValue(0), true
	}
	switch trimmed {
	case "Infinity", "+Infinity":
		return jsNumberValue(math.Inf(1)), true
	case "-Infinity":
		return jsNumberValue(math.Inf(-1)), true
	}
	if strings.HasPrefix(trimmed, "0x") || strings.HasPrefix(trimmed, "0b") || strings.HasPrefix(trimmed, "0o") {
		base := 16
		switch trimmed[1] {
		case 'b':
			base = 2
		case 'o':
			base = 8
		}
		value, err := strconv.ParseUint(trimmed[2:], base, 64)
		if err != nil {
			return schemas.Value{}, false
		}
		return jsNumberValue(float64(value)), true
	}
	if !configDecimalNumber.MatchString(trimmed) {
		return schemas.Value{}, false
	}
	number, err := strconv.ParseFloat(trimmed, 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return schemas.Value{}, false
	}
	if math.IsNaN(number) {
		return schemas.Value{}, false
	}
	return jsNumberValue(number), true
}

func jsNumberValue(number float64) schemas.Value {
	switch {
	case math.IsInf(number, 1):
		return schemas.Value{Kind: schemas.KindFloat, Number: "Infinity"}
	case math.IsInf(number, -1):
		return schemas.Value{Kind: schemas.KindFloat, Number: "-Infinity"}
	case number == 0:
		return schemas.Value{Kind: schemas.KindInt, Number: "0"}
	case math.Trunc(number) == number && math.Abs(number) <= 1<<53:
		return schemas.Value{Kind: schemas.KindInt, Number: strconv.FormatInt(int64(number), 10)}
	default:
		return schemas.Value{Kind: schemas.KindFloat, Number: strconv.FormatFloat(number, 'g', -1, 64)}
	}
}

func reportConfigWriteError(err error, stderr io.Writer) int {
	kind := configstore.KindOf(err)
	switch kind {
	case configstore.UnknownKey, configstore.HistoryNotFound:
		return writeLine(stderr, configKeyNotFound, exitConfigKeyNotFound)
	case configstore.InvalidValue:
		category := "invalid_value"
		if invalid, ok := errors.AsType[*l1.ConfigValueError](err); ok {
			category = invalid.Category
		}
		return writeLine(stderr, configValueErrorPrefix+category, exitFailure)
	default:
		return writeLine(stderr, configStoreErrorPrefix+string(kind), exitFailure)
	}
}

func appendConfigJournal(
	ctx context.Context, startup l1.StartupConfig, root, key string, row configstore.OverrideRow,
) error {
	payload := configUpdatedPayload{
		Key: key, Source: row.Source, SwapClass: row.SwapClass, HistoryID: row.ID,
	}
	return appendConfigJournalEvent(ctx, startup, root, configUpdatedAction, key, payload)
}

func appendConfigJournalEvent(
	ctx context.Context, startup l1.StartupConfig, root, action, targetKey string, event any,
) error {
	segments := strings.Split(filepath.ToSlash(startup.Config.Paths.Runtime), "/")
	if _, _, err := platform.EnsureLocalDir(root, segments...); err != nil {
		return err
	}
	journalPath := filepath.Join(root, filepath.FromSlash(startup.Config.Paths.Runtime), "journal.db")
	//nolint:contextcheck // journalstore.Open opens the handle without a context; the caller owns the timeout.
	store, err := journalstore.Open(journalPath, journalstore.Options{
		JournalMode:   leaf.SqliteJournalWAL,
		BusyTimeoutMs: schemas.DefaultSQLiteBusyTimeoutMs,
		Create:        true,
		Logger:        slog.New(slog.DiscardHandler),
	})
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()
	if schemaErr := store.EnsureSchema(ctx); schemaErr != nil {
		return schemaErr
	}
	id, err := newUUIDv4()
	if err != nil {
		return err
	}
	trace, err := newUUIDv4()
	if err != nil {
		return err
	}
	payload, err := l1.MarshalJournalPayload(event)
	if err != nil {
		return err
	}
	target := targetKey
	_, err = store.AppendInputs(ctx, []l1.JournalInput{{
		ID: id, TraceID: trace, Actor: configJournalActor, ActionType: action,
		Target: &target, Payload: payload, CostUSD: schemas.Absent[float64](), Timestamp: time.Now().UTC(),
	}})
	return err
}

// applyConfigOverride asks a running daemon to reload. An absent daemon leaves the write committed.
func applyConfigOverride(ctx context.Context, startup l1.StartupConfig, root string) error {
	rtDir, err := daemonhost.OpenExistingRuntimeDir(root, startup.Config.Paths.Runtime)
	if errors.Is(err, daemonhost.ErrNotRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if errors.Is(err, daemonhost.ErrNotRunning) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = client.Close() }()
	resp, err := client.ConfigReload(ctx)
	if err != nil {
		return err
	}
	if !resp.OK {
		reason := resp.Reason
		if reason == "" {
			reason = daemonhost.ErrControlUnavailable.Error()
		}
		return errors.New(reason)
	}
	return nil
}
