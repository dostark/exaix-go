package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const foldDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func foldStateRow(state string) string {
	return `{"version":1,"type":"factory.run.state_changed","record_id":"run-1",` +
		`"content_digest":"` + foldDigest + `","state":"` + state + `"}`
}

func foldParkedRow(state string) string {
	return `{"version":1,"type":"factory.run.state_changed","record_id":"run-1",` +
		`"content_digest":"` + foldDigest + `","state":"` + state + `",` +
		`"escalation_id":"esc-1","escalation_digest":"` + foldDigest + `"}`
}

func foldReachabilityRow(kind, key string) string {
	return `{"version":1,"type":"factory.reachability.` + kind + `","record_id":"` + key + `",` +
		`"content_digest":"` + foldDigest + `","run_id":"run-1"}`
}

func foldSnapshotJSON(events ...string) string {
	return `{"run_id":"run-1","events":[` + strings.Join(events, ",") + `]}`
}

type foldOutput struct {
	RunID            string   `json:"run_id"`
	State            string   `json:"state"`
	OpenReachability []string `json:"open_reachability"`
}

func decodeFoldOutput(t *testing.T, text string) foldOutput {
	t.Helper()
	var out foldOutput
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("output %q is not the documented JSON: %v", text, err)
	}
	return out
}

func writeSnapshot(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestFactoryFoldBinary(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	for _, test := range []struct {
		name  string
		body  string
		state string
		open  []string
	}{
		{"integrated", foldSnapshotJSON(
			foldStateRow("planning"), foldStateRow("awaiting_plan_approval"), foldStateRow("executing"),
			foldStateRow("verifying"), foldStateRow("awaiting_integration_approval"),
			foldStateRow("integrating"), foldStateRow("integrated"),
		), "integrated", []string{}},
		{"completed", foldSnapshotJSON(foldStateRow("planning"), foldStateRow("completed")), "completed", []string{}},
		{"cancelled", foldSnapshotJSON(
			foldStateRow("planning"), foldStateRow("awaiting_plan_approval"), foldStateRow("cancelled"),
		), "cancelled", []string{}},
		{"escalated", foldSnapshotJSON(
			foldStateRow("planning"), foldParkedRow("parked"), foldParkedRow("escalated"),
		), "escalated", []string{}},
		{"failed", foldSnapshotJSON(
			foldStateRow("planning"), foldStateRow("awaiting_plan_approval"), foldStateRow("executing"),
			foldStateRow("failed"),
		), "failed", []string{}},
		{"open ledger", foldSnapshotJSON(
			foldStateRow("planning"),
			foldReachabilityRow("recorded", "internal/core/l1/z.go:Zed"),
			foldReachabilityRow("recorded", "internal/core/l1/a.go:Alpha"),
			foldReachabilityRow("recorded", "internal/core/l1/c.go:Charlie"),
			foldReachabilityRow("wired", "internal/core/l1/c.go:Charlie"),
		), "planning", []string{"internal/core/l1/a.go:Alpha", "internal/core/l1/z.go:Zed"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkFoldSnapshot(t, binary, dir, test.name, test.body, test.state, test.open)
		})
	}
}

func checkFoldSnapshot(
	t *testing.T, binary, dir, name, body, state string, open []string,
) {
	t.Helper()
	path := writeSnapshot(t, dir, name+".json", body)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, binary, "factory", "fold", path)
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("exit %d, stderr %q, want exit 0 and no stderr", got.code, got.stderr)
	}
	out := decodeFoldOutput(t, got.stdout)
	if out.RunID != "run-1" || out.State != state || !sameStrings(out.OpenReachability, open) {
		t.Errorf("output %+v, want %q state and open %v", out, state, open)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Error("the command changed the input file")
	}
}

func sameStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

type foldFailure struct {
	Error  string `json:"error"`
	Issues []struct {
		Path string `json:"path"`
		Code string `json:"code"`
	} `json:"issues"`
}

func decodeFoldFailure(t *testing.T, text string) foldFailure {
	t.Helper()
	var out foldFailure
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("stderr %q is not a bounded report: %v", text, err)
	}
	return out
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestFactoryFoldBinaryRejectsInvalidInput(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	dir := t.TempDir()
	valid := writeSnapshot(t, dir, "valid.json", foldSnapshotJSON(foldStateRow("planning")))
	link := filepath.Join(dir, "link.json")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	oversized := writeSnapshot(t, dir, "oversized.json", strings.Repeat("a", 1<<20+1))
	folder := filepath.Join(dir, "folder")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"malformed":       writeSnapshot(t, dir, "malformed.json", "{"),
		"oversized":       oversized,
		"symlink":         link,
		"invalid move":    writeSnapshot(t, dir, "move.json", foldSnapshotJSON(foldStateRow("executing"))),
		"other run":       writeSnapshot(t, dir, "run.json", otherRunSnapshot()),
		"other run reach": writeSnapshot(t, dir, "reach.json", otherRunReachabilitySnapshot()),
		"unknown key":     writeSnapshot(t, dir, "unknown.json", `{"run_id":"run-1","events":[],"extra":1}`),
		"null events":     writeSnapshot(t, dir, "null.json", `{"run_id":"run-1","events":null}`),
		"null snapshot":   writeSnapshot(t, dir, "nullsnapshot.json", `null`),
		"trailing":        writeSnapshot(t, dir, "trailing.json", foldSnapshotJSON(foldStateRow("planning"))+` {}`),
		"directory":       folder,
		"event key": writeSnapshot(t, dir, "eventkey.json", foldSnapshotJSON(
			`{"version":1,"type":"factory.run.state_changed","record_id":"run-1",`+
				`"content_digest":"`+foldDigest+`","state":"planning","step":1}`,
		)),
	} {
		t.Run(name, func(t *testing.T) {
			before := treeDigest(t, dir)
			got := runExactl(t, binary, "factory", "fold", path)
			if got.code != wantInvalid || got.stdout != "" {
				t.Fatalf("exit %d, stdout %q, want exit 1 and no stdout", got.code, got.stdout)
			}
			report := decodeFoldFailure(t, got.stderr)
			if report.Error == "" || strings.Contains(got.stderr, dir) {
				t.Errorf("report %+v, want one bounded category and no host path", report)
			}
			if !sameTree(before, treeDigest(t, dir)) {
				t.Error("the command changed the tree")
			}
		})
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestFactoryFoldBinaryRejectsMalformedArguments(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	path := filepath.Join(t.TempDir(), "snapshot.json")
	for name, args := range map[string][]string{
		"no path":         {"factory", "fold"},
		"extra argument":  {"factory", "fold", path, path},
		"empty path":      {"factory", "fold", ""},
		"missing factory": {"fold", path},
	} {
		t.Run(name, func(t *testing.T) {
			got := runExactl(t, binary, args...)
			if got.code != wantUsage || got.stdout != "" || !strings.Contains(got.stderr, "usage:") {
				t.Errorf("got %+v, want exit 2, no stdout and a usage message", got)
			}
		})
	}
}

func otherRunSnapshot() string {
	return `{"run_id":"run-1","events":[{"version":1,"type":"factory.run.state_changed",` +
		`"record_id":"run-2","content_digest":"` + foldDigest + `","state":"planning"}]}`
}

func otherRunReachabilitySnapshot() string {
	return `{"run_id":"run-1","events":[{` +
		`"version":1,"type":"factory.reachability.recorded","record_id":"internal/core/l1/b.go:Beta",` +
		`"content_digest":"` + foldDigest + `","run_id":"run-2"}]}`
}
