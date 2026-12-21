//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

// The documentation sections that describe plan show and approve.
const (
	planDocReadme         = "readme"
	planDocCommands       = "planning"
	planDocViews          = "views"
	planDocDaemon         = "daemon"
	planDocArchitecture   = "architecture"
	planDocFactory        = "factory"
	planDocTooling        = "tooling"
	planDocToolingViews   = "tooling views"
	planDocClassification = "classification"

	planDocRunID          = "11111111-1111-4111-8111-111111111111"
	planDocDigest         = "<plan-digest>"
	planDocSubject        = "uid:1000"
	planDocTime           = "2026-12-09T10:05:00.000Z"
	planDocAlways         = "always"
	planDocPortalRun      = "portal run"
	planDocApproved       = "after approval"
	planDocInvocationHead = "exactl plan "
)

type planDocSection struct{ file, heading string }

func planDocSections() map[string]planDocSection {
	return map[string]planDocSection{
		planDocReadme:         {"README.md", "### Plan approval"},
		planDocCommands:       {"docs/request-planning.md", "## Show and approve a plan"},
		planDocViews:          {"docs/request-planning.md", "## Approved plan view"},
		planDocDaemon:         {"docs/daemon.md", "## Plan control protocol"},
		planDocArchitecture:   {"docs/architecture.md", "## Plan approval path"},
		planDocFactory:        {"docs/factory-model.md", "## Plan approval records"},
		planDocTooling:        {"docs/tooling.md", "## Plan commands"},
		planDocToolingViews:   {"docs/tooling.md", "## Plan views"},
		planDocClassification: {"docs/request-planning.md", "## Planning image and classification"},
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestPlanDocsMatchTheBinary(t *testing.T) {
	t.Parallel()
	docs := readPlanDocs(t)
	t.Run("claims", func(t *testing.T) { assertPlanDocClaims(t, docs) })
	t.Run("approval boundary", func(t *testing.T) { assertPlanDocApprovalBoundary(t, docs) })
	t.Run("readme commands", assertPlanDocReadmeCommands)
	t.Run("syntax", func(t *testing.T) { assertPlanDocSyntax(t, docs) })
	t.Run("refusals", func(t *testing.T) { assertPlanDocRefusals(t, docs) })
	t.Run("limits", func(t *testing.T) { assertPlanDocLimits(t, docs) })
	t.Run("tools", func(t *testing.T) { assertPlanDocTools(t, docs[planDocCommands]) })
	t.Run("request fields", func(t *testing.T) { assertPlanDocRequestFields(t, docs[planDocDaemon]) })
	t.Run("log records", func(t *testing.T) { assertPlanDocLogRecords(t, docs[planDocDaemon]) })
	t.Run("built daemon", func(t *testing.T) { assertPlanDocFlow(t, docs) })
}

func readPlanDocs(t *testing.T) map[string]string {
	t.Helper()
	sections := planDocSections()
	docs := make(map[string]string, len(sections))
	for name, at := range sections {
		docs[name] = docSection(t, at.file, at.heading)
	}
	return docs
}

// docPage returns the text of one documentation page.
func docPage(t *testing.T, file string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(file)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// docSection returns one section, up to the next heading of the same or a higher level.
func docSection(t *testing.T, file, heading string) string {
	t.Helper()
	level := strings.Index(heading, " ")
	var section strings.Builder
	found, fenced := false, false
	for line := range strings.Lines(docPage(t, file)) {
		title := !fenced && strings.HasPrefix(line, "#")
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenced = !fenced
		}
		if title && found && strings.Index(line, " ") <= level {
			break
		}
		found = found || title && strings.TrimRight(line, "\n") == heading
		if found {
			section.WriteString(line)
		}
	}
	if !found {
		t.Fatalf("%s has no section %q", file, heading)
	}
	return section.String()
}

var (
	planDocForbidden = regexp.MustCompile(
		`Phase [0-9]|\bD-[0-9]{3}|TypeScript|\bDeno\b|exaix-dev-docs|parent repository|(?i:conformance)`)
	planDocEffects       = regexp.MustCompile(`(?i:execut|schedul|worker)|\bGit\b`)
	planDocNegation      = regexp.MustCompile(`(?i:\b(no|not|never|without|nothing)\b)`)
	planDocCode          = regexp.MustCompile("(?s)```.*?```|`[^`]*`")
	planDocSentence      = regexp.MustCompile(`\.\s+|\n\n|\n[|-] `)
	planDocSpan          = regexp.MustCompile("`([^`]*)`")
	planDocByteMax       = regexp.MustCompile(`at most (\d+) bytes`)
	planDocStaleApproval = regexp.MustCompile(`(?i)\bdoes not approve\b`)
)

// planDocSpans returns the inline code spans of text that holds no fenced block.
func planDocSpans(text string) []string {
	matches := planDocSpan.FindAllStringSubmatch(strings.Join(strings.Fields(text), " "), -1)
	spans := make([]string, 0, len(matches))
	for _, match := range matches {
		spans = append(spans, match[1])
	}
	return spans
}

// planDocBetween returns the text after start and before the next end, with single spaces.
func planDocBetween(t *testing.T, text, start, end string) string {
	t.Helper()
	_, rest, found := strings.Cut(strings.Join(strings.Fields(text), " "), start)
	part, _, closed := strings.Cut(rest, end)
	if !found || !closed {
		t.Fatalf("no text between %q and %q", start, end)
	}
	return part
}

// assertPlanDocClaims refuses a port term, and any sentence that names execution, a scheduler, Git or a
// worker without a negation.
func assertPlanDocClaims(t *testing.T, docs map[string]string) {
	t.Helper()
	for name, text := range docs {
		if found := planDocForbidden.FindString(text); found != "" {
			t.Errorf("%s section names %q", name, found)
		}
		for _, sentence := range planDocSentence.Split(planDocCode.ReplaceAllString(text, "x"), -1) {
			if planDocEffects.MatchString(sentence) && !planDocNegation.MatchString(sentence) {
				t.Errorf("%s section makes an execution claim: %q", name, sentence)
			}
		}
	}
	for _, name := range []string{planDocReadme, planDocCommands, planDocArchitecture, planDocFactory} {
		if !strings.Contains(docs[name], string(leaf.RunStateAwaitingPlanApproval)) {
			t.Errorf("%s section does not state that the run stays awaiting_plan_approval", name)
		}
	}
}

// assertPlanDocApprovalBoundary rejects stale wording that this release does not approve a plan and
// requires the planning classification section to state the recorded approval and execution boundary.
func assertPlanDocApprovalBoundary(t *testing.T, docs map[string]string) {
	t.Helper()
	for _, file := range []string{
		"README.md",
		"docs/architecture.md",
		"docs/daemon.md",
		"docs/request-planning.md",
		"docs/factory-model.md",
		"docs/tooling.md",
	} {
		if found := planDocStaleApproval.FindString(docPage(t, file)); found != "" {
			t.Errorf("%s states %q; this release records approval through plan.approve", file, found)
		}
	}
	section := strings.Join(strings.Fields(docs[planDocClassification]), " ")
	for _, claim := range []string{
		"planning flow ends at `awaiting_plan_approval`",
		"`exactl plan approve` records approval through `plan.approve`",
		"this release does not execute the plan",
	} {
		if !strings.Contains(section, claim) {
			t.Errorf("classification section omits %q", claim)
		}
	}
}

func assertPlanDocReadmeCommands(t *testing.T) {
	t.Helper()
	commands := docSection(t, "README.md", "## Commands")
	for _, syntax := range []string{planShowSyntax, planApproveSyntax} {
		if !strings.Contains(commands, "- `"+syntax+"`") {
			t.Errorf("README command list omits %q", syntax)
		}
	}
}

// assertPlanDocSyntax compares the documented syntax with the usage lines of the built binary and parses
// every documented invocation.
func assertPlanDocSyntax(t *testing.T, docs map[string]string) {
	t.Helper()
	binary := buildBinary(t)
	for _, verb := range []string{planShowWord, planApproveWord} {
		got := runExactl(t, binary, "plan", verb)
		syntax, found := strings.CutPrefix(strings.TrimRight(got.stderr, "\n"), "usage: ")
		if got.code != wantUsage || !found || !strings.Contains(docs[planDocTooling], "\n"+syntax+"\n") {
			t.Errorf("tooling section omits the %s syntax of %+v", verb, got)
		}
	}
	for _, name := range []string{planDocReadme, planDocCommands, planDocTooling} {
		assertPlanDocInvocations(t, name, docs[name])
	}
}

func planDocInvocations(text string) []string {
	var lines []string
	for line := range strings.Lines(text) {
		if rest, found := strings.CutPrefix(strings.TrimSpace(line), planDocInvocationHead); found &&
			!strings.Contains(rest, "[") {
			lines = append(lines, rest)
		}
	}
	return lines
}

func assertPlanDocInvocations(t *testing.T, name, text string) {
	t.Helper()
	invocations := planDocInvocations(text)
	if len(invocations) < 2 {
		t.Errorf("%s section documents %d plan invocations", name, len(invocations))
	}
	for _, line := range invocations {
		args := strings.Fields(strings.ReplaceAll(line, planDocDigest, strings.Repeat("a", 64)))
		if _, ok := parsePlanOptions(args[1:], args[0]); !ok {
			t.Errorf("documented invocation does not parse: %q", line)
		}
	}
}

// planDocTable returns the data rows of the table whose first header cell is head, without code marks.
func planDocTable(t *testing.T, text, head string) [][]string {
	t.Helper()
	var rows [][]string
	inTable := false
	for line := range strings.Lines(text) {
		cells := strings.Split(strings.Trim(strings.TrimSpace(line), "|"), "|")
		for index := range cells {
			cells[index] = strings.ReplaceAll(strings.TrimSpace(cells[index]), "`", "")
		}
		switch {
		case !strings.HasPrefix(line, "|"):
			inTable = false
		case cells[0] == head:
			inTable = true
		case inTable && !strings.HasPrefix(cells[0], "-"):
			rows = append(rows, cells)
		}
	}
	if len(rows) == 0 {
		t.Fatalf("no %q table", head)
	}
	return rows
}

func planDocColumn(t *testing.T, text, head string) []string {
	t.Helper()
	rows := planDocTable(t, text, head)
	column := make([]string, 0, len(rows))
	for _, row := range rows {
		column = append(column, row[0])
	}
	return column
}

// planDocDaemonReasons are the refusal reasons that the daemon answers for a plan operation.
func planDocDaemonReasons() []string {
	return []string{
		daemon.PlanReasonBadRequest, daemon.PlanReasonNotFound, daemon.PlanReasonUnauthorized,
		daemon.PlanReasonStateConflict, daemon.PlanReasonStaleDigest, daemon.PlanReasonUnsupportedRepository,
		daemon.PlanReasonApprovalBindingMissing, daemon.PlanReasonUnsupportedExecutionPlan,
		daemon.PlanReasonUnsupportedExecutionTool, daemon.PlanReasonStoreError, daemon.ControlReasonNotReady,
		daemon.ControlReasonStopping, daemon.ControlReasonBusy,
	}
}

func assertPlanDocRefusals(t *testing.T, docs map[string]string) {
	t.Helper()
	documented := map[string]int{}
	for _, row := range planDocTable(t, docs[planDocCommands], "Reason") {
		code, err := strconv.Atoi(row[1])
		if err != nil {
			t.Fatalf("reason row %q: %v", row, err)
		}
		documented[row[0]] = code
	}
	notRunning, unavailable := daemonhost.ErrNotRunning.Error(), daemonhost.ErrControlUnavailable.Error()
	want := append(planDocDaemonReasons(), notRunning, unavailable)
	if len(documented) != len(want) {
		t.Errorf("documented reasons = %v, want %v", documented, want)
	}
	listed := planDocSpans(planDocBetween(t, docs[planDocDaemon], "The reasons are", ". "))
	reasons := planDocDaemonReasons()
	slices.Sort(listed)
	slices.Sort(reasons)
	if !slices.Equal(listed, reasons) {
		t.Errorf("daemon section reasons = %v, want %v", listed, reasons)
	}
	assertPlanDocExitStatuses(t, documented)
	assertPlanDocExitTable(t, docs[planDocTooling])
}

// assertPlanDocExitStatuses gives the built binary each documented reason from a stub control server.
func assertPlanDocExitStatuses(t *testing.T, documented map[string]int) {
	t.Helper()
	binary := buildBinary(t)
	root, config := planCLIRoot(t)
	show := func() result {
		return runExactl(t, binary, "plan", "show", planDocRunID, "--config", config)
	}
	requirePlanDocExit(t, documented, daemonhost.ErrNotRunning.Error(), show())
	server := &planCLIServer{}
	serveControlSocket(t, root, currentUID(t), server)
	for _, reason := range planDocDaemonReasons() {
		server.answer(daemon.ControlResponse{Reason: reason})
		requirePlanDocExit(t, documented, reason, show())
	}
	// A success without a plan is not a plan reply.
	server.answer(daemon.ControlResponse{OK: true})
	requirePlanDocExit(t, documented, daemonhost.ErrControlUnavailable.Error(), show())
}

func requirePlanDocExit(t *testing.T, documented map[string]int, reason string, got result) {
	t.Helper()
	if want, found := documented[reason]; !found || got != (result{code: want, stderr: reason + "\n"}) {
		t.Errorf("%s = %+v, documented exit %d (%t)", reason, got, want, found)
	}
}

// assertPlanDocExitTable requires each documented exit status to keep its meaning.
func assertPlanDocExitTable(t *testing.T, tooling string) {
	t.Helper()
	row := func(code int, meaning ...string) []string {
		return []string{strconv.Itoa(code), strings.Join(meaning, " or ")}
	}
	want := [][]string{
		row(exitOK, "Prints the plan result"),
		row(exitFailure, "The configuration, the workspace root, the runtime directory"+
			" or the request ID generation failed"),
		row(exitUsage, "Usage error", daemon.PlanReasonBadRequest),
		row(exitPlanNotFound, daemon.PlanReasonNotFound),
		row(exitPlanRefused, "Another refusal by the daemon"),
		row(exitDaemonUnavailable, daemonhost.ErrNotRunning.Error(), daemonhost.ErrControlUnavailable.Error()),
	}
	if got := planDocTable(t, tooling, "Exit"); !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("documented exit statuses = %q, want %q", got, want)
	}
}

// assertPlanDocRequestFields compares the documented members of each plan operation with the members that the
// built binary sends.
func assertPlanDocRequestFields(t *testing.T, protocol string) {
	t.Helper()
	binary := buildBinary(t)
	root, config := planCLIRoot(t)
	server := &planCLIServer{}
	serveControlSocket(t, root, currentUID(t), server)
	server.answer(daemon.ControlResponse{Reason: daemon.PlanReasonNotFound})
	for _, args := range [][]string{
		{planShowWord, planDocRunID},
		{planApproveWord, planDocRunID, planDigestFlag, strings.Repeat("a", 64)},
	} {
		runExactl(t, binary, append(append([]string{planWord}, args...), configPathFlag, config)...)
	}
	common := planDocSpans(planDocBetween(t, protocol, "Each line also has", ". "))
	documented := map[string][]string{}
	for _, row := range planDocTable(t, protocol, "Operation") {
		names := strings.Fields(strings.NewReplacer(",", " ", " and ", " ").Replace(row[1]))
		documented[row[0]] = slices.Sorted(slices.Values(append(names, common...)))
	}
	sent := map[string][]string{}
	for _, req := range server.requests() {
		sent[req.Op] = slices.Sorted(slices.Values(setJSONMembers(req)))
	}
	if !maps.EqualFunc(documented, sent, slices.Equal) {
		t.Errorf("documented request fields = %v, sent %v", documented, sent)
	}
}

// setJSONMembers returns the JSON names of the fields of one struct that hold a value.
func setJSONMembers(value any) []string {
	var names []string
	for field, member := range reflect.ValueOf(value).Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if name != "-" && !member.IsZero() {
			names = append(names, name)
		}
	}
	return names
}

// assertPlanDocLogRecords makes a built daemon write each plan log record and the view failure row, and
// compares their members with the documented ones.
func assertPlanDocLogRecords(t *testing.T, protocol string) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("a read-only directory does not stop the superuser")
	}
	f := newPlanFixture(t)
	// Without the Plans source the approval cannot publish its view.
	if err := os.Remove(f.path("Workspace", "Plans", planControllerView)); err != nil {
		t.Fatal(err)
	}
	d := f.start(t)
	restore := f.lockStaleGrantSlot(t)
	if got := f.exactl(t, f.approveArgs("approve-refused", f.digest)...); got.code != exitPlanRefused {
		t.Fatalf("approval with a locked grant directory = %+v", got)
	}
	restore()
	f.approve(t, "approve-after-refusal")
	d.stop()
	assertPlanDocRecordMembers(t, protocol, d.logs.String())
	rows := f.rows(t)
	index := slices.IndexFunc(rows, func(row daemonActivityRow) bool {
		return row.ActionType == daemon.EventPlanViewWriteFailed
	})
	if index < 0 {
		t.Fatal("no view failure row")
	}
	assertPlanDocNames(t, "view failure row", jsonMemberNames(t, rows[index].Payload),
		planDocSpans(planDocBetween(t, protocol, "view was not published. The payload has", "|")))
}

// lockStaleGrantSlot publishes a grant slot that no approval names and makes its directory read-only, so
// its removal fails. The returned function makes the directory writable again.
func (f planFixture) lockStaleGrantSlot(t *testing.T) func() {
	t.Helper()
	const stale = "grant-22222222-2222-4222-8222-222222222222"
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		publishRunSlot(t, runs, planControllerRunID, l1.RunSlotGrant, stale, []byte(stale))
	})
	var dir string
	err := filepath.WalkDir(f.root, func(name string, entry fs.DirEntry, err error) error {
		if err == nil && entry.Name() == stale {
			dir = filepath.Dir(name)
		}
		return err
	})
	if err != nil || dir == "" {
		t.Fatalf("stale grant slot directory = %q, %v", dir, err)
	}
	chmod := func(mode fs.FileMode) {
		if chmodErr := os.Chmod(dir, mode); chmodErr != nil {
			t.Fatal(chmodErr)
		}
	}
	chmod(0o500)
	t.Cleanup(func() { chmod(0o700) })
	return func() { chmod(0o700) }
}

// assertPlanDocRecordMembers compares the documented list of log records with the records in the daemon log.
func assertPlanDocRecordMembers(t *testing.T, protocol, logs string) {
	t.Helper()
	members := map[string][]string{}
	for line := range strings.Lines(logs) {
		var record struct {
			Msg string `json:"msg"`
		}
		if json.Unmarshal([]byte(line), &record) != nil {
			continue
		}
		members[record.Msg] = slices.DeleteFunc(jsonMemberNames(t, line), func(name string) bool {
			return name == "time" || name == "level" || name == "msg"
		})
	}
	var written []string
	for _, name := range []string{
		daemon.RecordPlanApproved, daemon.RecordPlanViewWriteFailed, daemon.RecordPlanGrantSlotCleanupFailed,
	} {
		written = append(append(written, name), members[name]...)
	}
	assertPlanDocNames(t, "log record", written,
		planDocSpans(planDocBetween(t, protocol, "log records:", ". ")))
}

func assertPlanDocLimits(t *testing.T, docs map[string]string) {
	t.Helper()
	documentBytes := fmt.Sprintf("%d MiB", schemas.DefaultLimits().MaxDocumentBytes>>20)
	for name, values := range map[string][]string{
		planDocDaemon: {
			fmt.Sprintf("`%d` bytes", daemon.MaxPlanControlRequestBytes),
			fmt.Sprintf("`%d` bytes", daemon.MaxPlanControlResponseBytes),
			fmt.Sprintf("%d seconds", int(daemon.PlanControlDeadline.Seconds())),
			daemon.ControlOpPlanShow, daemon.ControlOpPlanApprove, daemon.EventPlanApproved,
			daemon.EventPlanViewWriteFailed, daemon.RecordPlanGrantSlotCleanupFailed,
		},
		planDocFactory: {fmt.Sprintf("%d minutes", int(daemon.ApprovalGrantTTL.Minutes()))},
		planDocViews: {
			fmt.Sprintf("`%d` nesting levels", schemas.DefaultLimits().MaxNestingDepth),
			fmt.Sprintf("`%d` entries", schemas.DefaultLimits().MaxCollectionEntries),
			documentBytes, fmt.Sprintf("`_1` to `_%d`", l0.PlanArchiveMaxCollision), daemon.EventPlanViewWriteFailed,
			daemon.PlanViewReasonInvalidRequest, daemon.PlanViewReasonSourceUnreadable,
			daemon.PlanViewReasonRenderFailed, daemon.PlanViewReasonArchiveFailed,
			daemon.PlanViewReasonActiveFailed, daemon.PlanViewReasonSourceRemoveFailed,
			daemon.PlanViewReasonCanceled, daemon.PlanViewReasonDeadline, daemon.PlanViewReasonWriteFailed,
		},
	} {
		for _, value := range values {
			if !strings.Contains(docs[name], value) {
				t.Errorf("%s section omits %q", name, value)
			}
		}
	}
}

// assertPlanDocTools requires the documented tool list to be exactly the names that approval accepts.
func assertPlanDocTools(t *testing.T, commands string) {
	t.Helper()
	_, list, found := strings.Cut(commands, "```text\n")
	list, _, closed := strings.Cut(list, "```")
	if !found || !closed {
		t.Fatal("no tool list")
	}
	documented := strings.Fields(list)
	var accepted []string
	for _, tool := range leaf.ExecutionToolNames() {
		if l0.ValidateApprovalPlan(planWithTool(tool)) == nil {
			accepted = append(accepted, tool)
		}
	}
	slices.Sort(documented)
	slices.Sort(accepted)
	if !slices.Equal(documented, accepted) {
		t.Errorf("documented tools = %v, want %v", documented, accepted)
	}
}

func planWithTool(tool string) schemas.Plan {
	return schemas.Plan{Steps: schemas.Set([]schemas.PlanStep{{
		Step: 1, Actions: schemas.Set([]schemas.PlanAction{{Tool: tool}}),
	}})}
}

// jsonMemberNames returns the member names of one JSON object in their order.
func jsonMemberNames(t *testing.T, raw string) []string {
	t.Helper()
	decoder := jsontext.NewDecoder(strings.NewReader(raw))
	if _, err := decoder.ReadToken(); err != nil {
		t.Fatal(err)
	}
	var names []string
	for decoder.PeekKind() == '"' {
		token, err := decoder.ReadToken()
		if err != nil {
			t.Fatal(err)
		}
		names = append(names, token.String())
		if err = decoder.SkipValue(); err != nil {
			t.Fatal(err)
		}
	}
	return names
}

func jsonTags(value any) []string {
	var names []string
	for field := range reflect.TypeOf(value).Fields() {
		name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		names = append(names, name)
	}
	return names
}

func planTextNames(output string) []string {
	var names []string
	for line := range strings.Lines(output) {
		name, _, _ := strings.Cut(line, ":")
		names = append(names, name)
	}
	return names
}

// documentedFields returns the documented result fields that are present in one of the given cases.
func documentedFields(t *testing.T, commands string, present ...string) []string {
	t.Helper()
	var names []string
	for _, row := range planDocTable(t, commands, "Field") {
		if slices.Contains(present, row[1]) {
			names = append(names, row[0])
		}
	}
	return names
}

// assertPlanDocFlow runs the documented commands against a built daemon and compares what it prints,
// writes and journals with the documentation.
func assertPlanDocFlow(t *testing.T, docs map[string]string) {
	t.Helper()
	commands := docs[planDocCommands]
	all := documentedFields(t, commands, planDocAlways, planDocPortalRun, planDocApproved)
	if tags := jsonTags(daemon.PlanResult{}); !slices.Equal(all, tags) {
		t.Errorf("documented result fields = %v, want %v", all, tags)
	}
	views := strings.Split(docs[planDocViews], "```yaml\n")
	if len(views) != 3 {
		t.Fatalf("approved view section has %d yaml blocks, want 2", len(views)-1)
	}
	source, _, _ := strings.Cut(views[1], "```")
	approved, _, _ := strings.Cut(views[2], "```")

	f := newPlanFixture(t)
	f.writeView(t, "Plans", source)
	f.writeView(t, "Active", planPreviousActive)
	d := f.start(t)
	defer d.stop()

	before := f.exactl(t, "show", string(planControllerRunID))
	assertPlanDocNames(t, "show", planTextNames(before.stdout),
		documentedFields(t, commands, planDocAlways, planDocPortalRun))
	workspace := f.exactl(t, "show", string(planWorkspaceRunID))
	assertPlanDocNames(t, "workspace show", planTextNames(workspace.stdout),
		documentedFields(t, commands, planDocAlways))

	result := runPlanDocInvocations(t, f, commands)
	assertPlanDocNames(t, "approved show", planTextNames(f.exactl(t, "show", string(planControllerRunID)).stdout), all)
	assertPlanDocPreimage(t, docs[planDocFactory], result.ValidationDigest)
	approved = strings.NewReplacer(planDocSubject, string(result.ApprovedBy), planDocTime, result.ApprovedAt).
		Replace(approved)
	paths := assertPlanDocViews(t, f, docs[planDocViews], result, approved)
	assertPlanDocViewNames(t, f, docs, result, paths)
	assertPlanDocRecords(t, f, docs, result)
}

func assertPlanDocNames(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s fields = %v, documented %v", what, got, want)
	}
}

// runPlanDocInvocations runs each documented command in order and returns the approval.
func runPlanDocInvocations(t *testing.T, f planFixture, commands string) daemon.PlanResult {
	t.Helper()
	replacer := strings.NewReplacer(planDocRunID, string(planControllerRunID), planDocDigest, string(f.digest))
	var approval daemon.PlanResult
	approvals := 0
	for _, line := range planDocInvocations(commands) {
		args := strings.Fields(replacer.Replace(line))
		got := f.exactl(t, args...)
		if got.code != wantOK || got.stderr != "" {
			t.Fatalf("documented %q = %+v", line, got)
		}
		if args[0] == planApproveWord {
			approvals++
		}
		if args[0] == planApproveWord && slices.Contains(args, configJSON) {
			approval = decodePlanOutput(t, got.stdout)
		}
	}
	// The second documented approval repeats the request ID, so it is a replay.
	if approvals != 2 || approval.ApprovalGrantID == "" {
		t.Fatalf("documented approvals = %d, result %+v", approvals, approval)
	}
	return approval
}

func assertPlanDocPreimage(t *testing.T, factory string, want leaf.Digest) {
	t.Helper()
	sum := sha256.Sum256([]byte("exaix.validation.v1\x00" + strings.TrimSpace(fencedBlock(t, factory, "json"))))
	if got := hex.EncodeToString(sum[:]); got != string(want) {
		t.Errorf("documented preimage hashes to %s, the daemon shows %s", got, want)
	}
}

// planDocStamp is the approval time as an archive file name holds it.
func planDocStamp(approvedAt string) string {
	return strings.NewReplacer(":", "-", ".", "-").Replace(approvedAt)
}

// assertPlanDocViews reads the three documented view paths after one approval and returns them.
func assertPlanDocViews(
	t *testing.T, f planFixture, views string, approval daemon.PlanResult, approved string,
) map[string]string {
	t.Helper()
	replacer := strings.NewReplacer(
		"<workspace>", f.path("Workspace"), "<paths.plans>", "Plans", "<paths.active>", "Active",
		"<paths.archive>", "Archive", "<request-id>", string(approval.RequestID),
		"<timestamp>", planDocStamp(approval.ApprovedAt))
	paths := map[string]string{}
	for _, row := range planDocTable(t, views, "View") {
		paths[row[0]] = replacer.Replace(row[1])
	}
	for name, want := range map[string]string{"Active view": approved, "Archived Active view": planPreviousActive} {
		if got, err := os.ReadFile(paths[name]); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, documented %q", name, got, err, want)
		}
	}
	if _, err := os.Stat(paths["Plans source"]); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Plans source = %v, want it removed", err)
	}
	return paths
}

// assertPlanDocViewNames compares the paths of the README and the file names of the tooling document with
// the files that one approval used.
func assertPlanDocViewNames(
	t *testing.T, f planFixture, docs map[string]string, approval daemon.PlanResult, paths map[string]string,
) {
	t.Helper()
	general := strings.NewReplacer(
		f.root+"/", "", string(approval.RequestID), "<request-id>", planDocStamp(approval.ApprovedAt), "<timestamp>")
	active := general.Replace(paths["Active view"])
	archived := general.Replace(paths["Archived Active view"])
	located := slices.DeleteFunc(planDocSpans(docSection(t, "README.md", "### Plan approval")),
		func(span string) bool { return !strings.HasPrefix(span, "Workspace/") })
	assertPlanDocNames(t, "README view path", located,
		[]string{active, archived, path.Dir(general.Replace(paths["Plans source"])) + "/"})

	at, err := time.Parse(daemon.PlanApprovalTimestampLayout, approval.ApprovedAt)
	if err != nil {
		t.Fatal(err)
	}
	stem := func(collision int) string {
		name, nameErr := l0.ApprovedArchiveName(string(approval.RequestID), at, collision)
		if nameErr != nil {
			t.Fatal(nameErr)
		}
		return strings.TrimSuffix(name, path.Ext(name))
	}
	suffix := func(collision int) string { return strings.TrimPrefix(stem(collision), stem(0)) }
	assertPlanDocNames(t, "tooling view name", planDocSpans(docs[planDocToolingViews]), []string{
		planDocInvocationHead + planApproveWord, path.Base(active), path.Base(archived),
		suffix(1), suffix(l0.PlanArchiveMaxCollision),
	})
}

// assertPlanDocRecords compares the documented keys and fixed values with the stored grant, the approval row
// and the approval reply.
func assertPlanDocRecords(t *testing.T, f planFixture, docs map[string]string, approval daemon.PlanResult) {
	t.Helper()
	factory := docs[planDocFactory]
	grant := f.grantBytes(t, approval.ApprovalGrantID)
	assertPlanDocNames(t, "grant", jsonMemberNames(t, string(grant)), planDocColumn(t, factory, "Grant key"))
	assertPlanDocBaseBound(t, factory, grant)
	rows := f.rows(t)
	index := slices.IndexFunc(rows, func(row daemonActivityRow) bool {
		return row.ActionType == daemon.EventPlanApproved
	})
	if index < 0 {
		t.Fatal("no approval row")
	}
	documented := planDocColumn(t, factory, "Payload key")
	assertPlanDocNames(t, "approval row", jsonMemberNames(t, rows[index].Payload), documented)
	assertPlanDocNames(t, "approval state", jsonTags(l1.PlanApprovalState{}), documented)
	var payload l1.PlanApprovalState
	if err := json.Unmarshal([]byte(rows[index].Payload), &payload); err != nil {
		t.Fatal(err)
	}
	value := func(key string) string { return planDocCell(t, factory, "Payload key", key, 1) }
	assertPlanDocNames(t, "approval row value", []string{payload.Outcome, payload.Via},
		[]string{value("outcome"), value("via")})
	commands := docs[planDocCommands]
	assertPlanDocNames(t, "approval reply value", []string{approval.Outcome, approval.Via},
		[]string{planDocCell(t, commands, "Field", "outcome", 2), planDocCell(t, commands, "Field", "via", 2)})
}

// planDocCell returns one cell of the row that starts with key.
func planDocCell(t *testing.T, text, head, key string, column int) string {
	t.Helper()
	for _, row := range planDocTable(t, text, head) {
		if row[0] == key {
			return row[column]
		}
	}
	t.Fatalf("%q table has no row %q", head, key)
	return ""
}

// assertPlanDocBaseBound requires the grant decoder to accept exactly the documented base revision length.
func assertPlanDocBaseBound(t *testing.T, factory string, grant []byte) {
	t.Helper()
	found := planDocByteMax.FindStringSubmatch(planDocCell(t, factory, "Grant key", "base_revision", 1))
	if found == nil {
		t.Fatal("base_revision row states no byte bound")
	}
	bound, err := strconv.Atoi(found[1])
	if err != nil {
		t.Fatal(err)
	}
	var members map[string]any
	if err = json.Unmarshal(grant, &members); err != nil {
		t.Fatal(err)
	}
	for length, accepted := range map[int]bool{bound: true, bound + 1: false} {
		members["base_revision"] = strings.Repeat("a", length)
		raw, marshalErr := json.Marshal(members)
		if marshalErr != nil {
			t.Fatal(marshalErr)
		}
		_, decodeErr := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
		if (decodeErr == nil) != accepted {
			t.Errorf("base_revision of %d bytes: %v, documented bound %d", length, decodeErr, bound)
		}
	}
}
