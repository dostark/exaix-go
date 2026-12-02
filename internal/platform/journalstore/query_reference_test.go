package journalstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/platform/sqlitefile"
)

const (
	querySuite        = "solo-journal-queries"
	queryManifestFile = "manifest.json"
	queryCasesFile    = "query_cases.json"
	queryJournalFile  = "query_journal.db"
	queryIndent       = "  "
	queryTime         = "2026-01-01T00:00:00"
	queryLegacyTime   = "2026-01-01 01:00:00"
	queryLongTarget   = 29
	queryColumnCount  = 13
	queryTimeoutExit  = 124
	queryTableKind    = "table"
	queryJSONBytes    = "json-bytes"
	queryJSONValues   = "json-values"
	queryWaitKind     = "wait"
	queryJSONMax      = 128 << 10
	queryDBMax        = 1 << 20
)

func queryFixtureFiles() []string {
	return []string{queryManifestFile, queryCasesFile, queryJournalFile}
}

type queryFixtureManifest struct {
	SchemaVersion     int               `json:"schema_version"`
	Suite             string            `json:"suite"`
	ReferenceRevision string            `json:"reference_revision"`
	LockfileSHA256    string            `json:"lockfile_sha256"`
	Files             map[string]string `json:"files"`
	Generation        string            `json:"generation"`
}

type queryOutput struct {
	Stdout   string `json:"stdout"`
	Stderr   string `json:"stderr"`
	ExitCode int    `json:"exit_code"`
}

type queryExpectation struct {
	Kind   string       `json:"kind"`
	Cells  [][]string   `json:"cells"`
	RowIDs []string     `json:"row_ids"`
	Output *queryOutput `json:"output"`
}

type queryRecordedCase struct {
	ID          string           `json:"id"`
	Argv        []string         `json:"argv"`
	Go          queryExpectation `json:"go"`
	Differences []string         `json:"differences"`
	Pinned      queryOutput      `json:"pinned"`
}

type queryFixtureRow struct {
	ID               string   `json:"id"`
	TraceID          string   `json:"trace_id"`
	Actor            string   `json:"actor"`
	ActorType        *string  `json:"actor_type"`
	Role             *string  `json:"agent_role"`
	Runner           *string  `json:"runner_kind"`
	Action           string   `json:"action_type"`
	Target           *string  `json:"target"`
	Payload          string   `json:"payload"`
	PromptTokens     int64    `json:"prompt_tokens"`
	CompletionTokens int64    `json:"completion_tokens"`
	Cost             *float64 `json:"cost_usd"`
	Timestamp        string   `json:"timestamp"`
}

func queryFixtureDir() string { return filepath.Join("testdata", "query") }

func queryManifestBytes(manifest queryFixtureManifest) ([]byte, error) {
	data, err := json.MarshalIndent(manifest, "", queryIndent)
	return append(data, '\n'), err
}

func queryGeneration(files map[string]string) string {
	return digest([]byte(queryCasesFile + " " + files[queryCasesFile] + "\n" +
		queryJournalFile + " " + files[queryJournalFile] + "\n"))
}

func queryReadFiles(dir string) (map[string][]byte, error) {
	root, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !root.IsDir() {
		return nil, errors.New("query fixture directory is not a real directory")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := queryFixtureFiles()
	if len(entries) != len(names) {
		return nil, errors.New("query fixture file set differs")
	}
	files := make(map[string][]byte, len(names))
	for i, entry := range entries {
		if entry.Name() != names[i] || !entry.Type().IsRegular() {
			return nil, fmt.Errorf("query fixture file set differs at %q", entry.Name())
		}
		data, readErr := queryReadFile(dir, entry)
		if readErr != nil {
			return nil, readErr
		}
		files[entry.Name()] = data
	}
	return files, nil
}

func queryReadFile(dir string, entry os.DirEntry) ([]byte, error) {
	info, err := entry.Info()
	if err != nil {
		return nil, err
	}
	limit := int64(queryJSONMax)
	if entry.Name() == queryJournalFile {
		limit = queryDBMax
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("query fixture %s exceeds its size limit", entry.Name())
	}
	return os.ReadFile(filepath.Join(dir, entry.Name()))
}

func queryVerifyManifest(files map[string][]byte) error {
	var manifest queryFixtureManifest
	raw := files[queryManifestFile]
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	if manifest.SchemaVersion != 1 || manifest.Suite != querySuite ||
		manifest.ReferenceRevision != referenceRevision || manifest.LockfileSHA256 != referenceLock {
		return errors.New("query fixture manifest identity differs")
	}
	canonical, err := queryManifestBytes(manifest)
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, canonical) {
		return errors.New("query fixture manifest is not canonical")
	}
	if len(manifest.Files) != len(queryFixtureFiles())-1 {
		return errors.New("query fixture manifest files differ")
	}
	for _, name := range []string{queryCasesFile, queryJournalFile} {
		if manifest.Files[name] != digest(files[name]) {
			return fmt.Errorf("query fixture %s digest differs", name)
		}
	}
	if manifest.Generation != queryGeneration(manifest.Files) {
		return errors.New("query fixture generation digest differs")
	}
	return nil
}

func queryReadRows(ctx context.Context, path string) ([]queryFixtureRow, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open(driverName, sqlitefile.FileURI(absolute, url.Values{uriMode: {"ro"}, "immutable": {"1"}}))
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	if schemaErr := checkSchema(ctx, db); schemaErr != nil {
		return nil, schemaErr
	}
	rows, err := db.QueryContext(ctx, `SELECT rowid, id, trace_id, actor, actor_type, agent_role, runner_kind,
		action_type, target, payload, prompt_tokens, completion_tokens, cost_usd, CAST(timestamp AS TEXT)
		FROM activity ORDER BY rowid`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var result []queryFixtureRow
	for rows.Next() {
		var row queryFixtureRow
		var rowID int
		err = rows.Scan(&rowID, &row.ID, &row.TraceID, &row.Actor, &row.ActorType, &row.Role, &row.Runner,
			&row.Action, &row.Target, &row.Payload, &row.PromptTokens, &row.CompletionTokens, &row.Cost, &row.Timestamp)
		if err != nil {
			return nil, err
		}
		if rowID != len(result)+1 {
			return nil, fmt.Errorf("query fixture rowid %d is out of sequence", rowID)
		}
		result = append(result, row)
	}
	return result, rows.Err()
}

func queryWantRows() []queryFixtureRow {
	long := strings.Repeat("x", queryLongTarget)
	return []queryFixtureRow{
		{
			ID: "q1", TraceID: "shared", Actor: "alpha", Action: "request.created", Target: new("a"),
			Payload: "{}", Cost: new(0.0), Timestamp: queryTime + ".001Z",
		},
		{
			ID: "q2", TraceID: "shared", Actor: "beta", Role: new(""), Action: "request.completed", Target: new("a=b"),
			Payload: "{}", Cost: new(0.0078125), Timestamp: queryTime + ".001Z",
		},
		{
			ID: "q3", TraceID: "other", Actor: "beta", Role: new("planner"), Action: "plan.approved",
			Payload: "{}", Timestamp: queryTime + ".002Z",
		},
		{
			ID: "q4", TraceID: "other", Actor: "alpha", Action: "daemon.ready", Target: new(long + "🌱z"),
			Payload: "{\"note\":\"café\u2028\u2029\"}", Cost: new(0.0125), Timestamp: queryTime + ".003Z",
		},
		{
			ID: "q5", TraceID: "different", Actor: "beta", Action: "request.failed", Target: new(long + "\x1b[31mXY"),
			Payload: "{}", Cost: new(0.0), Timestamp: queryTime + ".003Z",
		},
		{
			ID: "q6", TraceID: "legacy", Actor: "alpha", Action: "legacy.clock", Target: new("legacy"),
			Payload: "{}", Cost: new(0.0), Timestamp: queryLegacyTime,
		},
	}
}

func queryWantCells() map[string][]string {
	long := strings.Repeat("x", queryLongTarget)
	return map[string][]string{
		"q1": {queryTime + ".001Z", "request.created", "alpha", "shared", "a", "-"},
		"q2": {queryTime + ".001Z", "request.completed", "beta", "shared", "a=b", "$0.007813"},
		"q3": {queryTime + ".002Z", "plan.approved", "planner", "other", "-", "-"},
		"q4": {queryTime + ".003Z", "daemon.ready", "alpha", "other", long + "🌱", "$0.012500"},
		"q5": {queryTime + ".003Z", "request.failed", "beta", "differen", long + "X", "-"},
		"q6": {queryLegacyTime, "legacy.clock", "alpha", "legacy", "legacy", "-"},
	}
}

func queryTableOrder() map[string][]string {
	return map[string][]string{
		"list.default":            {"q5", "q4", "q3", "q2", "q1", "q6"},
		"list.limit-2":            {"q5", "q4"},
		"list.trace-tie":          {"q2", "q1"},
		"list.trace-tie-limit":    {"q2"},
		"list.action":             {"q1"},
		"list.bare":               {"q1"},
		"list.actor":              {"q4", "q1", "q6"},
		"list.target":             {"q1"},
		"list.and":                {"q2"},
		"list.repeat":             {"q2", "q1"},
		"list.extra-equals":       {"q1"},
		"list.filter-first":       {"q5", "q3", "q2"},
		"list.standalone-first":   {"q5", "q3", "q2"},
		"list.render-divergences": {"q5", "q4", "q3", "q2", "q1", "q6"},
	}
}

func queryExpectedArgv() map[string][]string {
	return map[string][]string{
		"list.default":            {"log", "list"},
		"list.limit-2":            {"log", "list", "--limit", "2"},
		"list.trace-tie":          {"log", "list", "--filter", "trace_id=shared"},
		"list.trace-tie-limit":    {"log", "list", "--filter", "trace_id=shared", "--limit", "1"},
		"list.action":             {"log", "list", "--filter", "action_type=request.created"},
		"list.bare":               {"log", "list", "--filter", "request.created"},
		"list.actor":              {"log", "list", "--actor", "alpha"},
		"list.target":             {"log", "list", "--target", "a"},
		"list.and":                {"log", "list", "--filter", "trace_id=shared", "--filter", "actor=beta"},
		"list.repeat":             {"log", "list", "--filter", "trace_id=other", "--filter", "trace_id=shared"},
		"list.extra-equals":       {"log", "list", "--filter", "target=a=b"},
		"list.filter-first":       {"log", "list", "--filter", "actor=beta", "--actor", "alpha"},
		"list.standalone-first":   {"log", "list", "--actor", "alpha", "--filter", "actor=beta"},
		"list.none-json":          {"log", "list", "--filter", "trace_id=absent", "-o", "json"},
		"list.ascii-json":         {"log", "list", "--filter", "action_type=request.created", "-o", "json"},
		"list.unicode-json":       {"log", "list", "--filter", "action_type=daemon.ready", "-o", "json"},
		"list.render-divergences": {"log", "list"},
		"wait.rowid": {
			"log", "wait", "--event", "request.completed", "--since-rowid", "1", "--timeout", "1",
		},
		"wait.equal-rowid": {
			"log", "wait", "--event", "request.completed", "--since-rowid", "2", "--timeout", "1",
		},
		"wait.timestamp": {
			"log", "wait", "--event", "plan.approved", "--since", queryTime + ".001Z", "--timeout", "1",
		},
		"wait.both": {
			"log", "wait", "--event", "request.completed", "--since", queryTime + ".003Z",
			"--since-rowid", "1", "--timeout", "1",
		},
		"wait.two-events": {
			"log", "wait", "--event", "request.completed", "--event", "daemon.ready",
			"--since-rowid", "2", "--timeout", "1", "-o", "jsonl",
		},
		"wait.earliest": {
			"log", "wait", "--event", "request.completed", "--event", "request.created",
			"--since-rowid", "0", "--timeout", "1",
		},
		"wait.timeout": {"log", "wait", "--event", "absent.event", "--since-rowid", "0", "--timeout", "1"},
		"wait.legacy-timestamp": {
			"log", "wait", "--event", "legacy.clock", "--since", "2026-01-01T00:30:00.000Z", "--timeout", "1",
		},
	}
}

func queryExpectedDifferences() map[string][]string {
	const tie = "rowid-descending-ties"
	const render = "go-table-cells"
	return map[string][]string{
		"list.default":            {tie, render},
		"list.limit-2":            {tie, render},
		"list.trace-tie":          {tie, render},
		"list.trace-tie-limit":    {tie, render},
		"list.action":             {},
		"list.bare":               {},
		"list.actor":              {render},
		"list.target":             {},
		"list.and":                {render},
		"list.repeat":             {tie, render},
		"list.extra-equals":       {},
		"list.filter-first":       {render},
		"list.standalone-first":   {render},
		"list.none-json":          {},
		"list.ascii-json":         {},
		"list.unicode-json":       {},
		"list.render-divergences": {tie, render},
		"wait.rowid":              {},
		"wait.equal-rowid":        {},
		"wait.timestamp":          {},
		"wait.both":               {},
		"wait.two-events":         {},
		"wait.earliest":           {},
		"wait.timeout":            {},
		"wait.legacy-timestamp":   {"sqlite-default-utc-timestamp"},
	}
}

func queryPinnedCells() map[string][]string {
	long := strings.Repeat("x", queryLongTarget)
	return map[string][]string{
		"q1": {queryTime + ".001Z", "request.created", "alpha", "shared", "a", "-"},
		"q2": {queryTime + ".001Z", "request.completed", "-", "shared", "a=b", "$0.007813"},
		"q3": {queryTime + ".002Z", "plan.approved", "planner", "other", "-", "-"},
		"q4": {queryTime + ".003Z", "daemon.ready", "alpha", "other", long + "\ufffd", "$0.012500"},
		"q5": {queryTime + ".003Z", "request.failed", "beta", "differen", long, "-"},
		"q6": {queryLegacyTime, "legacy.clock", "alpha", "legacy", "legacy", "-"},
	}
}

func queryTableStarts(header string) (starts []int) {
	names := []string{"Timestamp", "Action", "Agent", "Trace", "Target", "Cost"}
	starts = make([]int, len(names))
	for index, name := range names {
		starts[index] = strings.Index(header, name)
	}
	return starts
}

func queryTableCells(header, line string) []string {
	starts := queryTableStarts(header)
	cells := make([]string, len(starts))
	rest := line
	for index := range starts {
		width := 0
		if index+1 < len(starts) {
			width = starts[index+1] - starts[index]
		}
		if width <= 0 {
			cells[index] = strings.TrimSpace(rest)
			continue
		}
		cell, remaining := queryTakeUnits(rest, width)
		cells[index] = strings.TrimSpace(cell)
		rest = remaining
	}
	return cells
}

func queryTakeUnits(text string, units int) (cell, rest string) {
	count := 0
	for index := 0; index < len(text); {
		if count == units {
			return text[:index], text[index:]
		}
		char, size := utf8.DecodeRuneInString(text[index:])
		width := 1
		if char > 0xffff {
			width = 2
		}
		count += width
		index += size
	}
	return text, ""
}

func queryVerifyTable(item queryRecordedCase, order []string) error {
	cells := queryWantCells()
	want := make([][]string, 0, len(order))
	for _, id := range order {
		want = append(want, cells[id])
	}
	if item.Go.Kind != queryTableKind || !reflect.DeepEqual(item.Go.Cells, want) ||
		item.Go.RowIDs != nil || item.Go.Output != nil {
		return errors.New("Go table expectation differs")
	}
	if item.Pinned.ExitCode != 0 || item.Pinned.Stderr != "" || !strings.HasSuffix(item.Pinned.Stdout, "\n") {
		return errors.New("pinned table capture failed")
	}
	return queryVerifyPinnedTable(item, order)
}

func queryVerifyPinnedTable(item queryRecordedCase, order []string) error {
	switch item.ID {
	case "list.trace-tie", "list.repeat":
		order = []string{"q1", "q2"}
	case "list.trace-tie-limit":
		order = []string{"q1"}
	}
	lines := strings.Split(strings.TrimSuffix(item.Pinned.Stdout, "\n"), "\n")
	if len(lines) != len(order)+1 || !strings.HasPrefix(lines[0], "Timestamp") {
		return errors.New("pinned table row count or header differs")
	}
	pinned := queryPinnedCells()
	for index, id := range order {
		got := queryTableCells(lines[0], lines[index+1])
		if want := pinned[id]; !slices.Equal(got, want) {
			return fmt.Errorf("pinned table row %d differs: got %q, want %q", index+1, got, want)
		}
	}
	return nil
}

func queryVerifyJSON(item queryRecordedCase, kind string, rows []queryFixtureRow) error {
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	if item.Go.Kind != kind || !reflect.DeepEqual(item.Go.RowIDs, ids) ||
		item.Go.Cells != nil || item.Go.Output != nil {
		return errors.New("Go JSON expectation differs")
	}
	if item.Pinned.ExitCode != 0 || item.Pinned.Stderr != "" {
		return errors.New("pinned JSON capture failed")
	}
	return queryVerifyPinnedJSON([]byte(item.Pinned.Stdout), kind, rows)
}

func queryVerifyPinnedJSON(raw []byte, kind string, rows []queryFixtureRow) error {
	var decoded []queryFixtureRow
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	if !bytes.HasSuffix(raw, []byte("\n")) || !reflect.DeepEqual(decoded, rows) {
		return errors.New("pinned JSON values differ")
	}
	var objects []map[string]json.RawMessage
	if err := json.Unmarshal(raw, &objects); err != nil {
		return err
	}
	for _, object := range objects {
		if len(object) != queryColumnCount {
			return errors.New("pinned JSON field set differs")
		}
	}
	if kind == queryJSONBytes {
		want, err := json.MarshalIndent(rows, "", queryIndent)
		if err != nil {
			return err
		}
		if !bytes.Equal(raw, append(want, '\n')) {
			return errors.New("pinned JSON bytes differ")
		}
	}
	return nil
}

func queryWaitText(action string) queryOutput {
	return queryOutput{Stdout: "Journal event present: " + action + "\n"}
}

func queryWaitTimeout(action string) queryOutput {
	return queryOutput{
		Stderr:   "Timeout after 1s waiting for journal event: " + action + "\n",
		ExitCode: queryTimeoutExit,
	}
}

func queryWaitOutputs() map[string]queryOutput {
	return map[string]queryOutput{
		"wait.rowid":            queryWaitText("request.completed"),
		"wait.equal-rowid":      queryWaitTimeout("request.completed"),
		"wait.timestamp":        queryWaitText("plan.approved"),
		"wait.both":             queryWaitText("request.completed"),
		"wait.two-events":       {Stdout: "{\"type\":\"journal.event\",\"action_type\":\"daemon.ready\"}\n"},
		"wait.earliest":         queryWaitText("request.created"),
		"wait.timeout":          queryWaitTimeout("absent.event"),
		"wait.legacy-timestamp": queryWaitText("legacy.clock"),
	}
}

func queryVerifyWait(item queryRecordedCase, want queryOutput) error {
	pinned := want
	if item.ID == "wait.legacy-timestamp" {
		pinned = queryWaitTimeout("legacy.clock")
	}
	if item.Go.Kind != queryWaitKind || item.Go.Output == nil || *item.Go.Output != want ||
		item.Go.RowIDs != nil || item.Go.Cells != nil {
		return errors.New("Go wait expectation differs")
	}
	if item.Pinned != pinned {
		return errors.New("pinned wait output differs")
	}
	return nil
}

func queryVerifyCase(item queryRecordedCase, rows []queryFixtureRow) error {
	wantArgv, ok := queryExpectedArgv()[item.ID]
	if !ok || !slices.Equal(item.Argv, wantArgv) {
		return errors.New("query case argv differs")
	}
	wantDiff, ok := queryExpectedDifferences()[item.ID]
	if !ok || !slices.Equal(item.Differences, wantDiff) {
		return errors.New("query case differences differ")
	}
	if order, ok := queryTableOrder()[item.ID]; ok {
		return queryVerifyTable(item, order)
	}
	if output, ok := queryWaitOutputs()[item.ID]; ok {
		return queryVerifyWait(item, output)
	}
	switch item.ID {
	case "list.none-json":
		return queryVerifyJSON(item, queryJSONBytes, []queryFixtureRow{})
	case "list.ascii-json":
		return queryVerifyJSON(item, queryJSONBytes, rows[:1])
	case "list.unicode-json":
		return queryVerifyJSON(item, queryJSONValues, rows[3:4])
	default:
		return errors.New("unknown query case")
	}
}

func queryVerifyCases(raw []byte, rows []queryFixtureRow) error {
	if err := queryRejectDuplicateKeys(raw); err != nil {
		return err
	}
	var cases []queryRecordedCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		return err
	}
	wantIDs := []string{
		"list.default", "list.limit-2", "list.trace-tie", "list.trace-tie-limit", "list.action", "list.bare",
		"list.actor", "list.target", "list.and", "list.repeat", "list.extra-equals", "list.filter-first",
		"list.standalone-first", "list.none-json", "list.ascii-json", "list.unicode-json", "list.render-divergences",
		"wait.rowid", "wait.equal-rowid", "wait.timestamp", "wait.both", "wait.two-events", "wait.earliest",
		"wait.timeout", "wait.legacy-timestamp",
	}
	if len(cases) != len(wantIDs) {
		return errors.New("query case set differs")
	}
	for i, item := range cases {
		if item.ID != wantIDs[i] {
			return fmt.Errorf("query case set differs at %q, want %q", item.ID, wantIDs[i])
		}
		if err := queryVerifyCase(item, rows); err != nil {
			return fmt.Errorf("%s: %w", item.ID, err)
		}
	}
	return nil
}

type queryKeyFrame struct {
	object    bool
	seen      map[string]bool
	expectKey bool
}

func queryRejectDuplicateKeys(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var stack []*queryKeyFrame
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		stack, err = queryRejectToken(stack, token)
		if err != nil {
			return err
		}
	}
}

func queryRejectToken(stack []*queryKeyFrame, token json.Token) ([]*queryKeyFrame, error) {
	if delim, ok := token.(json.Delim); ok {
		return queryKeyDelimiter(stack, delim), nil
	}
	key, isString := token.(string)
	if !isString || len(stack) == 0 {
		queryRejectParentObject(stack)
		return stack, nil
	}
	frame := stack[len(stack)-1]
	if !frame.object || !frame.expectKey {
		if frame.object {
			frame.expectKey = true
		}
		return stack, nil
	}
	if frame.seen[key] {
		return stack, fmt.Errorf("duplicate key %q", key)
	}
	frame.seen[key] = true
	frame.expectKey = false
	return stack, nil
}

func queryKeyDelimiter(stack []*queryKeyFrame, delim json.Delim) []*queryKeyFrame {
	switch delim {
	case '{':
		return append(stack, &queryKeyFrame{object: true, seen: map[string]bool{}, expectKey: true})
	case '[':
		return append(stack, &queryKeyFrame{})
	default:
		stack = stack[:len(stack)-1]
		queryRejectParentObject(stack)
		return stack
	}
}

func queryRejectParentObject(stack []*queryKeyFrame) {
	if len(stack) == 0 {
		return
	}
	if frame := stack[len(stack)-1]; frame.object {
		frame.expectKey = true
	}
}

func verifyJournalQueryFixture(ctx context.Context, dir string) error {
	files, err := queryReadFiles(dir)
	if err != nil {
		return err
	}
	if manifestErr := queryVerifyManifest(files); manifestErr != nil {
		return manifestErr
	}
	rows, err := queryReadRows(ctx, filepath.Join(dir, queryJournalFile))
	if err != nil {
		return err
	}
	want := queryWantRows()
	if !reflect.DeepEqual(rows, want) {
		return errors.New("query fixture row values differ")
	}
	return queryVerifyCases(files[queryCasesFile], want)
}

func refreshQueryDigests(t *testing.T, dir, name string) {
	t.Helper()
	var manifest queryFixtureManifest
	path := filepath.Join(dir, queryManifestFile)
	if err := readJSON(path, &manifest); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	manifest.Files[name] = digest(data)
	manifest.Generation = queryGeneration(manifest.Files)
	raw, err := queryManifestBytes(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func changeQueryCase(t *testing.T, dir, id string, change func(*queryRecordedCase)) {
	t.Helper()
	path := filepath.Join(dir, queryCasesFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var cases []queryRecordedCase
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for index := range cases {
		if cases[index].ID != id {
			continue
		}
		change(&cases[index])
		updated, err := json.MarshalIndent(cases, "", queryIndent)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(path, append(updated, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
		refreshQueryDigests(t, dir, queryCasesFile)
		return
	}
	t.Fatalf("query case %s is missing", id)
}

func queryFixtureFileCases() map[string]tamperCase {
	modify := func(name, old, updated string, refresh bool) func(*testing.T, string) {
		return func(t *testing.T, dir string) {
			t.Helper()
			replaceInFile(t, filepath.Join(dir, name), old, updated)
			if refresh {
				refreshQueryDigests(t, dir, name)
			}
		}
	}
	return map[string]tamperCase{
		"changed bytes":    {modify(queryCasesFile, "list.default", "list.changed", false), "digest differs"},
		"changed case ID":  {modify(queryCasesFile, "list.default", "list.changed", true), "case set differs"},
		"duplicate ID":     {modify(queryCasesFile, "list.default", "list.limit-2", true), "case set differs"},
		"changed expected": {modify(queryCasesFile, "$0.007813", "$0.007812", true), "Go table expectation differs"},
		"wrong revision":   {modify(queryManifestFile, referenceRevision, "wrong", false), "manifest identity differs"},
		"wrong lockfile":   {modify(queryManifestFile, referenceLock, "wrong", false), "manifest identity differs"},
		"wrong generation": {
			modify(queryManifestFile, `"generation": "`, `"generation": "0`, false),
			"generation digest differs",
		},
		"wrong version": {
			modify(queryManifestFile, `"schema_version": 1`, `"schema_version": 2`, false),
			"manifest identity differs",
		},
		"escaping path": {modify(queryManifestFile, queryCasesFile, "../"+queryCasesFile, false), "digest differs"},
		"absolute path": {modify(queryManifestFile, queryCasesFile, "/"+queryCasesFile, false), "digest differs"},
		"changed argv": {
			func(t *testing.T, dir string) {
				t.Helper()
				changeQueryCase(t, dir, "list.actor", func(item *queryRecordedCase) {
					item.Argv = []string{"log", "list", "--actor", "beta"}
				})
			},
			"query case argv differs",
		},
		"changed differences": {
			func(t *testing.T, dir string) {
				t.Helper()
				changeQueryCase(t, dir, "list.default", func(item *queryRecordedCase) {
					item.Differences = []string{"rowid-descending-ties"}
				})
			},
			"query case differences differ",
		},
		"changed pinned cell": {
			func(t *testing.T, dir string) {
				t.Helper()
				changeQueryCase(t, dir, "list.actor", func(item *queryRecordedCase) {
					item.Pinned.Stdout = strings.Replace(item.Pinned.Stdout, "$0.012500", "$0.012499", 1)
				})
			},
			"pinned table row",
		},
		"duplicate key": {
			func(t *testing.T, dir string) {
				t.Helper()
				changeQueryCase(t, dir, "list.actor", func(*queryRecordedCase) {})
				replaceInFile(t, filepath.Join(dir, queryCasesFile),
					`"id": "list.actor"`, `"id": "list.actor",`+"\n"+`    "id": "list.actor"`)
				refreshQueryDigests(t, dir, queryCasesFile)
			},
			"duplicate key",
		},
	}
}

func queryFixturePathCases() map[string]tamperCase {
	return map[string]tamperCase{
		"changed row": {func(t *testing.T, dir string) {
			t.Helper()
			changeJournalPayload(t, filepath.Join(dir, queryJournalFile))
			refreshQueryDigests(t, dir, queryJournalFile)
		}, "row values differ"},
		"missing file": {func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Remove(filepath.Join(dir, queryJournalFile)); err != nil {
				t.Fatal(err)
			}
		}, "file set differs"},
		"extra file": {func(t *testing.T, dir string) {
			t.Helper()
			if err := os.WriteFile(filepath.Join(dir, "extra.json"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}, "file set differs"},
		"oversized file": {func(t *testing.T, dir string) {
			t.Helper()
			if err := os.Truncate(filepath.Join(dir, queryCasesFile), queryJSONMax+1); err != nil {
				t.Fatal(err)
			}
		}, "exceeds its size limit"},
		"linked file": {func(t *testing.T, dir string) {
			t.Helper()
			link := filepath.Join(dir, queryManifestFile)
			if err := os.Remove(link); err != nil {
				t.Fatal(err)
			}
			target, err := filepath.Abs(filepath.Join(queryFixtureDir(), queryManifestFile))
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
		}, "file set differs"},
	}
}

func TestJournalQueryReferenceAuthenticatesCases(t *testing.T) {
	dir := queryFixtureDir()
	if err := verifyJournalQueryFixture(t.Context(), dir); err != nil {
		t.Fatal(err)
	}
	cases := queryFixtureFileCases()
	maps.Copy(cases, queryFixturePathCases())
	for name, item := range cases {
		t.Run(name, func(t *testing.T) {
			copyDir := t.TempDir()
			if err := os.CopyFS(copyDir, os.DirFS(dir)); err != nil {
				t.Fatal(err)
			}
			item.change(t, copyDir)
			err := verifyJournalQueryFixture(t.Context(), copyDir)
			if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatalf("got %v, want %q", err, item.want)
			}
		})
	}
}
