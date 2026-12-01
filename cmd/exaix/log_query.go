package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	logListUsage    = "exaix exactl log list --db <path> [-o table|json]"
	logListWord     = "list"
	listTable       = "table"
	listJSON        = "json"
	listOutputShort = "-o"
	listOutputLong  = "--output"
	listIndent      = "  "
	listTableHeader = "Timestamp\tAction\tAgent\tTrace\tTarget\tCost"
	listTabWidth    = 8
	listTabPadding  = 2
	listTraceRunes  = 8
	listTargetRunes = 30
	listCostDigits  = 6
)

// These alternatives remove CSI, OSC, other control strings and single escape functions
// before the table replaces any remaining Unicode control characters.
var listTerminalEscape = regexp.MustCompile(
	`(?:\x1b\[|\x{009b})[\x30-\x3f]*[\x20-\x2f]*[\x40-\x7e]` +
		`|(?:\x1b\]|\x{009d})[^\x07\x1b\x{009c}]*(?:\x07|\x1b\\|\x{009c})?` +
		`|(?:\x1b[PX^_]|[\x{0090}\x{0098}\x{009e}\x{009f}])[^\x1b\x{009c}]*(?:\x1b\\|\x{009c})?` +
		`|\x1b[\x20-\x2f]*[\x30-\x7e]`,
)

type logListOptions struct {
	path   string
	output string
}

func logListWords() []string { return []string{exactlWord, "log", logListWord} }

func isLogList(args []string) bool {
	words := logListWords()
	return len(args) >= len(words) && slices.Equal(args[:len(words)], words)
}

// runLogList reads a bounded journal result before writing the selected output.
func runLogList(args []string, stdout, stderr io.Writer) int {
	opts, ok := parseLogList(args)
	if !ok {
		return writeLine(stderr, "usage: "+logListUsage, exitUsage)
	}
	ctx := context.Background()
	store, err := journalstore.OpenQuery(ctx, opts.path, journalstore.QueryOptions{})
	if err != nil {
		return writeLine(stderr, storeErrorPrefix+string(journalstore.KindOf(err)), exitFailure)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.List(ctx, journalstore.ActivityFilter{Limit: journalstore.DefaultListLimit})
	if err != nil {
		return writeLine(stderr, storeErrorPrefix+string(journalstore.KindOf(err)), exitFailure)
	}
	for i := range rows {
		normalizeActivityText(&rows[i])
	}
	if opts.output == listJSON {
		encoder := json.NewEncoder(stdout)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", listIndent)
		if err = encoder.Encode(rows); err != nil {
			return exitFailure
		}
	} else if err = writeActivityTable(stdout, rows); err != nil {
		return exitFailure
	}
	return exitOK
}

func parseLogList(args []string) (logListOptions, bool) {
	var opts logListOptions
	for len(args) > 0 {
		key, value, attached := strings.Cut(args[0], "=")
		args = args[1:]
		if !attached {
			if len(args) == 0 || strings.HasPrefix(args[0], "-") {
				return logListOptions{}, false
			}
			value, args = args[0], args[1:]
		}
		if !opts.set(key, value) {
			return logListOptions{}, false
		}
	}
	return opts, opts.path != ""
}

func (o *logListOptions) set(key, value string) bool {
	switch key {
	case dbOption:
		if o.path != "" || value == "" {
			return false
		}
		o.path = value
	case listOutputShort, listOutputLong:
		if o.output != "" || (value != listTable && value != listJSON) {
			return false
		}
		o.output = value
	default:
		return false
	}
	return true
}

func normalizeActivityText(row *journalstore.ActivityRow) {
	for _, value := range []*string{&row.ID, &row.TraceID, &row.ActionType, &row.Payload, &row.Timestamp} {
		*value = *validText(value)
	}
	for _, value := range []**string{&row.Actor, &row.ActorType, &row.AgentRole, &row.RunnerKind, &row.Target} {
		*value = validText(*value)
	}
}

func writeActivityTable(out io.Writer, rows []journalstore.ActivityRow) error {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, listTableHeader); err != nil {
		return err
	}
	for _, row := range rows {
		if _, err := fmt.Fprintln(table, strings.Join(activityCells(row), "\t")); err != nil {
			return err
		}
	}
	return table.Flush()
}

func activityCells(row journalstore.ActivityRow) []string {
	agent := row.AgentRole
	if agent == nil || *agent == "" {
		agent = row.Actor
	}
	return []string{
		activityCell(&row.Timestamp, 0),
		activityCell(&row.ActionType, 0),
		activityCell(agent, 0),
		activityCell(&row.TraceID, listTraceRunes),
		activityCell(row.Target, listTargetRunes),
		activityCostCell(row.CostUSD),
	}
}

func activityCell(value *string, maxRunes int) string {
	if value == nil || *value == "" {
		return emptyCell
	}
	text := listTerminalEscape.ReplaceAllString(*value, "")
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, text)
	if maxRunes > 0 {
		for i := range text {
			if maxRunes == 0 {
				return text[:i]
			}
			maxRunes--
		}
	}
	return text
}

func activityCostCell(value *float64) string {
	if value == nil || *value <= 0 {
		return emptyCell
	}
	// FloatString rounds the exact binary value with ties away from zero.
	return "$" + new(big.Rat).SetFloat64(*value).FloatString(listCostDigits)
}
