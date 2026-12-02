package configstore

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	configKey          = "guardrail.screen_timeout_ms"
	utf8Store          = "UTF-8"
	oracleDefault      = 10_000
	oracleFirst        = 1_500
	oracleSecond       = 2_500
	oracleHistoryLimit = 50
	oracleUnbounded    = 1001
	oracleSeedCount    = 267
	oracleSeedID       = 4
	oracleGet          = "get"
	oracleHistory      = "history"
	oracleUnknownExit  = 3
	oracleFailureExit  = 1
	oracleStartupLine  = "[ConfigService] Created default configuration file <fixture-root>/exa.config.toml\n"
)

type oracleSpec struct {
	id        string
	key       string
	encoding  string
	pinnedGet string
	values    []*string
	seeded    bool
	get       *oracleResult
	history   *oracleResult
	decisions []string
}

func oracleSpecs() []oracleSpec {
	specs := []oracleSpec{
		getSpec("no-row", oracleDefault, nil, false),
		getSpec("init", oracleDefault, []*string{nil}, true),
		getSpec("set-first", oracleFirst, []*string{nil, new("1500")}, true),
		getSpec("set-second", oracleSecond, []*string{nil, new("1500"), new("2500")}, true),
		getSpec("unset", oracleDefault, []*string{nil, new("1500"), new("2500"), nil}, true),
		getSpec("rollback", oracleFirst, []*string{nil, new("1500"), new("2500"), nil, new("1500")}, true),
	}
	specs = append(specs, invalidSpecs()...)
	return append(specs, specialSpecs()...)
}

func getSpec(id string, expected int, values []*string, seeded bool) oracleSpec {
	return oracleSpec{
		id: id, encoding: utf8Store, key: configKey, pinnedGet: strconv.Itoa(expected),
		values: values, seeded: seeded, get: &oracleResult{Value: new(expected)}, history: normalHistory(),
	}
}

func normalHistory() *oracleResult {
	return &oracleResult{Limit: new(oracleHistoryLimit)}
}

func refusal(code int, diagnostic string) *oracleResult {
	return &oracleResult{ExitCode: code, Stderr: diagnostic + "\n"}
}

func invalidSpecs() []oracleSpec {
	specs := []struct{ id, raw, pinned string }{
		{"below-min", "99", "99"},
		{"above-max", "60001", "60001"},
		{"empty", "", "0"},
		{"hex", "0x9C4", "2500"},
		{"underscore", "2_500", `"2_500"`},
		{"hex-float", "0x9C4p0", `"0x9C4p0"`},
		{"fraction", "1000.5", "1000.5"},
		{"text", "bad", `"bad"`},
	}
	var cases []oracleSpec
	all := make([]*string, 0, len(specs))
	for _, item := range specs {
		category := "not_a_number"
		if item.id == "below-min" || item.id == "above-max" {
			category = "out_of_range"
		}
		raw := new(item.raw)
		cases = append(cases, oracleSpec{
			id: item.id, encoding: utf8Store, key: configKey, pinnedGet: item.pinned,
			values:    []*string{raw},
			get:       refusal(oracleFailureExit, "config value error: "+category),
			history:   normalHistory(),
			decisions: []string{"D-254-2", "D-254-4"},
		})
		all = append(all, raw)
	}
	return append(cases, oracleSpec{
		id: "malformed-history", encoding: utf8Store, key: configKey,
		values: all, history: normalHistory(), decisions: []string{"D-254-3"},
	})
}

func specialSpecs() []oracleSpec {
	unknown := refusal(oracleUnknownExit, "config key not found")
	missing := refusal(oracleFailureExit, "config error: read_missing")
	root := refusal(oracleFailureExit, "config error: root_invalid")
	schema := refusal(oracleFailureExit, "config store error: schema_refused")
	sequence := make([]*string, oracleUnbounded)
	for index := range sequence {
		sequence[index] = new(strconv.Itoa(index + 1))
	}
	historyDisplay := strings.Join([]string{
		"ID  Value               Source  Created",
		"4   first second third  cli     2026-01-01 00:00:04",
		"3   -                   cli     2026-01-01 00:00:03",
		"2   -                   cli     2026-01-01 00:00:02",
		"1   -                   cli     2026-01-01 00:00:01",
		"",
	}, "\n")
	return []oracleSpec{
		{
			id: "missing-startup", key: configKey, pinnedGet: "10000", get: missing, history: missing,
			decisions: []string{"D-254-7", "D-254-8"},
		},
		{
			id: "missing-store", key: configKey, pinnedGet: "10000", get: &oracleResult{Value: new(oracleDefault)},
			history:   &oracleResult{Limit: new(oracleHistoryLimit), Table: "ID  Value  Source  Created\n"},
			decisions: []string{"D-254-8"},
		},
		{
			id: "empty-root", key: configKey, encoding: utf8Store, pinnedGet: "1500", values: []*string{new("1500")},
			get: root, history: root, decisions: []string{"D-254-8"},
		},
		{
			id: "get-unregistered-existing", key: "phase254.unregistered_present",
			encoding: utf8Store, pinnedGet: `"stored"`,
			values: []*string{new("stored")}, get: unknown, decisions: []string{"D-254-1"},
		},
		{
			id: "history-unregistered-absent", key: "phase254.unregistered_absent", encoding: utf8Store,
			history: unknown, decisions: []string{"D-254-1"},
		},
		{
			id: "history-limit", key: configKey, encoding: utf8Store, values: sequence,
			history: normalHistory(), decisions: []string{"D-254-3", "D-254-9"},
		},
		{
			id: "history-cells", key: configKey, encoding: utf8Store,
			values:    []*string{nil, new(""), new("-"), new("first\tsecond\n\x1b[31mthird\x1b[0m")},
			history:   &oracleResult{Limit: new(oracleHistoryLimit), Table: historyDisplay},
			decisions: []string{"D-254-3", "D-254-9"},
		},
		{
			id: "encoding-utf16le", key: configKey, encoding: "UTF-16le", pinnedGet: `"漢字"`,
			values: []*string{new("漢字")}, get: schema, history: schema, decisions: []string{"D-254-9"},
		},
		{
			id: "encoding-utf16be", key: configKey, encoding: "UTF-16be", pinnedGet: `"漢字"`,
			values: []*string{new("漢字")}, get: schema, history: schema, decisions: []string{"D-254-9"},
		},
	}
}

func checkOracleValues(t *testing.T, item oracleCase, want oracleSpec) {
	t.Helper()
	if item.Key != want.key || !reflect.DeepEqual(item.Go.Get, want.get) ||
		!reflect.DeepEqual(item.Go.History, want.history) || !slices.Equal(item.Decisions, want.decisions) {
		t.Fatal("key, authored Go results or decision IDs differ")
	}
	if want.encoding != "" {
		checkOracleDDL(t, item.Tables)
	}
	rows := checkOracleRows(t, item.Rows, want)
	checkOracleCommands(t, item.Commands, want, rows)
}

func checkOracleDDL(t *testing.T, tables []oracleTable) {
	t.Helper()
	want := []oracleTable{
		{
			"config_locked_keys",
			"CREATE TABLE config_locked_keys ( key TEXT PRIMARY KEY, " +
				"locked_at TEXT NOT NULL DEFAULT (datetime('now')), locked_by TEXT NOT NULL, reason TEXT )",
		},
		{
			"config_mcp_blocklist",
			"CREATE TABLE config_mcp_blocklist ( id INTEGER PRIMARY KEY AUTOINCREMENT, agent_role TEXT, " +
				"key_pattern TEXT NOT NULL, created_at TEXT NOT NULL DEFAULT (datetime('now')), reason TEXT, " +
				"UNIQUE (agent_role, key_pattern) )",
		},
		{
			"config_overrides",
			"CREATE TABLE config_overrides ( id INTEGER PRIMARY KEY AUTOINCREMENT, key TEXT NOT NULL, " +
				"value TEXT, source TEXT NOT NULL DEFAULT 'cli', swap_class TEXT NOT NULL DEFAULT 'hot', " +
				"created_at TEXT NOT NULL DEFAULT (datetime('now')) )",
		},
	}
	for index, table := range tables {
		tables[index].SQL = strings.Join(strings.Fields(table.SQL), " ")
	}
	if !slices.Equal(tables, want) {
		t.Fatalf("unexpected pinned config schema: %+v", tables)
	}
}

func checkOracleRows(t *testing.T, rows []oracleRow, want oracleSpec) []oracleRow {
	t.Helper()
	count := len(want.values)
	if want.seeded {
		count = oracleSeedCount + (count-1)*2
	}
	if len(rows) != count {
		t.Fatalf("row count = %d, want %d", len(rows), count)
	}
	selected := orderedRows(t, rows, want.key)
	if len(selected) != len(want.values) {
		t.Fatalf("selected row count = %d, want %d", len(selected), len(want.values))
	}
	for index, row := range selected {
		if !reflect.DeepEqual(row.Value, want.values[index]) || row.ID != expectedOracleID(want.seeded, index) ||
			row.Source != expectedOracleSource(want, index) {
			t.Fatalf("unexpected selected row %d: %+v", index, row)
		}
	}
	slices.Reverse(selected)
	return selected
}

func orderedRows(t *testing.T, rows []oracleRow, key string) []oracleRow {
	t.Helper()
	start := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	var selected []oracleRow
	checksumInput := ""
	for index, row := range rows {
		if row.ID != index+1 || row.SwapClass != "hot" ||
			row.CreatedAt != start.Add(time.Duration(row.ID)*time.Second).Format(time.DateTime) {
			t.Fatalf("unreproducible row metadata at %d: %+v", index, row)
		}
		switch row.Key {
		case key:
			row.Key = ""
			selected = append(selected, row)
			checksumInput = ""
			if row.Value != nil {
				checksumInput = key + "||" + *row.Value
			}
		case "_checksum":
			checkOracleChecksum(t, row, checksumInput)
		default:
			if row.Source != "init" || row.Value != nil {
				t.Fatalf("unexpected seed row %d", row.ID)
			}
		}
	}
	return selected
}

func checkOracleChecksum(t *testing.T, row oracleRow, input string) {
	t.Helper()
	if row.Source != "integrity" || row.Value == nil || *row.Value != oracleDigest([]byte(input)) {
		t.Fatalf("pinned checksum row %d differs", row.ID)
	}
}

func expectedOracleID(seeded bool, index int) int {
	if !seeded {
		return index + 1
	}
	if index == 0 {
		return oracleSeedID
	}
	return oracleSeedCount + index*2 - 1
}

func expectedOracleSource(want oracleSpec, index int) string {
	switch {
	case want.seeded && index == 0:
		return "init"
	case want.id == "rollback" && index == len(want.values)-1:
		return "rollback"
	default:
		return "cli"
	}
}

func checkOracleCommands(t *testing.T, commands []oracleCommand, want oracleSpec, rows []oracleRow) {
	t.Helper()
	var argv [][]string
	for _, verb := range []struct {
		name    string
		outcome *oracleResult
	}{{oracleGet, want.get}, {oracleHistory, want.history}} {
		if verb.outcome != nil {
			argv = append(argv, []string{"config", verb.name, want.key},
				[]string{"config", verb.name, want.key, "-o", "json"})
		}
	}
	if len(commands) != len(argv) {
		t.Fatalf("invocation count = %d, want %d", len(commands), len(argv))
	}
	for index, command := range commands {
		checkOracleInvocation(t, command, argv[index], want, rows)
	}
}

func checkOracleInvocation(t *testing.T, command oracleCommand, argv []string, want oracleSpec, rows []oracleRow) {
	t.Helper()
	if !slices.Equal(command.Argv, argv) || command.ExitCode != 0 ||
		command.Before != (filePresence{want.id != "missing-startup", want.encoding != ""}) ||
		command.After != (filePresence{true, true}) || (want.encoding != "" && command.Stderr != "") {
		t.Fatalf("unexpected pinned invocation or file observations: %v", argv)
	}
	output := command.Stdout
	if want.id == "missing-startup" {
		var ok bool
		if output, ok = strings.CutPrefix(output, oracleStartupLine); !ok {
			t.Fatal("pinned startup creation diagnostic missing")
		}
	}
	machine := slices.Contains(command.Argv, "json")
	if command.Argv[1] == oracleGet {
		checkPinnedGet(t, output, machine, want)
	} else {
		checkPinnedHistory(t, output, machine, rows, want.id)
	}
}

func checkPinnedGet(t *testing.T, output string, machine bool, want oracleSpec) {
	t.Helper()
	if !machine {
		text := want.pinnedGet
		if strings.HasPrefix(text, "\"") {
			var err error
			if text, err = strconv.Unquote(text); err != nil {
				t.Fatal(err)
			}
		}
		if output != text+"\n" {
			t.Fatalf("unexpected pinned text: %q, want %q", output, text+"\n")
		}
		return
	}
	var result struct {
		Path    string         `json:"path"`
		Value   jsontext.Value `json:"value"`
		Profile jsontext.Value `json:"profile"`
	}
	if err := json.Unmarshal([]byte(output), &result, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	if result.Path != want.key || string(result.Profile) != "null" || string(result.Value) != want.pinnedGet {
		t.Fatalf("unexpected pinned get JSON: %s", output)
	}
}

func checkPinnedHistory(t *testing.T, output string, machine bool, rows []oracleRow, id string) {
	t.Helper()
	if machine {
		var got []oracleRow
		if err := json.Unmarshal([]byte(output), &got, json.RejectUnknownMembers(true)); err != nil {
			t.Fatal(err)
		}
		if !slices.EqualFunc(got, rows, func(a, b oracleRow) bool { return reflect.DeepEqual(a, b) }) {
			t.Fatal("pinned JSON history differs from the independently checked rows")
		}
		return
	}
	first, _, _ := strings.Cut(output, "\n")
	if !slices.Equal(strings.Fields(first), []string{"ID", "Value", "Source", "Created"}) {
		t.Fatalf("pinned history table header differs: %q", first)
	}
	lineCount := len(rows) + 1
	if id == "history-cells" {
		lineCount++
		if !strings.Contains(output, "\t") {
			t.Fatal("pinned history table did not keep its tab")
		}
	}
	if strings.Count(output, "\n") != lineCount {
		t.Fatalf("pinned history table line count differs for %s", id)
	}
}
