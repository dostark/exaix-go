package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	requestTestTrace     = "12345678-1234-4123-8123-1234567890ab"
	requestTestTracePeer = "12345678-1234-4123-9123-1234567890ac"
)

func requestTestConfig(t *testing.T) (root, configPath string) {
	t.Helper()
	root = t.TempDir()
	configPath = filepath.Join(root, "exa.config.toml")
	writeStartup(t, configPath, root)
	return root, configPath
}

func writeRequestInput(t *testing.T, root, content string) string {
	t.Helper()
	path := filepath.Join(root, "input.md")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func decodeRequestCreate(t *testing.T, raw string) requestCreateOutput {
	t.Helper()
	var out requestCreateOutput
	decoder := json.NewDecoder(strings.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil {
		t.Fatalf("decode %q: %v", raw, err)
	}
	return out
}

func readOnlyRequest(t *testing.T, root string) (string, l0.ParsedRequestFile) {
	t.Helper()
	dir := filepath.Join(root, "Workspace", "Requests")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files := 0
	name := ""
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "request-") {
			files++
			name = entry.Name()
		}
	}
	if files != 1 {
		t.Fatalf("request files = %d, want 1", files)
	}
	raw, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := l0.ParseRequestFile(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	return name, parsed
}

func TestExactlRequestCreateWritesKeptFile(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root, cfg := requestTestConfig(t)
	input := writeRequestInput(t, root, "Add the request command\nMore detail.\n")
	got := runExactl(t, binary, "request", "create", "--file", input, "--agent", "coder",
		"--trace-id", requestTestTrace, "--config", cfg, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("create = %+v", got)
	}
	out := decodeRequestCreate(t, got.stdout)
	if out.TraceID != requestTestTrace || out.Outcome != requestCreated || out.AgentRole != "coder" {
		t.Fatalf("output = %+v", out)
	}
	name, parsed := readOnlyRequest(t, root)
	if name != "request-12345678.md" || parsed.Frontmatter.TraceID != requestTestTrace {
		t.Fatalf("file = %q, frontmatter = %+v", name, parsed.Frontmatter)
	}
	if parsed.Frontmatter.AgentRole == nil || *parsed.Frontmatter.AgentRole != "coder" {
		t.Fatalf("agent_role = %v", parsed.Frontmatter.AgentRole)
	}
	if parsed.Frontmatter.Source != l0.RequestSourceFile {
		t.Fatalf("source = %q", parsed.Frontmatter.Source)
	}
	if parsed.Frontmatter.Subject == nil || *parsed.Frontmatter.Subject != "Add the request command" {
		t.Fatalf("subject = %v", parsed.Frontmatter.Subject)
	}
	if !strings.Contains(parsed.Body, "Add the request command") {
		t.Fatalf("body = %q", parsed.Body)
	}
}

func TestExactlRequestCreatePreservesDeliverableFromFrontmatter(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root, cfg := requestTestConfig(t)
	input := writeRequestInput(t, root,
		"---\ndeliverable: investigation\nagent_role: researcher\n---\n\nInvestigate the failure.\n")
	got := runExactl(t, binary, "request", "create", "--file", input, "--trace-id", requestTestTrace,
		"--config", cfg, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("create = %+v", got)
	}
	name, parsed := readOnlyRequest(t, root)
	if parsed.Frontmatter.Deliverable == nil ||
		*parsed.Frontmatter.Deliverable != leaf.DeliverableInvestigation {
		t.Fatalf("deliverable = %v,\nfile:\n%s", parsed.Frontmatter.Deliverable, parsed.RawContent)
	}
	raw, err := os.ReadFile(filepath.Join(root, "Workspace", "Requests", name))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\ndeliverable: investigation\n") {
		t.Fatalf("stored request lacks deliverable:\n%s", raw)
	}
}

func TestExactlRequestCreateMergesFileFrontmatter(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root, cfg := requestTestConfig(t)
	input := writeRequestInput(t, root,
		"---\nagent_role: reviewer\npriority: high\nskills: \"a,b\"\ntags: [x]\n---\n\nCarry the fields.\n")
	got := runExactl(t, binary, "request", "create", "--file", input, "--agent", "coder",
		"--trace-id", requestTestTrace, "--config", cfg, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("create = %+v", got)
	}
	_, parsed := readOnlyRequest(t, root)
	if parsed.Frontmatter.AgentRole == nil || *parsed.Frontmatter.AgentRole != "coder" {
		t.Fatalf("CLI agent did not win: %v", parsed.Frontmatter.AgentRole)
	}
	if parsed.Frontmatter.Priority != "high" {
		t.Fatalf("priority = %q", parsed.Frontmatter.Priority)
	}
	if skills := l0.NormalizeFrontmatterList(parsed.Frontmatter.Skills); len(skills) != 2 || skills[0] != "a" {
		t.Fatalf("skills = %v", skills)
	}
	if tags := l0.NormalizeFrontmatterList(parsed.Frontmatter.Tags); len(tags) != 1 || tags[0] != "x" {
		t.Fatalf("tags = %v", tags)
	}
}

//nolint:gocognit // The table checks CLI flags, the stored key and the flow refusal in one flow.
func TestRequestCreateAnalyzeWritesKey(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	heuristic := leaf.AnalysisModeHeuristic
	llm := leaf.AnalysisModeLLM
	cases := []struct {
		name string
		args []string
		want *leaf.AnalysisMode
	}{
		{name: "analyze defaults to heuristic", args: []string{"--analyze"}, want: &heuristic},
		{name: "analyze engine llm", args: []string{"--analyze", "--engine", "llm"}, want: &llm},
		{
			name: "analyze engine hybrid maps to heuristic",
			args: []string{"--analyze", "--engine", "hybrid"}, want: &heuristic,
		},
		{name: "engine alone writes no key", args: []string{"--engine", "llm"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			root, cfg := requestTestConfig(t)
			input := writeRequestInput(t, root, "Analyze the request.\n")
			args := append([]string{
				"request", "create", "--file", input, "--agent", "coder",
				"--trace-id", requestTestTrace, "--config", cfg, "-o", "json",
			}, tc.args...)
			got := runExactl(t, binary, args...)
			if got.code != wantOK {
				t.Fatalf("create = %+v", got)
			}
			name, parsed := readOnlyRequest(t, root)
			raw, err := os.ReadFile(filepath.Join(root, "Workspace", "Requests", name))
			if err != nil {
				t.Fatal(err)
			}
			if tc.want == nil {
				if parsed.Frontmatter.Analyze != nil || strings.Contains(string(raw), "\nanalyze:") {
					t.Fatalf("engine alone wrote analyze key:\n%s", raw)
				}
				return
			}
			if parsed.Frontmatter.Analyze == nil || *parsed.Frontmatter.Analyze != *tc.want {
				t.Fatalf("analyze = %v, want %s\n%s", parsed.Frontmatter.Analyze, *tc.want, raw)
			}
			if !strings.Contains(string(raw), "\nanalyze: "+string(*tc.want)+"\n") {
				t.Fatalf("file does not contain the analyze key:\n%s", raw)
			}
		})
	}
	t.Run("flow is still refused", func(t *testing.T) {
		t.Parallel()
		root, cfg := requestTestConfig(t)
		input := writeRequestInput(t, root, "Refused.\n")
		got := runExactl(t, binary, "request", "create", "--file", input,
			"--flow", "--config", cfg)
		if got.code != wantInvalid || !strings.Contains(got.stderr, "flow_unsupported") {
			t.Fatalf("--flow = %+v", got)
		}
	})
}

func TestExactlRequestCreateRefusesFlowAndPortal(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root, cfg := requestTestConfig(t)
	input := writeRequestInput(t, root, "Refused.\n")
	for _, args := range [][]string{
		{"request", "create", "--file", input, "--flow", "--config", cfg},
		{"request", "create", "--file", input, "--portal", "docs", "--config", cfg},
	} {
		got := runExactl(t, binary, args...)
		if got.code != wantInvalid {
			t.Fatalf("%v = %+v", args, got)
		}
		if !strings.Contains(got.stderr, "request error: ") {
			t.Fatalf("%v stderr = %q", args, got.stderr)
		}
	}
	got := runExactl(t, binary, "request", "create", "--config", cfg)
	if got.code != wantUsage {
		t.Fatalf("missing --file = %+v", got)
	}
	got = runExactl(t, binary, "request", "create", "--file", input, "--trace-id", "not-a-uuid", "--config", cfg)
	if got.code != wantUsage {
		t.Fatalf("malformed trace id = %+v", got)
	}
	if entries, err := os.ReadDir(filepath.Join(root, "Workspace", "Requests")); err == nil && len(entries) > 0 {
		t.Fatalf("refusals wrote %d entries", len(entries))
	}
}

func TestExactlRequestCreateRetryAndCollision(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root, cfg := requestTestConfig(t)
	input := writeRequestInput(t, root, "Retry the request.\n")
	first := runExactl(t, binary, "request", "create", "--file", input, "--trace-id", requestTestTrace,
		"--config", cfg, "-o", "json")
	if first.code != wantOK || decodeRequestCreate(t, first.stdout).Outcome != requestCreated {
		t.Fatalf("first = %+v", first)
	}
	before, err := os.ReadFile(filepath.Join(root, "Workspace", "Requests", "request-12345678.md"))
	if err != nil {
		t.Fatal(err)
	}
	second := runExactl(t, binary, "request", "create", "--file", input, "--trace-id", requestTestTrace,
		"--config", cfg, "-o", "json")
	if second.code != wantOK || decodeRequestCreate(t, second.stdout).Outcome != requestUnchanged {
		t.Fatalf("second = %+v", second)
	}
	after, err := os.ReadFile(filepath.Join(root, "Workspace", "Requests", "request-12345678.md"))
	if err != nil || string(after) != string(before) {
		t.Fatalf("unchanged retry changed the file")
	}
	conflict := runExactl(t, binary, "request", "create", "--file", input, "--trace-id", requestTestTrace,
		"--subject", "Other subject", "--config", cfg)
	if conflict.code != wantInvalid || !strings.Contains(conflict.stderr, "request_conflict") {
		t.Fatalf("conflict = %+v", conflict)
	}
	collision := runExactl(t, binary, "request", "create", "--file", input, "--trace-id", requestTestTracePeer,
		"--config", cfg)
	if collision.code != wantInvalid || !strings.Contains(collision.stderr, "request_filename_collision") {
		t.Fatalf("collision = %+v", collision)
	}
	afterCollision, err := os.ReadFile(filepath.Join(root, "Workspace", "Requests", "request-12345678.md"))
	if err != nil || string(afterCollision) != string(before) {
		t.Fatalf("collision changed the first file")
	}
}

// TestRequestCreateRoundTripsSubjectAndReceipt checks that the stored file decodes to the subject the receipt
// reports, and that an identical retry is unchanged. The inferred subjects come from the frozen helper.
//
//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestRequestCreateRoundTripsSubjectAndReceipt(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cases := []struct {
		name  string
		input string
		flags []string
		want  string
	}{
		{
			name: "quoted explicit subject", input: "Do the work.\n",
			flags: []string{"--subject", `Fix "login": #1 and it's done`}, want: `Fix "login": #1 and it's done`,
		},
		{
			name:  "non-ASCII inferred subject",
			input: "Überprüfe die Anmeldung für München und Köln, danach prüfe alle Fälle sorgfältig\n",
			want:  "Überprüfe die Anmeldung für München und Köln, danach prüfe…",
		},
		{name: "inferred subject", input: "Add the request command\nMore detail.\n", want: "Add the request command"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) { assertRequestRoundTrip(t, binary, test.input, test.want, test.flags) })
	}
}

func assertRequestRoundTrip(t *testing.T, binary, inputText, want string, flags []string) {
	t.Helper()
	root, cfg := requestTestConfig(t)
	input := writeRequestInput(t, root, inputText)
	args := slices.Concat([]string{
		"request", "create", "--file", input, "--agent", "coder",
		"--trace-id", requestTestTrace, "--config", cfg, "-o", "json",
	}, flags)
	got := runExactl(t, binary, args...)
	if got.code != wantOK {
		t.Fatalf("create = %+v", got)
	}
	out := decodeRequestCreate(t, got.stdout)
	if out.Subject != want || out.Outcome != requestCreated || out.AgentRole != "coder" {
		t.Fatalf("receipt = %+v, want subject %q", out, want)
	}
	_, parsed := readOnlyRequest(t, root)
	if parsed.Frontmatter.Subject == nil || *parsed.Frontmatter.Subject != want {
		t.Fatalf("stored subject = %v, want %q", parsed.Frontmatter.Subject, want)
	}
	retry := runExactl(t, binary, args...)
	if retry.code != wantOK || decodeRequestCreate(t, retry.stdout).Outcome != requestUnchanged {
		t.Fatalf("identical retry = %+v", retry)
	}
}
