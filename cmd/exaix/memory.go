package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/memorystore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	memoryWord         = "memory"
	memorySearchWord   = "search"
	memoryRebuildWord  = "rebuild-index"
	memorySearchSyntax = "exactl memory search <query> [--portal <name>] [--tag <tag>]... " +
		"[--limit <n>] [--config <path>] [-o <table|json>]"
	memoryRebuildSyntax = "exactl memory rebuild-index [--config <path>] [-o <text|json>]"
	memoryPortalArg     = "--portal"
	memoryTagArg        = "--tag"
	memoryLimitArg      = "--limit"
	memoryErrorPrefix   = "memory error: "
	memorySearchHeader  = "Type\tPortal\tTitle\tScore"
	memoryRebuiltAction = "memory.indices.rebuilt"
	memoryRebuildTarget = "system"
	memoryRebuildID     = "memory-index"
	memoryRebuildStatus = "rebuilt"
	memoryRebuildAction = "rebuild"
	memoryCategoryPath  = "path_refused"
	memoryCategoryLarge = "file_too_large"
	memoryCategoryEntry = "invalid_entry"
	memoryCategoryStore = "store_failed"
	memoryCategoryAudit = "journal_failed"
)

type memorySearchOptions struct {
	query   string
	portal  string
	tags    []string
	limit   int
	startup string
	output  string
}

type memoryRebuildOptions struct {
	startup string
	output  string
}

type memoryRebuildOutput struct {
	ID         string `json:"id"`
	Action     string `json:"action"`
	Status     string `json:"status"`
	Embeddings *int   `json:"embeddings"`
}

type memoryRebuiltPayload struct {
	Entries int `json:"entries"`
}

func runMemorySearch(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemorySearch(args)
	if !valid {
		return writeLine(stderr, "usage: "+memorySearchSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadConfigQueryStartup(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	store, err := openMemoryStore(ctx, startup, root)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	defer func() { _ = store.Close() }()
	hits, err := store.Search(ctx, l0.MemoryQuery{
		Text: opts.query, Tags: opts.tags, Portal: opts.portal, Limit: opts.limit,
	})
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, hits)
	}
	return writeMemorySearchTable(out, hits)
}

func runMemoryRebuild(args []string, out, stderr io.Writer) int {
	opts, valid := parseMemoryRebuild(args)
	if !valid {
		return writeLine(stderr, "usage: "+memoryRebuildSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadConfigQueryStartup(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	store, err := openMemoryStore(ctx, startup, root)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	defer func() { _ = store.Close() }()
	count, err := store.RebuildIndex(ctx)
	if err != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryFailureCategory(ctx, err), exitFailure)
	}
	journalErr := appendConfigJournalEvent(
		ctx, startup, root, memoryRebuiltAction, memoryRebuildTarget, memoryRebuiltPayload{Entries: count},
	)
	if journalErr != nil {
		return writeLine(stderr, memoryErrorPrefix+memoryCategoryAudit, exitFailure)
	}
	if opts.output != configJSON {
		return exitOK
	}
	return writeConfigJSON(out, memoryRebuildOutput{
		ID: memoryRebuildID, Action: memoryRebuildAction, Status: memoryRebuildStatus,
	})
}

func runMemoryImport(args []string, out, stderr io.Writer) int {
	return runMemoryImportWithLogger(args, out, stderr, slog.New(slog.DiscardHandler))
}

func openMemoryStore(
	ctx context.Context, startup l1.StartupConfig, root string,
) (*memorystore.Store, error) {
	memoryRoot := startup.Config.Paths.Memory
	if memoryRoot == "" {
		memoryRoot = "Memory"
	}
	if !filepath.IsAbs(memoryRoot) {
		memoryRoot = filepath.Join(root, filepath.FromSlash(memoryRoot))
	}
	dbPath := filepath.Join(root, ".exa", "memory.db")
	runsDir := filepath.Join(workspacePath(root, startup.Config.Paths.Runtime), "runs")
	return memorystore.OpenWithRuns(ctx, memoryRoot, dbPath, runsDir)
}

func memoryFailureCategory(ctx context.Context, err error) string {
	switch {
	case ctx.Err() != nil:
		return l1.ConfigFailureCategory(ctx.Err())
	case errors.Is(err, memorystore.ErrPathRefused):
		return memoryCategoryPath
	case errors.Is(err, memorystore.ErrFileTooLarge):
		return memoryCategoryLarge
	case errors.Is(err, l1.ErrOKFInvalid):
		return memoryCategoryEntry
	}
	if _, ok := errors.AsType[*schemas.ValidationError](err); ok {
		return memoryCategoryEntry
	}
	return memoryCategoryStore
}

func parseMemorySearch(args []string) (memorySearchOptions, bool) {
	var opts memorySearchOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			if arg == "" || opts.query != "" {
				return opts, false
			}
			opts.query = arg
			continue
		}
		option, value, remaining := takeConfigOption(arg, args)
		args = remaining
		if !opts.set(option, value) {
			return opts, false
		}
	}
	return opts, opts.query != ""
}

func (opts *memorySearchOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case configOutputShort, configOutputLong:
		if value == configTable || value == configJSON {
			return setLogValue(&opts.output, value)
		}
	case memoryPortalArg:
		if value == "" || opts.portal != "" {
			return false
		}
		opts.portal = value
		return true
	case memoryTagArg:
		if value == "" {
			return false
		}
		opts.tags = append(opts.tags, value)
		return true
	case memoryLimitArg:
		limit, err := strconv.Atoi(value)
		if err != nil || limit < 1 || opts.limit != 0 {
			return false
		}
		opts.limit = limit
		return true
	}
	return false
}

func parseMemoryRebuild(args []string) (memoryRebuildOptions, bool) {
	var opts memoryRebuildOptions
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if !strings.HasPrefix(arg, "-") {
			return opts, false
		}
		option, value, remaining := takeConfigOption(arg, args)
		args = remaining
		switch option {
		case configPathFlag:
			if !setLogValue(&opts.startup, value) {
				return opts, false
			}
		case configOutputShort, configOutputLong:
			if (value != configText && value != configJSON) || !setLogValue(&opts.output, value) {
				return opts, false
			}
		default:
			return opts, false
		}
	}
	return opts, true
}

func writeMemorySearchTable(out io.Writer, hits []schemas.MemoryHit) int {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, memorySearchHeader); err != nil {
		return exitFailure
	}
	for _, hit := range hits {
		kind := string(hit.Kind)
		portal := hit.Portal
		title := hit.Title
		score := strconv.FormatFloat(hit.Score, 'f', 2, 64)
		cells := []string{
			activityCell(&kind, 0), activityCell(&portal, 0), activityCell(&title, 0), score,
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
