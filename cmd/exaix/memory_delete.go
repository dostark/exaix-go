package main

import (
	"context"
	"errors"
	"io"

	"github.com/dostark/exaix-go/internal/platform/memorystore"
)

const (
	memoryDeletedAction       = "memory.learning.deleted"
	memoryDefaultDeleteReason = "soft_delete_requested"
)

type memoryDeletedPayload struct {
	ID     string `json:"id"`
	Reason string `json:"reason"`
}

func runMemoryDelete(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryViewOptions(args, memoryCommandSpec{positional: 1, allowReason: true})
	if !valid {
		return writeLine(stderr, "usage: "+memoryDeleteSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	env, status := openMemoryCommand(ctx, opts.startup, stderr)
	if status != exitOK {
		return status
	}
	defer func() { _ = env.store.Close() }()
	store := env.store
	startup := env.startup
	root := env.root
	reason := opts.reason
	if reason == "" {
		reason = memoryDefaultDeleteReason
	}
	if err := store.Delete(ctx, opts.target, reason); err != nil {
		if errors.Is(err, memorystore.ErrEntryNotFound) {
			return writeLine(stderr, memoryNotFound, memoryNotFoundExit)
		}
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	payload := memoryDeletedPayload{ID: opts.target, Reason: reason}
	if journalErr := appendConfigJournalEvent(
		ctx, startup, root, memoryDeletedAction, opts.target, payload,
	); journalErr != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryCategoryAudit, exitFailure)
	}
	if opts.output != configJSON {
		return exitOK
	}
	return writeConfigJSON(out, configMutationOutput{
		ID: opts.target, Action: memoryActionRemove, Status: memoryStatusDeleted,
	})
}
