package main

import (
	"context"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/dostark/exaix-go/internal/platform/configstore"
)

const (
	configHistoryWord   = "history"
	configHistorySyntax = "exaix exactl config history <key> [--config <path>] [-o <table|json>] [--limit <n>]"
	configTable         = "table"
	configHistoryHeader = "ID\tValue\tSource\tCreated"
)

type configHistoryRead func(context.Context, string, string, int) ([]configstore.OverrideRow, error)

func runConfigHistory(args []string, out, stderr io.Writer) int {
	opts, valid := parseConfigQuery(args, configHistoryWord)
	if !valid {
		return writeLine(stderr, "usage: "+configHistorySyntax, exitUsage)
	}
	if _, status := checkConfigKey(opts.key, stderr); status != exitOK {
		return status
	}
	if opts.limit == 0 {
		opts.limit = configstore.DefaultHistoryLimit
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	return executeConfigHistory(ctx, opts, readConfigHistory, out, stderr)
}

func executeConfigHistory(
	ctx context.Context, opts configQueryOptions, read configHistoryRead, out, stderr io.Writer,
) int {
	root, err := loadConfigQueryRoot(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	rows, err := read(ctx, root, opts.key, opts.limit)
	if err != nil {
		return writeLine(stderr, configStoreErrorPrefix+string(configstore.KindOf(err)), exitFailure)
	}
	if opts.output == configJSON {
		return writeConfigJSON(out, rows)
	}
	if err = writeConfigHistoryTable(out, rows); err != nil {
		return exitFailure
	}
	return exitOK
}

func readConfigHistory(ctx context.Context, root, key string, limit int) ([]configstore.OverrideRow, error) {
	store, err := configstore.OpenRead(ctx, root)
	if err != nil {
		if configstore.KindOf(err) == configstore.NotFound {
			return []configstore.OverrideRow{}, nil
		}
		return nil, err
	}
	defer func() { _ = store.Close() }()
	return store.History(ctx, key, limit)
}

func writeConfigHistoryTable(out io.Writer, rows []configstore.OverrideRow) error {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, configHistoryHeader); err != nil {
		return err
	}
	for _, row := range rows {
		cells := []string{
			strconv.FormatInt(row.ID, 10),
			activityCell(row.Value, 0),
			activityCell(&row.Source, 0),
			activityCell(&row.CreatedAt, 0),
		}
		if _, err := fmt.Fprintln(table, strings.Join(cells, "\t")); err != nil {
			return err
		}
	}
	return table.Flush()
}
