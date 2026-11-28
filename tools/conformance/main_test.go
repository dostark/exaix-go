package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	testParent   = "a956e0c8a413919cd0be3099eaec83e2b100b9fc"
	testLockfile = "7dfc040c77813c791a86d7c79162438668e33a7a1688ef3cb6961bf6d5dae6ef"
)

func TestParseAcceptance(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    string
	}{
		{"absent", "## Other\n\n- ignored\n", ""},
		{"dash", "## Acceptance\n\n- one\n- two\n", "one\ntwo"},
		{"star", "## Success Criteria\n\n* one\n* two\n", "one\ntwo"},
		{"next", "## Acceptance\n\n- one\n\n## Next\n\n- ignored\n", "one"},
	}
	for _, item := range cases {
		got := strings.Join(ParseAcceptance(item.content), "\n")
		if got != item.want {
			t.Fatalf("%s: got %q want %q", item.name, got, item.want)
		}
	}
}

func TestReplayCommittedSuite(t *testing.T) {
	loaded, err := LoadSuite(filepath.Join(repoRoot(t), "testdata", "conformance", "acceptance-bullets"))
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Cases) != 4 {
		t.Fatalf("got %d cases", len(loaded.Cases))
	}
	result, err := Replay(loaded, subjects()["acceptance-bullets"], nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Unported != 0 || len(result.Pending) != 0 {
		t.Fatalf("unexpected report %+v", result)
	}
}

func TestTamperingIsRejected(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, directory string)
	}{
		{"changed byte", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "dash-bullets.json"), "{}\n")
		}},
		{"wrong revision", func(t *testing.T, directory string) {
			t.Helper()
			rewriteManifest(t, directory, func(manifest map[string]any) {
				t.Helper()
				object(t, manifest["reference"])["parent"] = strings.Repeat("0", 40)
			})
		}},
		{"duplicate case", func(t *testing.T, directory string) {
			t.Helper()
			rewriteManifest(t, directory, func(manifest map[string]any) {
				t.Helper()
				cases := list(t, manifest["cases"])
				manifest["cases"] = append(cases, cases[0])
			})
		}},
		{"missing case", func(t *testing.T, directory string) {
			t.Helper()
			_ = os.Remove(filepath.Join(casesDir(t, directory), "star-bullets.json"))
		}},
		{"unexpected file", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "extra.json"), "{}\n")
		}},
		{"escaping path", func(t *testing.T, directory string) {
			t.Helper()
			rewriteManifest(t, directory, func(manifest map[string]any) {
				t.Helper()
				object(t, list(t, manifest["cases"])[0])["file"] = "../escape.json"
			})
		}},
		{"symlink", func(t *testing.T, directory string) {
			t.Helper()
			path := filepath.Join(casesDir(t, directory), "star-bullets.json")
			_ = os.Remove(path)
			if err := os.Symlink("dash-bullets.json", path); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, item := range tests {
		t.Run(item.name, func(t *testing.T) {
			directory := copySuite(t)
			item.mutate(t, directory)
			if _, err := LoadSuite(directory); err == nil {
				t.Fatal("tampered suite accepted")
			}
		})
	}
}

// writeSuite publishes a version 2 suite with the given case documents under root/<name>.
func writeSuite(t *testing.T, root, name string, cases []map[string]any) string {
	t.Helper()
	return writePublished(t, root, name, cases, nil)
}

// writePublished publishes a suite like writeSuite. The tweak function changes the selector and the manifest
// before the manifest digest is taken.
func writePublished(
	t *testing.T, root, name string, cases []map[string]any, tweak func(selection, manifest map[string]any),
) string {
	t.Helper()
	directory := filepath.Join(root, name)
	entries := make([]map[string]any, 0, len(cases))
	for _, item := range cases {
		id, ok := item["id"].(string)
		if !ok {
			t.Fatal("case without an id")
		}
		body, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		content := string(body) + "\n"
		digest := sha256.Sum256([]byte(content))
		file := "cases/" + id + ".json"
		entries = append(entries, map[string]any{"id": id, "file": file, "sha256": hex.EncodeToString(digest[:])})
		generationPath := filepath.Join(directory, "generations", "pending", file)
		write(t, generationPath, content)
	}
	manifest := map[string]any{
		"schema_version":    2,
		"suite":             name,
		"generator_version": "2",
		"reference":         map[string]any{"parent": testParent, "lockfile": testLockfile},
		"cases":             entries,
	}
	selection := map[string]any{"schema_version": 2, "suite": name, "generator_version": "2"}
	if tweak != nil {
		tweak(selection, manifest)
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content := string(body) + "\n"
	digest := sha256.Sum256([]byte(content))
	generation := hex.EncodeToString(digest[:])
	pending := filepath.Join(directory, "generations", "pending")
	if err = os.Rename(pending, filepath.Join(directory, "generations", generation)); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(directory, "generations", generation, "manifest.json"), content)
	selection["generation"] = generation
	selectionBody, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(directory, "suite.json"), string(selectionBody)+"\n")
	return directory
}

func valueCase(id, schema string, value any) map[string]any {
	return map[string]any{
		"id": id, "schema": schema,
		"input":     map[string]any{"kind": "json", "content": "{}"},
		"reference": map[string]any{"kind": "value", "value": value},
	}
}

func issuesCase(id string, issues []map[string]any) map[string]any {
	return map[string]any{
		"id": id, "schema": "Alpha",
		"input":     map[string]any{"kind": "toml", "content": "x = 1"},
		"reference": map[string]any{"kind": "issues", "issues": issues},
	}
}

func errorCase(id, schema, category string) map[string]any {
	return map[string]any{
		"id": id, "schema": schema,
		"input":     map[string]any{"kind": "yaml", "content": "a: ["},
		"reference": map[string]any{"kind": "error", "category": category},
	}
}

// echoSubject returns the reference of every case, so a well-formed suite always passes.
func echoSubject(item suiteCase) (outcome, bool) {
	return item.Reference, true
}

func TestLoadSuiteReadsVersion2Cases(t *testing.T) {
	directory := writeSuite(t, t.TempDir(), "fixture", []map[string]any{
		valueCase("a-value", "Alpha", map[string]any{"name": "x", "big": json.Number("9007199254740993")}),
		issuesCase("an-issue", []map[string]any{{"path": []any{"items", 2, "name"}, "code": "invalid_type"}}),
		errorCase("an-error", "Alpha", "SyntaxError"),
	})
	loaded, err := LoadSuite(directory)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Name != "fixture" || loaded.Version != 2 || len(loaded.Cases) != 3 {
		t.Fatalf("loaded %+v", loaded)
	}
	first := loaded.Cases[0]
	if first.Schema != "Alpha" || first.Input.Kind != "json" || first.Reference.Kind != "value" {
		t.Fatalf("first case %+v", first)
	}
	if _, err := Replay(loaded, echoSubject, nil); err != nil {
		t.Fatal(err)
	}
}

func TestLoadSuiteRejectsUnknownExpectationKindAndFields(t *testing.T) {
	bad := valueCase("bad-kind", "Alpha", 1)
	bad["reference"] = map[string]any{"kind": "maybe"}
	if _, err := LoadSuite(writeSuite(t, t.TempDir(), "kinds", []map[string]any{bad})); err == nil {
		t.Fatal("unknown expectation kind accepted")
	}
	extra := valueCase("extra-field", "Alpha", 1)
	extra["surprise"] = true
	if _, err := LoadSuite(writeSuite(t, t.TempDir(), "fields", []map[string]any{extra})); err == nil {
		t.Fatal("unknown case field accepted")
	}
	input := valueCase("bad-input", "Alpha", 1)
	input["input"] = map[string]any{"kind": "xml", "content": "<a/>"}
	if _, err := LoadSuite(writeSuite(t, t.TempDir(), "inputs", []map[string]any{input})); err == nil {
		t.Fatal("unknown input kind accepted")
	}
}

func TestReplayComparesIssueListsInOrder(t *testing.T) {
	want := []map[string]any{
		{"path": []any{"a"}, "code": "invalid_type"},
		{"path": []any{"b", 0}, "code": "too_small"},
	}
	fixture := writeSuite(t, t.TempDir(), "issues", []map[string]any{issuesCase("two-issues", want)})
	loaded, err := LoadSuite(fixture)
	if err != nil {
		t.Fatal(err)
	}
	reordered := func(item suiteCase) (outcome, bool) {
		got := item.Reference
		got.Issues = []issue{item.Reference.Issues[1], item.Reference.Issues[0]}
		return got, true
	}
	if _, err := Replay(loaded, echoSubject, nil); err != nil {
		t.Fatalf("same order: %v", err)
	}
	if _, err := Replay(loaded, reordered, nil); err == nil {
		t.Fatal("reordered issue list accepted")
	}
	changed := func(item suiteCase) (outcome, bool) {
		got := item.Reference
		got.Issues = []issue{{Path: []any{"a"}, Code: "other"}, item.Reference.Issues[1]}
		return got, true
	}
	if _, err := Replay(loaded, changed, nil); err == nil {
		t.Fatal("changed issue code accepted")
	}
}

func TestReplayChecksErrorCases(t *testing.T) {
	fixture := writeSuite(t, t.TempDir(), "errors", []map[string]any{errorCase("bad-yaml", "Alpha", "SyntaxError")})
	loaded, err := LoadSuite(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Replay(loaded, echoSubject, nil); err != nil {
		t.Fatalf("matching error: %v", err)
	}
	wrongCategory := func(_ suiteCase) (outcome, bool) {
		return outcome{Kind: "error", Category: "TypeError"}, true
	}
	if _, err := Replay(loaded, wrongCategory, nil); err == nil {
		t.Fatal("wrong error category accepted")
	}
	noError := func(_ suiteCase) (outcome, bool) {
		return outcome{Kind: "value", Value: "fine"}, true
	}
	if _, err := Replay(loaded, noError, nil); err == nil {
		t.Fatal("a value in place of an error accepted")
	}
}

func divergenceSuite(t *testing.T) suite {
	t.Helper()
	item := valueCase("old-octal", "Alpha", 10)
	item["go"] = map[string]any{"kind": "value", "value": 12}
	loaded, err := LoadSuite(writeSuite(t, t.TempDir(), "divergence", []map[string]any{item}))
	if err != nil {
		t.Fatal(err)
	}
	return loaded
}

func goOutcomeSubject(item suiteCase) (outcome, bool) {
	return *item.Go, true
}

func TestPendingD28CaseIsReportedAndApprovedIsNot(t *testing.T) {
	loaded := divergenceSuite(t)
	pending, err := Replay(loaded, goOutcomeSubject, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending.Pending) != 1 || pending.Pending[0] != "pending D28: divergence/old-octal" {
		t.Fatalf("pending %v", pending.Pending)
	}
	approved, err := Replay(loaded, goOutcomeSubject, map[string]bool{"divergence/old-octal": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(approved.Pending) != 0 {
		t.Fatalf("approved case still pending: %v", approved.Pending)
	}
	if _, err := Replay(loaded, echoSubject, nil); err == nil {
		t.Fatal("the reference result must not satisfy a case that records a Go outcome")
	}
}

func TestApprovalChangesTheReportNotTheDigest(t *testing.T) {
	directory := writeSuite(t, t.TempDir(), "approvals", []map[string]any{func() map[string]any {
		item := valueCase("old-octal", "Alpha", 10)
		item["go"] = map[string]any{"kind": "value", "value": 12}
		return item
	}()})
	before := generation(t, directory)
	loaded, err := LoadSuite(directory)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "d28_approvals.json")
	write(t, file, `{"approvals":[]}`+"\n")
	none, err := loadApprovals(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, file, `{"approvals":[{"suite":"approvals","case":"old-octal"}]}`+"\n")
	granted, err := loadApprovals(file)
	if err != nil {
		t.Fatal(err)
	}
	first, err := Replay(loaded, goOutcomeSubject, none)
	if err != nil {
		t.Fatal(err)
	}
	second, err := Replay(loaded, goOutcomeSubject, granted)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Pending) != 1 || len(second.Pending) != 0 {
		t.Fatalf("reports %v and %v", first.Pending, second.Pending)
	}
	if after := generation(t, directory); after != before {
		t.Fatalf("generation digest changed from %s to %s", before, after)
	}
}

func TestUnportedCaseIsReportedNotFailed(t *testing.T) {
	loaded, err := LoadSuite(writeSuite(t, t.TempDir(), "unported", []map[string]any{
		valueCase("ported", "Alpha", 1), valueCase("waiting", "Beta", 2),
	}))
	if err != nil {
		t.Fatal(err)
	}
	onlyAlpha := func(item suiteCase) (outcome, bool) {
		if item.Schema != "Alpha" {
			return outcome{}, false
		}
		return item.Reference, true
	}
	result, err := Replay(loaded, onlyAlpha, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Unported != 1 || result.Cases != 2 {
		t.Fatalf("report %+v", result)
	}
}

func TestUnregisteredSuiteFails(t *testing.T) {
	root := t.TempDir()
	writeSuite(t, root, "registered", []map[string]any{valueCase("one", "Alpha", 1)})
	writeSuite(t, root, "stranger", []map[string]any{valueCase("one", "Alpha", 1)})
	registry := map[string]Subject{"registered": echoSubject}
	err := replayAll(root, nil, registry, os.Stderr)
	if err == nil || !strings.Contains(err.Error(), "stranger") {
		t.Fatalf("want an error naming the suite without a subject, got %v", err)
	}
	delete(registry, "registered")
	registry["stranger"] = echoSubject
	if err := replayAll(root, nil, registry, os.Stderr); err == nil || !strings.Contains(err.Error(), "registered") {
		t.Fatalf("want an error naming the suite without a subject, got %v", err)
	}
}

func TestUnpublishedGenerationIsIgnored(t *testing.T) {
	root := t.TempDir()
	directory := writeSuite(t, root, "draft", []map[string]any{valueCase("one", "Alpha", 1)})
	if err := os.Remove(filepath.Join(directory, "suite.json")); err != nil {
		t.Fatal(err)
	}
	if err := replayAll(root, nil, map[string]Subject{}, os.Stderr); err != nil {
		t.Fatalf("unpublished suite must be ignored: %v", err)
	}
}

// generatorCase is the case document that scripts/go_port/conformance/generate.ts writes for a divergence.
const generatorCase = `{"go":{"kind":"value","value":12},"id":"old-octal",` +
	`"input":{"content":"{\"a\":1}","kind":"json"},` +
	`"reference":{"kind":"value","value":10},"schema":"Alpha"}`

func TestLoadSuiteReadsGeneratorOutput(t *testing.T) {
	var document map[string]any
	if err := json.Unmarshal([]byte(generatorCase), &document); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSuite(writeSuite(t, t.TempDir(), "generated", []map[string]any{document}))
	if err != nil {
		t.Fatal(err)
	}
	item := loaded.Cases[0]
	if item.Input.Content != `{"a":1}` || item.Go == nil {
		t.Fatalf("decoded %+v", item)
	}
	if describe(*item.Go) != "value:12" || describe(item.Reference) != "value:10" {
		t.Fatalf("decoded outcomes %+v", item)
	}
}

func TestVersion2TamperingIsRejected(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(t *testing.T, directory string)
	}{
		{"changed byte", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "one.json"), "{}\n")
		}},
		{"unexpected file", func(t *testing.T, directory string) {
			t.Helper()
			write(t, filepath.Join(casesDir(t, directory), "extra.json"), "{}\n")
		}},
		{"missing case", func(t *testing.T, directory string) {
			t.Helper()
			_ = os.Remove(filepath.Join(casesDir(t, directory), "two.json"))
		}},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			directory := writeSuite(t, t.TempDir(), "tamper", []map[string]any{
				valueCase("one", "Alpha", 1), valueCase("two", "Alpha", 2),
			})
			item.mutate(t, directory)
			if _, err := LoadSuite(directory); err == nil {
				t.Fatal("tampered version 2 suite accepted")
			}
		})
	}
}

func TestEachPublishedSuiteHasExactlyOneSubject(t *testing.T) {
	root := filepath.Join(repoRoot(t), "testdata", "conformance")
	registry := subjects()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	published := map[string]bool{}
	for _, entry := range entries {
		if _, statErr := os.Stat(filepath.Join(root, entry.Name(), "suite.json")); statErr != nil {
			continue
		}
		loaded, loadErr := LoadSuite(filepath.Join(root, entry.Name()))
		if loadErr != nil {
			t.Fatal(loadErr)
		}
		published[loaded.Name] = true
		if registry[loaded.Name] == nil {
			t.Errorf("published suite %s has no subject", loaded.Name)
		}
	}
	for name := range registry {
		if !published[name] {
			t.Errorf("subject %s has no published suite", name)
		}
	}
}

func TestVersion1SuiteStillReplays(t *testing.T) {
	root := filepath.Join(repoRoot(t), "testdata", "conformance")
	approvals, err := loadApprovals(filepath.Join(repoRoot(t), "port", "decisions", "d28_approvals.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err = replayAll(root, approvals, subjects(), os.Stderr); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadSuite(filepath.Join(root, "acceptance-bullets"))
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Version != 1 || loaded.Name != "acceptance-bullets" {
		t.Fatalf("loaded %+v", loaded)
	}
}

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("go.mod not found")
		}
		dir = parent
	}
}

func copySuite(t *testing.T) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), "acceptance-bullets")
	// #nosec G204 -- The test copies its own fixture with fixed arguments.
	source := filepath.Join(repoRoot(t), "testdata", "conformance", "acceptance-bullets")
	command := exec.CommandContext(context.Background(), "cp", "-a", source, dest)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("copy: %v: %s", err, output)
	}
	return dest
}

func generation(t *testing.T, directory string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(directory, "suite.json"))
	if err != nil {
		t.Fatal(err)
	}
	var selection suiteSelection
	if err := json.Unmarshal(data, &selection); err != nil {
		t.Fatal(err)
	}
	return selection.Generation
}

func rewriteManifest(t *testing.T, directory string, mutate func(map[string]any)) {
	t.Helper()
	gen := generation(t, directory)
	path := filepath.Join(directory, "generations", gen, "manifest.json")
	// #nosec G304 -- The test reads its own fixture.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err = json.Unmarshal(data, &manifest); err != nil {
		t.Fatal(err)
	}
	mutate(manifest)
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content := string(body) + "\n"
	write(t, path, content)
	digest := sha256.Sum256([]byte(content))
	selection := map[string]any{
		"schema_version":    1,
		"suite":             "acceptance-bullets",
		"generation":        hex.EncodeToString(digest[:]),
		"generator_version": "1",
	}
	bytes, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(directory, "suite.json"), string(bytes)+"\n")
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func casesDir(t *testing.T, directory string) string {
	t.Helper()
	return filepath.Join(directory, "generations", generation(t, directory), "cases")
}

func object(t *testing.T, value any) map[string]any {
	t.Helper()
	result, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("expected an object, got %T", value)
	}
	return result
}

func list(t *testing.T, value any) []any {
	t.Helper()
	result, ok := value.([]any)
	if !ok {
		t.Fatalf("expected a list, got %T", value)
	}
	return result
}

func TestPublishedGenerationMatchesSelection(t *testing.T) {
	tests := map[string]func(selection, manifest map[string]any){
		"selector names another suite": func(selection, _ map[string]any) {
			selection["suite"] = "other"
		},
		"selector and manifest name a suite that is not the directory": func(selection, manifest map[string]any) {
			selection["suite"] = "other"
			manifest["suite"] = "other"
		},
		"manifest names another suite": func(_, manifest map[string]any) {
			manifest["suite"] = "other"
		},
		"selector asks for version 1 and the manifest is version 2": func(selection, _ map[string]any) {
			selection["schema_version"] = 1
			selection["generator_version"] = "1"
		},
		"selector pairs version 2 with generator 1": func(selection, _ map[string]any) {
			selection["generator_version"] = "1"
		},
		"manifest pairs version 2 with generator 1": func(_, manifest map[string]any) {
			manifest["generator_version"] = "1"
		},
	}
	for name, tweak := range tests {
		t.Run(name, func(t *testing.T) {
			cases := []map[string]any{valueCase("a-value", "Alpha", 1)}
			directory := writePublished(t, t.TempDir(), "fixture", cases, tweak)
			if _, err := LoadSuite(directory); err == nil {
				t.Fatal("a selector that disagrees with its generation was accepted")
			}
		})
	}
	directory := writePublished(t, t.TempDir(), "fixture", []map[string]any{valueCase("a-value", "Alpha", 1)}, nil)
	if _, err := LoadSuite(directory); err != nil {
		t.Fatalf("an agreeing publication was rejected: %v", err)
	}
}

func TestStructuredOutcomeRequiresCompleteDocument(t *testing.T) {
	without := func(item map[string]any, outcomeKey, member string) map[string]any {
		delete(object(t, item[outcomeKey]), member)
		return item
	}
	rejected := map[string]map[string]any{
		"value outcome without value": without(valueCase("no-value", "Alpha", 1), "reference", "value"),
		"issues outcome without issues": without(
			issuesCase("no-issues", []map[string]any{}), "reference", "issues",
		),
		"issues outcome with a null list": func() map[string]any {
			item := issuesCase("null-issues", nil)
			object(t, item["reference"])["issues"] = nil
			return item
		}(),
		"go value outcome without value": func() map[string]any {
			item := valueCase("go-no-value", "Alpha", 1)
			item["go"] = map[string]any{"kind": "value"}
			return item
		}(),
	}
	for name, item := range rejected {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadSuite(writeSuite(t, t.TempDir(), "fixture", []map[string]any{item})); err == nil {
				t.Fatal("an incomplete outcome was accepted")
			}
		})
	}
	accepted := map[string]map[string]any{
		"explicit null value": valueCase("null-value", "Alpha", nil),
		"empty issue list":    issuesCase("empty-issues", []map[string]any{}),
		"false value":         valueCase("false-value", "Alpha", false),
		"empty string value":  valueCase("empty-value", "Alpha", ""),
		"zero value":          valueCase("zero-value", "Alpha", 0),
		"error outcome":       errorCase("an-error", "Alpha", "SyntaxError"),
	}
	for name, item := range accepted {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadSuite(writeSuite(t, t.TempDir(), "fixture", []map[string]any{item})); err != nil {
				t.Fatalf("a complete outcome was rejected: %v", err)
			}
		})
	}
}

func TestCaseFileCarriesOneDocument(t *testing.T) {
	document, err := json.Marshal(valueCase("one", "Alpha", 1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decodeCase(append(append([]byte{}, document...), '\n', ' ', '\n'), versionStructured); err != nil {
		t.Fatalf("trailing whitespace was rejected: %v", err)
	}
	for name, tail := range map[string]string{
		"a second document":   `{"id":"two"}`,
		"a stray token":       `]`,
		"a trailing literal":  `null`,
		"trailing characters": `x`,
	} {
		t.Run(name, func(t *testing.T) {
			data := append(append([]byte{}, document...), []byte("\n"+tail)...)
			if _, err := decodeCase(data, versionStructured); err == nil {
				t.Fatal("a case file with trailing content was accepted")
			}
		})
	}
}

func TestFixConformanceRejectsAnEscapedOutcomeKind(t *testing.T) {
	raw := []byte(`{"id":"escaped","schema":"config.ConfigSchema","input":{"kind":"text","content":"x"},` +
		`"reference":{"kind":"\u0076alue"}}`)
	if _, err := decodeCase(raw, versionStructured); err == nil {
		t.Fatal("a value outcome with an escaped kind and no value member was accepted")
	}
}

// copyNamedSuite copies one published suite under testdata/conformance to a temporary directory.
func copyNamedSuite(t *testing.T, name string) string {
	t.Helper()
	dest := filepath.Join(t.TempDir(), name)
	// #nosec G204 -- The test copies its own fixture with fixed arguments.
	source := filepath.Join(repoRoot(t), "testdata", "conformance", name)
	command := exec.CommandContext(context.Background(), "cp", "-a", source, dest)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("copy: %v: %s", err, output)
	}
	return dest
}

// refreshCaseFile changes one case and reseals its digest and the selector, so only a value check can reject it.
func refreshCaseFile(t *testing.T, directory, caseID string, mutate func(string) string) {
	t.Helper()
	gen := generation(t, directory)
	casePath := filepath.Join(directory, "generations", gen, "cases", caseID+".json")
	raw, err := os.ReadFile(casePath)
	if err != nil {
		t.Fatal(err)
	}
	changed := mutate(string(raw))
	write(t, casePath, changed)
	digest := sha256.Sum256([]byte(changed))

	manifestPath := filepath.Join(directory, "generations", gen, "manifest.json")
	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]any
	if err = json.Unmarshal(manifestRaw, &manifest); err != nil {
		t.Fatal(err)
	}
	for _, entry := range list(t, manifest["cases"]) {
		item := object(t, entry)
		if item["id"] == caseID {
			item["sha256"] = hex.EncodeToString(digest[:])
		}
	}
	body, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	content := string(body) + "\n"
	write(t, manifestPath, content)
	manifestDigest := sha256.Sum256([]byte(content))
	generationDir := filepath.Join(directory, "generations", gen)
	sealed := filepath.Join(directory, "generations", hex.EncodeToString(manifestDigest[:]))
	if err = os.Rename(generationDir, sealed); err != nil {
		t.Fatal(err)
	}

	selectionPath := filepath.Join(directory, "suite.json")
	selectionRaw, err := os.ReadFile(selectionPath)
	if err != nil {
		t.Fatal(err)
	}
	var selection map[string]any
	if err = json.Unmarshal(selectionRaw, &selection); err != nil {
		t.Fatal(err)
	}
	selection["generation"] = hex.EncodeToString(manifestDigest[:])
	selectionBody, err := json.Marshal(selection)
	if err != nil {
		t.Fatal(err)
	}
	write(t, selectionPath, string(selectionBody)+"\n")
}

func TestJournalChainSuiteTamper(t *testing.T) {
	directory := copyNamedSuite(t, journalChainSchema)
	if err := replayOne(directory, nil, subjects(), os.Stderr); err != nil {
		t.Fatalf("the published suite does not replay: %v", err)
	}

	changedByte := filepath.Join(casesDir(t, directory), "intact-chain.json")
	raw, err := os.ReadFile(changedByte)
	if err != nil {
		t.Fatal(err)
	}
	write(t, changedByte, strings.Replace(string(raw), `"ok":true`, `"ok":false`, 1))
	if _, loadErr := LoadSuite(directory); loadErr == nil {
		t.Fatal("a changed case byte was accepted")
	}

	directory = copyNamedSuite(t, journalChainSchema)
	refreshCaseFile(t, directory, "intact-chain", func(content string) string {
		return strings.Replace(content, `"ok":true`, `"ok":false`, 1)
	})
	loaded, err := LoadSuite(directory)
	if err != nil {
		t.Fatalf("a resealed case was not loaded: %v", err)
	}
	if _, replayErr := Replay(loaded, subjects()[journalChainSchema], nil); replayErr == nil {
		t.Fatal("a resealed tampered value was accepted")
	}
}
