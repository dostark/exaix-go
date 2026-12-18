package main

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/configstore"
)

const (
	configLockWord          = "lock"
	configBlockWord         = "block"
	configAddWord           = "add"
	configRemoveWord        = "remove"
	configListWord          = "list"
	configReasonArg         = "--reason"
	configLockedByCLI       = "cli"
	configLockAddSyntax     = "exactl config lock add <path> [--reason <text>] [--config <path>] [-o <text|json>]"
	configLockRemoveSyntax  = "exactl config lock remove <path> [--config <path>] [-o <text|json>]"
	configLockListSyntax    = "exactl config lock list [--config <path>] [-o <table|json>]"
	configBlockAddSyntax    = "exactl config block add <pattern> [--reason <text>] [--config <path>] [-o <text|json>]"
	configBlockRemoveSyntax = "exactl config block remove <pattern> [--config <path>] [-o <text|json>]"
	configBlockListSyntax   = "exactl config block list [--config <path>] [-o <table|json>]"

	configKeyLockedAction    = "config.key_locked"
	configKeyUnlockedAction  = "config.key_unlocked"
	configBlockChangedAction = "config.block.changed"
	configStatusLocked       = "locked"
	configStatusUnlocked     = "unlocked"
	configStatusBlocked      = "blocked"
	configStatusRemoved      = "removed"
	configLockListHeader     = "Key\tLocked by\tReason"
	configBlockListHeader    = "Pattern\tReason\tCreated"
)

type configRuleOptions struct {
	target  string
	reason  *string
	startup string
	output  string
}

type configListOptions struct {
	startup string
	output  string
}

type configKeyLockPayload struct {
	Key      string  `json:"key"`
	LockedBy string  `json:"locked_by"`
	Reason   *string `json:"reason"`
}

type configKeyUnlockPayload struct {
	Key      string `json:"key"`
	LockedBy string `json:"locked_by"`
}

type configBlockChangedPayload struct {
	Action  string  `json:"action"`
	Pattern string  `json:"pattern"`
	Reason  *string `json:"reason,omitempty"`
}

func runConfigLock(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		return writeConfigRuleUsage(stderr, configLockAddSyntax, configLockRemoveSyntax, configLockListSyntax)
	}
	switch args[0] {
	case configAddWord:
		return runConfigLockAdd(args[1:], out, stderr)
	case configRemoveWord:
		return runConfigLockRemove(args[1:], out, stderr)
	case configListWord:
		return runConfigLockList(args[1:], out, stderr)
	default:
		return writeConfigRuleUsage(stderr, configLockAddSyntax, configLockRemoveSyntax, configLockListSyntax)
	}
}

func runConfigBlock(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		return writeConfigRuleUsage(stderr, configBlockAddSyntax, configBlockRemoveSyntax, configBlockListSyntax)
	}
	switch args[0] {
	case configAddWord:
		return runConfigBlockAdd(args[1:], out, stderr)
	case configRemoveWord:
		return runConfigBlockRemove(args[1:], out, stderr)
	case configListWord:
		return runConfigBlockList(args[1:], out, stderr)
	default:
		return writeConfigRuleUsage(stderr, configBlockAddSyntax, configBlockRemoveSyntax, configBlockListSyntax)
	}
}

func writeConfigRuleUsage(stderr io.Writer, lines ...string) int {
	return writeLine(stderr, "usage: "+strings.Join(lines, "\n       "), exitUsage)
}

func runConfigLockAdd(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigRuleOptions(args, true)
	if !valid {
		return writeLine(stderr, "usage: "+configLockAddSyntax, exitUsage)
	}
	return executeConfigRuleMutation(configAddWord, opts, out, stderr, applyConfigLock)
}

func runConfigLockRemove(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigRuleOptions(args, false)
	if !valid {
		return writeLine(stderr, "usage: "+configLockRemoveSyntax, exitUsage)
	}
	return executeConfigRuleMutation(configRemoveWord, opts, out, stderr, applyConfigLock)
}

func runConfigLockList(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigListOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+configLockListSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	root, err := loadConfigQueryRoot(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	locks, err := readConfigLocks(ctx, root)
	if err != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(err)), exitFailure)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, locks)
	}
	return writeConfigLockTable(out, locks)
}

func runConfigBlockAdd(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigRuleOptions(args, true)
	if !valid {
		return writeLine(stderr, "usage: "+configBlockAddSyntax, exitUsage)
	}
	return executeConfigRuleMutation(configAddWord, opts, out, stderr, applyConfigBlock)
}

func runConfigBlockRemove(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigRuleOptions(args, false)
	if !valid {
		return writeLine(stderr, "usage: "+configBlockRemoveSyntax, exitUsage)
	}
	return executeConfigRuleMutation(configRemoveWord, opts, out, stderr, applyConfigBlock)
}

func runConfigBlockList(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigListOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+configBlockListSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	root, err := loadConfigQueryRoot(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	blocks, err := readConfigBlocks(ctx, root)
	if err != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(err)), exitFailure)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, blocks)
	}
	return writeConfigBlockTable(out, blocks)
}

type configRuleApply func(
	context.Context, *configstore.Writer, l1.StartupConfig, string, string, configRuleOptions,
) (string, error)

func executeConfigRuleMutation(
	action string, opts configRuleOptions, out, stderr io.Writer, apply configRuleApply,
) int {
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
	status, journalErr := apply(ctx, writer, startup, root, action, opts)
	if journalErr != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(journalErr)), exitFailure)
	}
	if opts.output != configJSON {
		return exitOK
	}
	return writeConfigJSON(out, configMutationOutput{ID: opts.target, Action: action, Status: status})
}

func applyConfigLock(
	ctx context.Context, writer *configstore.Writer, startup l1.StartupConfig,
	root, action string, opts configRuleOptions,
) (string, error) {
	if action == configAddWord {
		reason := ""
		if opts.reason != nil {
			reason = *opts.reason
		}
		if err := writer.Lock(ctx, opts.target, reason, leaf.ActorTypeUser); err != nil {
			return "", err
		}
		payload := configKeyLockPayload{
			Key: opts.target, LockedBy: configLockedByCLI, Reason: opts.reason,
		}
		return configStatusLocked, appendConfigJournalEvent(
			ctx, startup, root, configKeyLockedAction, opts.target, payload,
		)
	}
	if err := writer.Unlock(ctx, opts.target, leaf.ActorTypeUser); err != nil {
		return "", err
	}
	payload := configKeyUnlockPayload{Key: opts.target, LockedBy: configLockedByCLI}
	return configStatusUnlocked, appendConfigJournalEvent(
		ctx, startup, root, configKeyUnlockedAction, opts.target, payload,
	)
}

func applyConfigBlock(
	ctx context.Context, writer *configstore.Writer, startup l1.StartupConfig,
	root, action string, opts configRuleOptions,
) (string, error) {
	if action == configAddWord {
		reason := ""
		if opts.reason != nil {
			reason = *opts.reason
		}
		if err := writer.Block(ctx, opts.target, reason, leaf.ActorTypeUser); err != nil {
			return "", err
		}
		payload := configBlockChangedPayload{Action: action, Pattern: opts.target, Reason: opts.reason}
		return configStatusBlocked, appendConfigJournalEvent(
			ctx, startup, root, configBlockChangedAction, opts.target, payload,
		)
	}
	if err := writer.Unblock(ctx, opts.target, leaf.ActorTypeUser); err != nil {
		return "", err
	}
	payload := configBlockChangedPayload{Action: action, Pattern: opts.target}
	return configStatusRemoved, appendConfigJournalEvent(
		ctx, startup, root, configBlockChangedAction, opts.target, payload,
	)
}

func readConfigLocks(ctx context.Context, root string) ([]configstore.LockedKey, error) {
	store, err := configstore.OpenRead(ctx, root)
	if err != nil {
		if configstore.KindOf(err) == configstore.NotFound {
			return []configstore.LockedKey{}, nil
		}
		return nil, err
	}
	defer func() { _ = store.Close() }()
	return store.Locks(ctx)
}

func readConfigBlocks(ctx context.Context, root string) ([]configstore.BlockRule, error) {
	store, err := configstore.OpenRead(ctx, root)
	if err != nil {
		if configstore.KindOf(err) == configstore.NotFound {
			return []configstore.BlockRule{}, nil
		}
		return nil, err
	}
	defer func() { _ = store.Close() }()
	return store.Blocks(ctx)
}

func writeConfigLockTable(out io.Writer, locks []configstore.LockedKey) int {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, configLockListHeader); err != nil {
		return exitFailure
	}
	for _, lock := range locks {
		cells := []string{
			activityCell(&lock.Key, 0), activityCell(&lock.LockedBy, 0), activityCell(lock.Reason, 0),
		}
		if _, err := fmt.Fprintln(table, strings.Join(cells, "\t")); err != nil {
			return exitFailure
		}
	}
	if err := table.Flush(); err != nil {
		return exitFailure
	}
	return exitOK
}

func writeConfigBlockTable(out io.Writer, blocks []configstore.BlockRule) int {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, configBlockListHeader); err != nil {
		return exitFailure
	}
	for _, block := range blocks {
		cells := []string{
			activityCell(&block.Pattern, 0), activityCell(block.Reason, 0), activityCell(&block.CreatedAt, 0),
		}
		if _, err := fmt.Fprintln(table, strings.Join(cells, "\t")); err != nil {
			return exitFailure
		}
	}
	if err := table.Flush(); err != nil {
		return exitFailure
	}
	return exitOK
}

func parseConfigRuleOptions(args []string, allowReason bool) (configRuleOptions, bool) {
	var opts configRuleOptions
	var reasonSet bool
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			if arg == "" || opts.target != "" {
				return opts, false
			}
			opts.target = arg
			continue
		}
		option, value, remaining := takeConfigOption(arg, args)
		args = remaining
		if !opts.set(option, value, allowReason, &reasonSet) {
			return opts, false
		}
	}
	return opts, opts.target != ""
}

func (opts *configRuleOptions) set(option, value string, allowReason bool, reasonSet *bool) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		if value == configText || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	case configReasonArg:
		if !allowReason || *reasonSet {
			return false
		}
		*reasonSet = true
		opts.reason = &value
		return true
	}
	return false
}

func parseConfigListOptions(args []string) (configListOptions, bool) {
	var opts configListOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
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

func (opts *configListOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		if value == configTable || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	}
	return false
}
