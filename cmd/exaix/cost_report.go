package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const (
	costCommandWord  = "cost"
	costReportWord   = "report"
	costReportSyntax = "exactl cost report [--trace <id>] [--portal <alias>] [--since <date>] " +
		"[--model <model>] [--group-by model|portal|service] [--config <path>]"

	costTraceArg   = "--trace"
	costPortalArg  = "--portal"
	costSinceArg   = "--since"
	costModelArg   = "--model"
	costGroupByArg = "--group-by"

	costGroupModel   = "model"
	costGroupPortal  = "portal"
	costGroupService = "service"

	costUnknown        = "unknown"
	costSourceEstimate = "estimate"
	costSourceReleased = "released"
	costSourceUnknown  = "unknown"
	costReportPrefix   = "cost report error: "

	costRecordHeader = "Timestamp\tTrace\tPortal\tProvider/Model\tService\tTokens (P/C/T)\t" +
		"Cache (Read/Create)\tCost (USD)\tSource"
	costGroupHeader = "Group\tCalls\tPrompt\tCompletion\tCache Read\tCache Create\t" +
		"Cost (USD)\tUnpriced\tShare by source"

	costPrecision      = 6
	costTraceChars     = 8
	costPercentScale   = 100.0
	costShareDecimals  = 1
	costTimestampOut   = "2006-01-02T15:04:05.000Z"
	costTimestampSQL   = "2006-01-02 15:04:05"
	costTimestampDate  = "2006-01-02"
	costUnknownService = "system"
	costJoinSeparator  = "\x1f"
)

var errCostPayload = errors.New("invalid_payload")

type costReportOptions struct {
	trace     string
	portal    string
	model     string
	groupBy   string
	startup   string
	sinceTime time.Time
}

type costUsagePayload struct {
	Provider            string   `json:"provider"`
	Model               string   `json:"model"`
	InputTokens         *int64   `json:"input_tokens"`
	OutputTokens        *int64   `json:"output_tokens"`
	PromptTokens        *int64   `json:"prompt_tokens"`
	CompletionTokens    *int64   `json:"completion_tokens"`
	TotalTokens         *int64   `json:"total_tokens"`
	CostUSD             *float64 `json:"cost_usd"`
	CacheReadTokens     *int64   `json:"cache_read_tokens"`
	CacheCreationTokens *int64   `json:"cache_creation_tokens"`
}

type costSettledPayload struct {
	Outcome string `json:"outcome"`
}

type costPortalPayload struct {
	Alias  string `json:"alias"`
	Portal string `json:"portal"`
}

type costRecord struct {
	Timestamp           string   `json:"timestamp"`
	TraceID             string   `json:"trace_id"`
	Portal              string   `json:"portal"`
	Provider            string   `json:"provider"`
	Model               string   `json:"model"`
	Service             string   `json:"service"`
	PromptTokens        int64    `json:"prompt_tokens"`
	CompletionTokens    int64    `json:"completion_tokens"`
	Tokens              int64    `json:"tokens"`
	CacheReadTokens     *int64   `json:"cache_read_tokens"`
	CacheCreationTokens *int64   `json:"cache_creation_tokens"`
	EstimatedCostUSD    *float64 `json:"estimated_cost_usd"`
	CostSource          string   `json:"cost_source"`
	timestampValue      time.Time
	rowIndex            int
}

type costGroup struct {
	Group               string             `json:"group"`
	Calls               int                `json:"calls"`
	PromptTokens        int64              `json:"promptTokens"`
	CompletionTokens    int64              `json:"completionTokens"`
	CacheReadTokens     int64              `json:"cacheReadTokens"`
	CacheCreationTokens int64              `json:"cacheCreationTokens"`
	EstimatedCostUSD    *float64           `json:"estimatedCostUsd"`
	CostBySource        map[string]float64 `json:"costBySource"`
	UnpricedCalls       int                `json:"unpricedCalls"`
}

type costReport struct {
	Records []costRecord
	Groups  []costGroup
	Totals  []string
}

type usageItem struct {
	record costRecord
	key    string
}

func isCostReport(args []string) bool {
	return len(args) >= 2 && args[0] == costCommandWord && args[1] == costReportWord
}

func runCostReport(args []string, out, stderr io.Writer) int {
	opts, valid := parseCostReport(args)
	if !valid {
		return writeLine(stderr, "usage: "+costReportSyntax, exitUsage)
	}
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, root, err := loadConfigQueryStartup(ctx, opts.startup)
	if err != nil {
		return writeLine(stderr, configErrorPrefix+configQueryCategory(ctx, err), exitFailure)
	}
	journalPath := filepath.Join(workspacePath(root, startup.Config.Paths.Runtime), "journal.db")
	store, err := journalstore.OpenQuery(ctx, journalPath, journalstore.QueryOptions{})
	if err != nil {
		return writeLine(stderr, storeErrorPrefix+string(journalstore.KindOf(err)), exitFailure)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.CostRows(ctx)
	if err != nil {
		return writeLine(stderr, storeErrorPrefix+string(journalstore.KindOf(err)), exitFailure)
	}
	report, err := buildCostReport(rows, opts)
	if err != nil {
		return writeLine(stderr, costReportPrefix+err.Error(), exitFailure)
	}
	if opts.groupBy != "" {
		return writeCostGroupTable(out, report.Groups)
	}
	return writeCostRecordTable(out, report)
}

func parseCostReport(args []string) (costReportOptions, bool) {
	var opts costReportOptions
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

func (opts *costReportOptions) set(option, value string) bool {
	switch option {
	case configPathFlag:
		return setLogValue(&opts.startup, value)
	case costTraceArg:
		return setLogValue(&opts.trace, value)
	case costPortalArg:
		return setLogValue(&opts.portal, value)
	case costModelArg:
		return setLogValue(&opts.model, value)
	case costGroupByArg:
		if value != costGroupModel && value != costGroupPortal && value != costGroupService {
			return false
		}
		return setLogValue(&opts.groupBy, value)
	case costSinceArg:
		return opts.setSince(value)
	}
	return false
}

func (opts *costReportOptions) setSince(value string) bool {
	if !opts.sinceTime.IsZero() || value == "" {
		return false
	}
	parsed, ok := parseCostTimestamp(value)
	if !ok {
		return false
	}
	opts.sinceTime = parsed
	return true
}

func parseCostTimestamp(raw string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, costTimestampSQL, costTimestampDate} {
		if parsed, err := time.Parse(layout, raw); err == nil {
			return parsed.UTC(), true
		}
	}
	return time.Time{}, false
}

type costInputs struct {
	portals     map[string]string
	settlements map[string][]string
	usages      []usageItem
}

func buildCostReport(rows []journalstore.CostRow, opts costReportOptions) (costReport, error) {
	inputs, err := collectCostInputs(rows)
	if err != nil {
		return costReport{}, err
	}
	records := resolveUsageRecords(inputs, opts)
	sortCostRecords(records)
	report := costReport{Records: records, Totals: costTotals(records)}
	if opts.groupBy != "" {
		report.Groups = buildCostGroups(records, opts.groupBy)
	}
	return report, nil
}

func collectCostInputs(rows []journalstore.CostRow) (costInputs, error) {
	inputs := costInputs{
		portals: map[string]string{}, settlements: map[string][]string{}, usages: make([]usageItem, 0),
	}
	for index, row := range rows {
		if err := collectCostInput(&inputs, row, index); err != nil {
			return costInputs{}, err
		}
	}
	return inputs, nil
}

func collectCostInput(inputs *costInputs, row journalstore.CostRow, index int) error {
	switch row.ActionType {
	case daemon.EventRequestPortalBound:
		return collectPortalBinding(row, inputs.portals)
	case daemon.EventProviderCallSettled:
		outcome, err := decodeSettlement(row.Payload)
		if err != nil {
			return err
		}
		service := rowService(row, "")
		key := row.TraceID + costJoinSeparator + service
		inputs.settlements[key] = append(inputs.settlements[key], outcome)
		return nil
	case l0.CompatibleUsageRecorded:
		item, err := usageItemFromRow(row, index)
		if err != nil {
			return err
		}
		inputs.usages = append(inputs.usages, item)
		return nil
	default:
		return nil
	}
}

func resolveUsageRecords(inputs costInputs, opts costReportOptions) []costRecord {
	counters := map[string]int{}
	records := make([]costRecord, 0, len(inputs.usages))
	for index := range inputs.usages {
		item := &inputs.usages[index]
		record := &item.record
		record.Portal = defaultCostUnknown(inputs.portals[record.TraceID])
		record.Provider = defaultCostUnknown(record.Provider)
		record.Model = defaultCostUnknown(record.Model)
		record.Service = defaultCostUnknown(record.Service)
		outcome, hasSettlement := nextSettlement(inputs.settlements[item.key], counters, item.key)
		resolveCost(record, outcome, hasSettlement)
		if matchesCostFilter(*record, opts) {
			records = append(records, *record)
		}
	}
	return records
}

func collectPortalBinding(row journalstore.CostRow, portals map[string]string) error {
	var payload costPortalPayload
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		return errCostPayload
	}
	alias := payload.Alias
	if alias == "" {
		alias = payload.Portal
	}
	if row.TraceID != "" && alias != "" {
		portals[row.TraceID] = alias
	}
	return nil
}

func decodeSettlement(raw string) (string, error) {
	var payload costSettledPayload
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return "", errCostPayload
	}
	return payload.Outcome, nil
}

func rowService(row journalstore.CostRow, provider string) string {
	if row.Target != nil && strings.TrimSpace(*row.Target) != "" {
		return *row.Target
	}
	if strings.TrimSpace(provider) != "" {
		return provider
	}
	if row.Actor != nil && strings.TrimSpace(*row.Actor) != "" && *row.Actor != costUnknownService {
		return *row.Actor
	}
	return costUnknown
}

func usageItemFromRow(row journalstore.CostRow, index int) (usageItem, error) {
	var payload costUsagePayload
	if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
		return usageItem{}, errCostPayload
	}
	prompt, completion, total := usageTokens(payload)
	service := rowService(row, payload.Provider)
	timestamp, parsed := parseCostTimestamp(row.Timestamp)
	timestampText := row.Timestamp
	if parsed {
		timestampText = timestamp.Format(costTimestampOut)
	}
	record := costRecord{
		Timestamp: timestampText, TraceID: row.TraceID, Provider: payload.Provider, Model: payload.Model,
		Service: service, PromptTokens: prompt, CompletionTokens: completion, Tokens: total,
		CacheReadTokens:     firstInt(payload.CacheReadTokens, row.CacheReadTokens),
		CacheCreationTokens: firstInt(payload.CacheCreationTokens, row.CacheCreationTokens),
		EstimatedCostUSD:    payload.CostUSD, timestampValue: timestamp, rowIndex: index,
	}
	return usageItem{record: record, key: row.TraceID + costJoinSeparator + service}, nil
}

func usageTokens(payload costUsagePayload) (prompt, completion, total int64) {
	if payload.InputTokens != nil {
		prompt = *payload.InputTokens
	} else if payload.PromptTokens != nil {
		prompt = *payload.PromptTokens
	}
	if payload.OutputTokens != nil {
		completion = *payload.OutputTokens
	} else if payload.CompletionTokens != nil {
		completion = *payload.CompletionTokens
	}
	if payload.TotalTokens != nil {
		total = *payload.TotalTokens
	} else {
		total = prompt + completion
	}
	return prompt, completion, total
}

func firstInt(preferred, fallback *int64) *int64 {
	if preferred != nil {
		value := *preferred
		return &value
	}
	if fallback != nil {
		value := *fallback
		return &value
	}
	return nil
}

func nextSettlement(outcomes []string, counters map[string]int, key string) (string, bool) {
	index := counters[key]
	if index >= len(outcomes) {
		return "", false
	}
	counters[key] = index + 1
	return outcomes[index], true
}

func resolveCost(record *costRecord, outcome string, hasSettlement bool) {
	if record.Provider == costUnknown || record.Model == costUnknown || record.Portal == costUnknown {
		record.EstimatedCostUSD = nil
		record.CostSource = costSourceUnknown
		return
	}
	if hasSettlement {
		switch outcome {
		case l0.SettlementReleased:
			zero := 0.0
			record.EstimatedCostUSD = &zero
			record.CostSource = costSourceReleased
			return
		case l0.SettlementCharged:
		default:
			record.EstimatedCostUSD = nil
			record.CostSource = costSourceUnknown
			return
		}
	}
	if record.EstimatedCostUSD == nil {
		record.CostSource = costSourceUnknown
		return
	}
	record.CostSource = costSourceEstimate
}

func matchesCostFilter(record costRecord, opts costReportOptions) bool {
	if opts.trace != "" && record.TraceID != opts.trace {
		return false
	}
	if opts.portal != "" && record.Portal != opts.portal {
		return false
	}
	if opts.model != "" && record.Model != opts.model {
		return false
	}
	if !opts.sinceTime.IsZero() {
		if record.timestampValue.IsZero() || record.timestampValue.Before(opts.sinceTime) {
			return false
		}
	}
	return true
}

func defaultCostUnknown(value string) string {
	if strings.TrimSpace(value) == "" {
		return costUnknown
	}
	return value
}

func sortCostRecords(records []costRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		left, right := records[i], records[j]
		if !left.timestampValue.Equal(right.timestampValue) {
			return left.timestampValue.After(right.timestampValue)
		}
		return left.rowIndex > right.rowIndex
	})
}

func costTotals(records []costRecord) []string {
	if len(records) == 0 {
		return nil
	}
	known := 0.0
	hasUnknown := false
	var prompt, completion, total, cacheRead, cacheCreate int64
	for _, record := range records {
		if record.EstimatedCostUSD == nil {
			hasUnknown = true
		} else {
			known += *record.EstimatedCostUSD
		}
		prompt += record.PromptTokens
		completion += record.CompletionTokens
		total += record.Tokens
		if record.CacheReadTokens != nil {
			cacheRead += *record.CacheReadTokens
		}
		if record.CacheCreationTokens != nil {
			cacheCreate += *record.CacheCreationTokens
		}
	}
	costLabel := formatCostValue(known)
	if hasUnknown {
		costLabel = costUnknown + " (known subtotal " + costLabel + ")"
	}
	lines := []string{
		"Total Cost:    " + costLabel,
		"Total Tokens:  " + strconv.FormatInt(total, 10) + " (Prompt: " + strconv.FormatInt(prompt, 10) +
			", Completion: " + strconv.FormatInt(completion, 10) + ")",
	}
	if cacheRead > 0 || cacheCreate > 0 {
		lines = append(lines, "Total Cache Tokens:  Read: "+strconv.FormatInt(cacheRead, 10)+
			", Creation: "+strconv.FormatInt(cacheCreate, 10))
	}
	return lines
}

func buildCostGroups(records []costRecord, groupBy string) []costGroup {
	grouped := map[string]*costGroup{}
	for _, record := range records {
		key := costGroupKey(record, groupBy)
		group, found := grouped[key]
		if !found {
			zero := 0.0
			group = &costGroup{Group: key, EstimatedCostUSD: &zero, CostBySource: map[string]float64{}}
			grouped[key] = group
		}
		addRecordToGroup(group, record)
	}
	keys := make([]string, 0, len(grouped))
	for key := range grouped {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	groups := make([]costGroup, 0, len(keys))
	for _, key := range keys {
		groups = append(groups, *grouped[key])
	}
	return groups
}

func costGroupKey(record costRecord, groupBy string) string {
	switch groupBy {
	case costGroupModel:
		return record.Model
	case costGroupPortal:
		return record.Portal
	default:
		return record.Service
	}
}

func addRecordToGroup(group *costGroup, record costRecord) {
	group.Calls++
	group.PromptTokens += record.PromptTokens
	group.CompletionTokens += record.CompletionTokens
	if record.CacheReadTokens != nil {
		group.CacheReadTokens += *record.CacheReadTokens
	}
	if record.CacheCreationTokens != nil {
		group.CacheCreationTokens += *record.CacheCreationTokens
	}
	if record.EstimatedCostUSD == nil {
		group.UnpricedCalls++
		group.EstimatedCostUSD = nil
		return
	}
	group.CostBySource[record.CostSource] += *record.EstimatedCostUSD
	if group.EstimatedCostUSD != nil {
		*group.EstimatedCostUSD += *record.EstimatedCostUSD
	}
}

func formatCostValue(cost float64) string {
	return "$" + strconv.FormatFloat(cost, 'f', costPrecision, 64)
}

func formatCost(cost *float64) string {
	if cost == nil {
		return costUnknown
	}
	return formatCostValue(*cost)
}

func writeCostRecordTable(out io.Writer, report costReport) int {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, costRecordHeader); err != nil {
		return exitFailure
	}
	for _, record := range report.Records {
		cells := []string{
			costCell(record.Timestamp), costCell(costTraceDisplay(record.TraceID)),
			costCell(record.Portal), costCell(record.Provider + "/" + record.Model), costCell(record.Service),
			costTokensCell(record), costCacheCell(record.CacheReadTokens, record.CacheCreationTokens),
			formatCost(record.EstimatedCostUSD), costCell(record.CostSource),
		}
		if _, err := fmt.Fprintln(table, strings.Join(cells, "\t")); err != nil {
			return exitFailure
		}
	}
	if err := table.Flush(); err != nil {
		return exitFailure
	}
	for _, line := range report.Totals {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return exitFailure
		}
	}
	return exitOK
}

func writeCostGroupTable(out io.Writer, groups []costGroup) int {
	table := tabwriter.NewWriter(out, 0, listTabWidth, listTabPadding, ' ', 0)
	if _, err := fmt.Fprintln(table, costGroupHeader); err != nil {
		return exitFailure
	}
	for _, group := range groups {
		cells := []string{
			costCell(group.Group), strconv.Itoa(group.Calls),
			strconv.FormatInt(group.PromptTokens, 10), strconv.FormatInt(group.CompletionTokens, 10),
			strconv.FormatInt(group.CacheReadTokens, 10), strconv.FormatInt(group.CacheCreationTokens, 10),
			formatCost(group.EstimatedCostUSD), strconv.Itoa(group.UnpricedCalls), costShareText(group),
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

func costCell(value string) string {
	return activityCell(&value, 0)
}

func costTraceDisplay(traceID string) string {
	if len(traceID) <= costTraceChars {
		return traceID
	}
	return traceID[:costTraceChars]
}

func costTokensCell(record costRecord) string {
	return strconv.FormatInt(record.PromptTokens, 10) + "/" +
		strconv.FormatInt(record.CompletionTokens, 10) + "/" + strconv.FormatInt(record.Tokens, 10)
}

func costCacheCell(read, create *int64) string {
	readText, createText := "-", "-"
	if read != nil {
		readText = strconv.FormatInt(*read, 10)
	}
	if create != nil {
		createText = strconv.FormatInt(*create, 10)
	}
	return readText + "/" + createText
}

func costShareText(group costGroup) string {
	total := 0.0
	for _, cost := range group.CostBySource {
		total += cost
	}
	if total <= 0 {
		return emptyCell
	}
	sources := make([]string, 0, len(group.CostBySource))
	for source := range group.CostBySource {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	parts := make([]string, 0, len(sources))
	for _, source := range sources {
		share := group.CostBySource[source] / total * costPercentScale
		parts = append(parts, fmt.Sprintf("%s %.*f%%", source, costShareDecimals, share))
	}
	return strings.Join(parts, ", ")
}
