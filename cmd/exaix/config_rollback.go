package main

import (
	"context"
	"io"
	"strconv"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/configstore"
)

const (
	configRollbackWord   = "rollback"
	configRollbackSyntax = "exactl config rollback <path> <id> [--config <path>] " +
		"[--expected-head <id>] [--dry-run] [-o <text|json>]"
	configRolledBackAction = "config.rolled_back"
	configMutationRollback = "rollback"
	configStatusRolledBack = "rolled_back"
)

type configRollbackOutput struct {
	ID            string  `json:"id"`
	Action        string  `json:"action"`
	Status        string  `json:"status"`
	ToID          int64   `json:"toId"`
	RestoredValue *string `json:"restoredValue"`
}

type configRolledBackPayload struct {
	Key       string `json:"key"`
	ToID      int64  `json:"to_id"`
	Source    string `json:"source"`
	SwapClass string `json:"swap_class"`
}

func runConfigRollback(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigWrite(args, configRollbackWord)
	if !valid {
		return writeLine(stderr, "usage: "+configRollbackSyntax, exitUsage)
	}
	id, err := strconv.ParseInt(opts.value, 10, 64)
	if err != nil || id < 1 {
		return writeLine(stderr, "usage: "+configRollbackSyntax, exitUsage)
	}
	return executeConfigRollback(opts, id, out, stderr)
}

func executeConfigRollback(opts configWriteOptions, id int64, out, stderr io.Writer) int {
	if _, status := checkConfigKey(opts.key, stderr); status != exitOK {
		return status
	}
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
	row, err := writer.Rollback(ctx, opts.key, id, leaf.ActorTypeUser, writeOpts)
	if err != nil {
		return reportConfigWriteError(err, stderr)
	}
	if !opts.dryRun {
		payload := configRolledBackPayload{
			Key: opts.key, ToID: id, Source: row.Source, SwapClass: row.SwapClass,
		}
		journalErr := appendConfigJournalEvent(
			ctx, startup, root, configRolledBackAction, opts.key, payload,
		)
		if journalErr != nil {
			return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(journalErr)), exitFailure)
		}
		if reloadErr := applyConfigOverride(ctx, startup, root); reloadErr != nil {
			return writeLine(stderr, configReloadPrefix+reloadErr.Error(), exitFailure)
		}
	}
	if opts.output != configJSON {
		return exitOK
	}
	return writeConfigJSON(out, configRollbackOutput{
		ID: opts.key, Action: configMutationRollback, Status: configStatusRolledBack,
		ToID: id, RestoredValue: row.Value,
	})
}
