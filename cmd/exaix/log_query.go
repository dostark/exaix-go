package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os/signal"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	logListUsage = "exactl log list --db <path> [--filter <filter>] [--actor <actor>] [--target <target>] " +
		"[-n <limit>] [-o table|json]"
	logCommandWord  = "log"
	logListWord     = "list"
	listTable       = "table"
	listJSON        = "json"
	listOutputShort = "-o"
	listOutputLong  = "--output"
	listFilterFlag  = "--filter"
	listActorFlag   = "--actor"
	listTargetFlag  = "--target"
	listLimitShort  = "-n"
	listLimitLong   = "--limit"
	actionFilterKey = "action_type"
	traceFilterKey  = "trace_id"
	actorFilterKey  = "actor"
	targetFilterKey = "target"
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
	filter journalstore.ActivityFilter
}

func logListWords() []string { return []string{logCommandWord, logListWord} }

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
	rows, err := store.List(ctx, opts.filter, journalstore.ListOptions{DisplayOnly: opts.output != listJSON})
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

// runLogWait waits for a committed event within one signal-aware time budget.
func runLogWait(args []string, stdout, stderr io.Writer) int {
	opts, ok := parseLogWait(args)
	if !ok {
		return writeLine(stderr, "usage: "+logWaitUsage, exitUsage)
	}
	signals, stop := signal.NotifyContext(context.Background(), logWaitSignals()...)
	defer stop()
	ctx, cancel := context.WithTimeout(signals, opts.timeout)
	defer cancel()
	return executeLogWait(signals, ctx, opts, defaultWaitHooks(), stdout, stderr)
}

func parseLogList(args []string) (logListOptions, bool) {
	var opts logListOptions
	var overrides journalstore.ActivityFilter
	for len(args) > 0 {
		key, value, rest := nextLogOption(args)
		if rest == nil {
			return logListOptions{}, false
		}
		args = rest
		if key == listFilterFlag {
			if !setActivityFilter(&overrides, value) {
				return logListOptions{}, false
			}
		} else if !opts.set(key, value) {
			return logListOptions{}, false
		}
	}
	opts.filter.TraceID = overrides.TraceID
	opts.filter.ActionType = overrides.ActionType
	if overrides.Actor != "" {
		opts.filter.Actor = overrides.Actor
	}
	if overrides.Target != "" {
		opts.filter.Target = overrides.Target
	}
	if opts.filter.Limit == 0 {
		opts.filter.Limit = journalstore.DefaultListLimit
	}
	return opts, opts.path != ""
}

// nextLogOption returns a nil remainder when the option has no value.
func nextLogOption(args []string) (key, value string, rest []string) {
	key, value, attached := strings.Cut(args[0], "=")
	args = args[1:]
	if attached {
		return key, value, args
	}
	if len(args) == 0 || isLogOption(args[0]) {
		return "", "", nil
	}
	return key, args[0], args[1:]
}

// isLogOption reports whether the word starts a recognized option. A separate value
// that is not a recognized option may start with a hyphen.
func isLogOption(word string) bool {
	key, _, _ := strings.Cut(word, "=")
	switch key {
	case dbOption, listOutputShort, listOutputLong, listFilterFlag, listActorFlag, listTargetFlag,
		listLimitShort, listLimitLong, eventFlag, sinceRowIDFlag, sinceFlag, waitTimeoutFlag:
		return true
	default:
		return false
	}
}

func setActivityFilter(filter *journalstore.ActivityFilter, entry string) bool {
	key, value, paired := strings.Cut(entry, "=")
	if paired {
		value, _, _ = strings.Cut(value, "=")
	} else {
		key, value = actionFilterKey, key
	}
	if value == "" {
		return false
	}
	switch key {
	case traceFilterKey:
		filter.TraceID = value
	case actionFilterKey:
		if strings.ContainsRune(value, '%') {
			return false
		}
		filter.ActionType = value
	case actorFilterKey:
		filter.Actor = value
	case targetFilterKey:
		filter.Target = value
	default:
		return false
	}
	return true
}

func (o *logListOptions) set(key, value string) bool {
	switch key {
	case dbOption:
		return setLogValue(&o.path, value)
	case listOutputShort, listOutputLong:
		return (value == listTable || value == listJSON) && setLogValue(&o.output, value)
	case listActorFlag:
		return setLogValue(&o.filter.Actor, value)
	case listTargetFlag:
		return setLogValue(&o.filter.Target, value)
	case listLimitShort, listLimitLong:
		return o.setLimit(value)
	default:
		return false
	}
}

func setLogValue(dest *string, value string) bool {
	if *dest != "" || value == "" {
		return false
	}
	*dest = value
	return true
}

func (o *logListOptions) setLimit(value string) bool {
	limit, err := strconv.Atoi(value)
	if o.filter.Limit != 0 || err != nil || limit < 1 || limit > journalstore.MaxListLimit {
		return false
	}
	o.filter.Limit = limit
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
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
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
