package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

type costTestEntry struct {
	id        string
	trace     string
	action    string
	target    string
	payload   any
	timestamp time.Time
}

func costTestTime(minute int) time.Time {
	return time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC)
}

func costPortalEntry(trace, alias string, minute int) costTestEntry {
	return costTestEntry{
		id: "portal-" + trace, trace: trace, action: daemon.EventRequestPortalBound,
		payload: map[string]any{"alias": alias}, timestamp: costTestTime(minute),
	}
}

func costUsageEntry(
	trace, provider, model string, tokens [3]int64, cost *float64, minute int,
) costTestEntry {
	payload := map[string]any{
		"provider": provider, "model": model, "input_tokens": tokens[0],
		"output_tokens": tokens[1], "total_tokens": tokens[2],
	}
	if cost != nil {
		payload["cost_usd"] = *cost
	}
	return costTestEntry{
		id: "usage-" + trace + "-" + model + "-" + minuteString(minute), trace: trace,
		action: l0.CompatibleUsageRecorded, target: provider, payload: payload,
		timestamp: costTestTime(minute),
	}
}

func minuteString(minute int) string {
	return time.Date(2026, 1, 1, 0, minute, 0, 0, time.UTC).Format("04")
}

func costSettledEntry(trace, service, outcome string, minute int) costTestEntry {
	return costTestEntry{
		id: "settled-" + trace + "-" + minuteString(minute), trace: trace,
		action: daemon.EventProviderCallSettled, target: service,
		payload: map[string]any{"outcome": outcome}, timestamp: costTestTime(minute),
	}
}

func costJournalInputs(t *testing.T, entries []costTestEntry) []l1.JournalInput {
	t.Helper()
	inputs := make([]l1.JournalInput, 0, len(entries))
	for _, entry := range entries {
		payload, err := json.Marshal(entry.payload)
		if err != nil {
			t.Fatal(err)
		}
		input := l1.JournalInput{
			ID: entry.id, TraceID: entry.trace, Actor: "system", ActionType: entry.action,
			Payload: payload, Timestamp: entry.timestamp,
		}
		if entry.target != "" {
			target := entry.target
			input.Target = &target
		}
		inputs = append(inputs, input)
	}
	return inputs
}

func writeCostJournal(t *testing.T, root string, entries []costTestEntry) string {
	t.Helper()
	dir := filepath.Join(root, ".exa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "journal.db")
	store, err := journalstore.Open(path, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err = store.AppendInputs(t.Context(), costJournalInputs(t, entries)); err != nil {
		t.Fatal(err)
	}
	return path
}

func costRows(t *testing.T, path string) []journalstore.CostRow {
	t.Helper()
	store, err := journalstore.OpenQuery(t.Context(), path, journalstore.QueryOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	rows, err := store.CostRows(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return rows
}

func costField(t *testing.T, line string) []string {
	t.Helper()
	return strings.Fields(line)
}

func costLineWithPrefix(t *testing.T, output, prefix string) string {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		if strings.HasPrefix(line, prefix) {
			return line
		}
	}
	t.Fatalf("output lacks %q:\n%s", prefix, output)
	return ""
}

func TestCostReportMatchesKept(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	explicit := filepath.Join(root, "exa.toml")
	writeStartup(t, explicit, ".")
	cost := 0.012
	writeCostJournal(t, root, []costTestEntry{
		costPortalEntry("trace-1", "demo", 0),
		costUsageEntry("trace-1", "mock", "mock-1", [3]int64{1000, 500, 1500}, &cost, 0),
		costSettledEntry("trace-1", "mock", l0.SettlementCharged, 0),
	})
	got := runExactl(t, binary, "cost", "report", "--config", explicit)
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("cost report = %+v", got)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("cost report lines = %q", got.stdout)
	}
	header := strings.Join(costField(t, lines[0]), " ")
	if header != "Timestamp Trace Portal Provider/Model Service Tokens (P/C/T) "+
		"Cache (Read/Create) Cost (USD) Source" {
		t.Fatalf("header = %q", header)
	}
	row := strings.Join(costField(t, lines[1]), " ")
	if row != "2026-01-01T00:00:00.000Z trace-1 demo mock/mock-1 mock 1000/500/1500 -/- $0.012000 estimate" {
		t.Fatalf("row = %q", row)
	}
	if lines[2] != "Total Cost:    $0.012000" || lines[3] != "Total Tokens:  1500 (Prompt: 1000, Completion: 500)" {
		t.Fatalf("totals = %q", lines[2:])
	}
}

func TestCostReportUnknownIsNotZero(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	explicit := filepath.Join(root, "exa.toml")
	writeStartup(t, explicit, ".")
	cost := 0.5
	missingPortalCost := 0.01
	writeCostJournal(t, root, []costTestEntry{
		costPortalEntry("unknown", "demo", 0),
		costUsageEntry("unknown", "mock", "mock-1", [3]int64{100, 50, 150}, nil, 1),
		costSettledEntry("unknown", "mock", l0.SettlementUnknown, 2),
		costPortalEntry("released", "demo", 3),
		costUsageEntry("released", "mock", "mock-1", [3]int64{10, 5, 15}, &cost, 4),
		costSettledEntry("released", "mock", l0.SettlementReleased, 5),
		costUsageEntry("missing", "mock", "mock-1", [3]int64{1, 1, 2}, &missingPortalCost, 6),
		costSettledEntry("missing", "mock", l0.SettlementCharged, 7),
	})
	got := runExactl(t, binary, "cost", "report", "--config", explicit)
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("cost report = %+v", got)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 6 {
		t.Fatalf("cost report lines = %q", got.stdout)
	}
	if row := strings.Join(costField(t, lines[1]), " "); row !=
		"2026-01-01T00:06:00.000Z missing unknown mock/mock-1 mock 1/1/2 -/- unknown "+costUnknown {
		t.Fatalf("missing portal row = %q", row)
	}
	if row := strings.Join(costField(t, lines[2]), " "); row !=
		"2026-01-01T00:04:00.000Z released demo mock/mock-1 mock 10/5/15 -/- $0.000000 released" {
		t.Fatalf("released row = %q", row)
	}
	if row := strings.Join(costField(t, lines[3]), " "); row !=
		"2026-01-01T00:01:00.000Z unknown demo mock/mock-1 mock 100/50/150 -/- unknown "+costUnknown {
		t.Fatalf("unknown row = %q", row)
	}
	if lines[4] != "Total Cost:    unknown (known subtotal $0.000000)" {
		t.Fatalf("total = %q", lines[4])
	}
	if lines[5] != "Total Tokens:  167 (Prompt: 111, Completion: 56)" {
		t.Fatalf("token total = %q", lines[5])
	}
}

func costGroupTestRows(t *testing.T, root string) []journalstore.CostRow {
	t.Helper()
	costA, costB, costC := 0.01, 0.02, 0.03
	path := writeCostJournal(t, root, []costTestEntry{
		costPortalEntry("trace-a", "demo", 0),
		costUsageEntry("trace-a", "mock", "m1", [3]int64{100, 50, 150}, &costA, 1),
		costSettledEntry("trace-a", "mock", l0.SettlementCharged, 2),
		costPortalEntry("trace-b", "demo", 3),
		costUsageEntry("trace-b", "mock", "m2", [3]int64{200, 100, 300}, &costB, 4),
		costSettledEntry("trace-b", "mock", l0.SettlementCharged, 5),
		costPortalEntry("trace-c", "other", 6),
		costUsageEntry("trace-c", "other-svc", "m1", [3]int64{300, 150, 450}, &costC, 7),
		costSettledEntry("trace-c", "other-svc", l0.SettlementCharged, 8),
		costPortalEntry("trace-d", "demo", 9),
		costUsageEntry("trace-d", "mock", "m1", [3]int64{10, 5, 15}, nil, 10),
		costSettledEntry("trace-d", "mock", l0.SettlementUnknown, 11),
	})
	return costRows(t, path)
}

func assertCostModelGroups(t *testing.T, rows []journalstore.CostRow) {
	t.Helper()
	report, err := buildCostReport(rows, costReportOptions{groupBy: costGroupModel})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Groups) != 2 || report.Groups[0].Group != "m1" || report.Groups[1].Group != "m2" {
		t.Fatalf("model groups = %+v", report.Groups)
	}
	m1 := report.Groups[0]
	if m1.Calls != 3 || m1.PromptTokens != 410 || m1.CompletionTokens != 205 ||
		m1.UnpricedCalls != 1 || m1.EstimatedCostUSD != nil || m1.CostBySource[costSourceEstimate] != 0.04 {
		t.Fatalf("m1 group = %+v", m1)
	}
	m2 := report.Groups[1]
	if m2.Calls != 1 || m2.UnpricedCalls != 0 || m2.EstimatedCostUSD == nil || *m2.EstimatedCostUSD != 0.02 {
		t.Fatalf("m2 group = %+v", m2)
	}
}

func assertCostPortalAndServiceGroups(t *testing.T, rows []journalstore.CostRow) {
	t.Helper()
	portalReport, err := buildCostReport(rows, costReportOptions{groupBy: costGroupPortal})
	if err != nil {
		t.Fatal(err)
	}
	if len(portalReport.Groups) != 2 || portalReport.Groups[0].Group != "demo" ||
		portalReport.Groups[0].Calls != 3 || portalReport.Groups[1].Group != "other" ||
		portalReport.Groups[1].EstimatedCostUSD == nil || *portalReport.Groups[1].EstimatedCostUSD != 0.03 {
		t.Fatalf("portal groups = %+v", portalReport.Groups)
	}
	serviceReport, err := buildCostReport(rows, costReportOptions{groupBy: costGroupService})
	if err != nil {
		t.Fatal(err)
	}
	if len(serviceReport.Groups) != 2 || serviceReport.Groups[0].Group != "mock" ||
		serviceReport.Groups[1].Group != "other-svc" || serviceReport.Groups[1].Calls != 1 {
		t.Fatalf("service groups = %+v", serviceReport.Groups)
	}
}

func assertCostGroupedTable(t *testing.T, explicit string) {
	t.Helper()
	binary := buildBinary(t)
	got := runExactl(t, binary, "cost", "report", "--config", explicit, "--group-by", "model")
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("grouped cost report = %+v", got)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "Share by source") {
		t.Fatalf("grouped output = %q", got.stdout)
	}
	if !strings.Contains(lines[1], "m1") || !strings.Contains(lines[1], "unknown") ||
		!strings.Contains(lines[2], "m2") || !strings.Contains(lines[2], "$0.020000") {
		t.Fatalf("grouped rows = %q", lines[1:])
	}
	if line := costLineWithPrefix(t, got.stdout, "Group"); line == "" {
		t.Fatal("missing group header")
	}
}

func TestCostReportGroupsByModelPortalService(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	explicit := filepath.Join(root, "exa.toml")
	writeStartup(t, explicit, ".")
	rows := costGroupTestRows(t, root)
	assertCostModelGroups(t, rows)
	assertCostPortalAndServiceGroups(t, rows)
	assertCostGroupedTable(t, explicit)
}
