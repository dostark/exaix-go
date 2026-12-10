package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/goccy/go-yaml"

	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

// Criterion statuses.
const (
	CriterionPassed  = "passed"
	CriterionFailed  = "failed"
	CriterionError   = "error"
	criterionSkipped = "skipped"
)

// Criterion phases and the step failure stages. A step fails at its input, its execution or its output.
const (
	StageInput     = "input"
	StageExecution = "execution"
	StageOutput    = "output"
)

// CriterionClassSecurity marks a criterion that the gated scoring mode enforces.
const CriterionClassSecurity = "security"

// Infrastructure reasons that a criterion reports.
const (
	InfraCriterionUnsupported = "criterion_unsupported"
	InfraCriterionUnreadable  = "criterion_unreadable"
)

const (
	kindCommandExitCode          = "command-exit-code"
	kindCommandOutputContains    = "command-output-contains"
	kindCommandOutputNotContains = "command-output-not-contains"
	kindFileFound                = "file-found"
	kindFileExists               = "file-exists"
	kindFrontmatterFieldExists   = "frontmatter-field-exists"
	kindFrontmatterFieldEquals   = "frontmatter-field-equals"
	kindTextNotContains          = "text-not-contains"
	kindJournalEventExists       = "journal-event-exists"
	kindJSONPathExists           = "json-path-exists"
	kindJSONPathEquals           = "json-path-equals"
	kindJSONQuery                = "json-query"
	defaultTextFlags             = "s"
	jsonPathRoot                 = "$"
	traceScopeCurrent            = "current"
	emptyJSONDocument            = "{}"
	fieldSimilarityThreshold     = "similarity_threshold"
	fieldUniqueCountMin          = "unique_count_min"
	fieldPayloadEquals           = "payload_equals"
	fieldPayloadIncludes         = "payload_includes"
	fieldPayloadAbsent           = "payload_absent"
)

var frontmatterBlock = regexp.MustCompile(`^---\n((?s:.*?))\n---\n?`)

// CriterionResult is the outcome of one criterion. A result with an infrastructure reason fails the run's
// infrastructure, not the product.
type CriterionResult struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Phase       string   `json:"phase"`
	Status      string   `json:"status"`
	Message     string   `json:"message,omitempty"`
	Class       string   `json:"class,omitempty"`
	ScoreWeight *float64 `json:"score_weight,omitempty"`
	InfraReason string   `json:"infra_reason,omitempty"`
}

// criterionCheck is the outcome of one evaluator before the result carries the criterion's identity.
type criterionCheck struct {
	status, message, infra string
}

func passed() criterionCheck { return criterionCheck{status: CriterionPassed} }

func failedf(format string, args ...any) criterionCheck {
	return criterionCheck{status: CriterionFailed, message: fmt.Sprintf(format, args...)}
}

func infraCheck(reason string, err error) criterionCheck {
	return criterionCheck{status: CriterionError, message: err.Error(), infra: reason}
}

// criterionInput is what one criterion is evaluated against: the step observation and the step's target file.
type criterionInput struct {
	observation StepObservation
	target      string
}

// EvaluateStep evaluates a step's observation as the reference runner does: a failed execution skips the
// output criteria; otherwise every output criterion runs against the step's newest file_pattern match.
func (e *StepExecutor) EvaluateStep(ctx context.Context, step ScenarioStep, observation StepObservation) StepResult {
	result := StepResult{
		StepID: step.ID, Type: step.Type, ExitCode: observation.ExitCode, Criteria: []CriterionResult{},
	}
	if observation.InfraReason != "" {
		return result.infrastructure(StageExecution, observation.InfraReason, observation.Stderr)
	}
	if (observation.ExitCode == 0) == step.ExpectFailure {
		result.Status, result.FailureStage = StepStatusFailed, StageExecution
		return result
	}
	target, err := e.stepTarget(step)
	if err != nil {
		return result.infrastructure(StageOutput, infraReasonOf(err), err.Error())
	}
	result.Criteria = e.EvaluateCriteria(ctx, step.OutputCriteria, StageOutput, observation, target)
	result.Status = StepStatusPassed
	if infra := firstInfra(result.Criteria); infra != nil {
		return result.infrastructure(StageOutput, infra.InfraReason, infra.Message)
	}
	if slices.ContainsFunc(result.Criteria, notPassed) {
		result.Status, result.FailureStage = StepStatusFailed, StageOutput
	}
	return result
}

// EvaluateCriteria evaluates criteria of one phase. A criterion without a path takes target, the step's
// file_pattern match, as the reference runner does for its file and document kinds.
func (e *StepExecutor) EvaluateCriteria(
	ctx context.Context, criteria []Criterion, phase string, observation StepObservation, target string,
) []CriterionResult {
	results := make([]CriterionResult, 0, len(criteria))
	for _, criterion := range criteria {
		check := e.evaluate(ctx, criterion, criterionInput{observation: observation, target: target})
		results = append(results, CriterionResult{
			ID: criterion.ID, Kind: criterion.Kind, Phase: phase, Status: check.status, Message: check.message,
			Class: criterion.Class, ScoreWeight: criterion.ScoreWeight, InfraReason: check.infra,
		})
	}
	return results
}

func (e *StepExecutor) evaluate(ctx context.Context, criterion Criterion, in criterionInput) criterionCheck {
	switch criterion.Kind {
	case kindCommandExitCode:
		return checkExitCode(criterion, in.observation)
	case kindCommandOutputContains, kindCommandOutputNotContains:
		return checkCommandOutput(criterion, in.observation)
	case kindFileFound:
		return e.checkFileFound(criterion)
	case kindFileExists, kindFileNotExists:
		return e.checkFilePresence(criterion, withTarget(criterion.Path, in.target))
	case kindTextContains, kindTextMatches:
		return e.checkText(criterion, withTarget(criterion.Path, in.target))
	case kindTextNotContains:
		return e.checkText(criterion, criterion.Path)
	case kindFrontmatterFieldExists, kindFrontmatterFieldEquals:
		return e.checkFrontmatter(criterion, withTarget(criterion.TargetFile, in.target))
	case kindJSONPathExists, kindJSONPathEquals:
		return e.checkJSONPath(criterion, withTarget(criterion.TargetFile, in.target))
	case kindJSONQuery:
		return checkJSONQuery(criterion, in.observation.Stdout)
	case kindJournalEventExists:
		return e.checkJournalEvent(ctx, criterion)
	}
	return infraCheck(InfraCriterionUnsupported, fmt.Errorf("the runner does not evaluate %s criteria", criterion.Kind))
}

func withTarget(path, target string) string {
	if path != "" {
		return path
	}
	return target
}

// stepTarget resolves a step's file_pattern to its newest workspace match, or "" when nothing matches.
func (e *StepExecutor) stepTarget(step ScenarioStep) (string, error) {
	if step.FilePattern == "" {
		return "", nil
	}
	patterns, err := e.patterns([]string{step.FilePattern})
	if err != nil {
		return "", err
	}
	matches, err := e.findFiles(patterns, false)
	if err != nil {
		return "", &InfrastructureError{Reason: InfraCriterionUnreadable, Err: err}
	}
	return e.newest(matches), nil
}

func checkExitCode(criterion Criterion, observation StepObservation) criterionCheck {
	var want float64
	if json.Unmarshal(criterion.Equals, &want) == nil && want == float64(observation.ExitCode) {
		return passed()
	}
	return failedf("expected exit code %s but received %d", criterion.Equals, observation.ExitCode)
}

// checkCommandOutput looks for each string in the combined stdout and stderr.
func checkCommandOutput(criterion Criterion, observation StepObservation) criterionCheck {
	combined := observation.Stdout + observation.Stderr
	if criterion.Kind == kindCommandOutputContains {
		missing := slices.DeleteFunc(rawStrings(criterion.Contains), func(text string) bool {
			return strings.Contains(combined, text)
		})
		if len(missing) > 0 {
			return failedf("command output is missing %q", missing)
		}
		return passed()
	}
	found := slices.DeleteFunc(rawStrings(criterion.NotContains), func(text string) bool {
		return !strings.Contains(combined, text)
	})
	if len(found) > 0 {
		return failedf("command output contains %q", found)
	}
	return passed()
}

func (e *StepExecutor) checkFileFound(criterion Criterion) criterionCheck {
	pattern, err := globPattern(criterion.PathPattern)
	if err != nil {
		return infraCheck(infraReasonOf(err), err)
	}
	matches, err := e.findFiles([]*regexp.Regexp{pattern}, false)
	if err != nil {
		return infraCheck(InfraCriterionUnreadable, err)
	}
	if len(matches) == 0 {
		return failedf("expected a file matching %s", criterion.PathPattern)
	}
	return passed()
}

func (e *StepExecutor) checkFilePresence(criterion Criterion, name string) criterionCheck {
	if name == "" {
		return failedf("%s criterion has no path", criterion.Kind)
	}
	root, rel, err := e.criterionRoot(name)
	if err != nil {
		return infraCheck(infraReasonOf(err), err)
	}
	defer func() { _ = root.Close() }()
	_, err = root.Stat(rel)
	exists := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return infraCheck(InfraCriterionUnreadable, err)
	}
	if exists == (criterion.Kind == kindFileExists) {
		return passed()
	}
	if exists {
		return failedf("expected %s to be absent", name)
	}
	return failedf("expected %s to exist", name)
}

func (e *StepExecutor) checkText(criterion Criterion, name string) criterionCheck {
	if name == "" {
		return failedf("%s criterion has no path", criterion.Kind)
	}
	content, found, err := e.readCriterionFile(name)
	switch {
	case err != nil:
		return infraCheck(infraReasonOf(err), err)
	case !found:
		return failedf("text file not found: %s", name)
	}
	switch criterion.Kind {
	case kindTextContains:
		return checkTextContains(criterion, content)
	case kindTextNotContains:
		var forbidden string
		if json.Unmarshal(criterion.NotContains, &forbidden) != nil {
			return failedf("not_contains must be a string")
		}
		if strings.Contains(content, forbidden) {
			return failedf("expected %q not to appear in %s", forbidden, name)
		}
		return passed()
	}
	return checkTextMatches(criterion, content)
}

func checkTextContains(criterion Criterion, content string) criterionCheck {
	var wanted string
	if json.Unmarshal(criterion.Contains, &wanted) != nil {
		return failedf("contains must be a string")
	}
	if strings.Contains(content, wanted) {
		return passed()
	}
	if threshold, ok := similarityThreshold(criterion); ok && similarity(content, wanted) >= threshold {
		return passed()
	}
	return failedf("expected text %q", wanted)
}

// checkTextMatches requires every pattern to match. The flags default to s, as in the reference.
func checkTextMatches(criterion Criterion, content string) criterionCheck {
	flags := criterion.Flags
	if flags == "" {
		flags = defaultTextFlags
	}
	var missing []string
	for _, text := range criterion.Matches {
		pattern, err := compileFlagged(text, flags)
		if err != nil {
			return failedf("invalid regular expression %q: %v", text, err)
		}
		if !pattern.MatchString(content) {
			missing = append(missing, text)
		}
	}
	if len(missing) > 0 {
		return failedf("text did not match %q", missing)
	}
	return passed()
}

func (e *StepExecutor) checkFrontmatter(criterion Criterion, name string) criterionCheck {
	if name == "" {
		return failedf("frontmatter target file not found: <missing target_file>")
	}
	content, found, err := e.readCriterionFile(name)
	switch {
	case err != nil:
		return infraCheck(infraReasonOf(err), err)
	case !found:
		return failedf("frontmatter target file not found: %s", name)
	}
	fields := map[string]any{}
	if match := frontmatterBlock.FindStringSubmatch(content); match != nil {
		var parsed any
		if err := yaml.Unmarshal([]byte(match[1]), &parsed); err != nil {
			return failedf("frontmatter of %s is not YAML: %v", name, err)
		}
		if object, ok := normalizeJSON(parsed).(map[string]any); ok {
			fields = object
		}
	}
	value, exists := fields[criterion.Field]
	if criterion.Kind == kindFrontmatterFieldExists {
		if exists {
			return passed()
		}
		return failedf("expected frontmatter field %s", criterion.Field)
	}
	if valuesMatch(value, exists, criterion) {
		return passed()
	}
	return failedf("expected frontmatter field %s to equal %s", criterion.Field, criterion.Equals)
}

func (e *StepExecutor) checkJSONPath(criterion Criterion, name string) criterionCheck {
	if name == "" {
		return failedf("JSON target file not found: <missing target_file>")
	}
	content, found, err := e.readCriterionFile(name)
	switch {
	case err != nil:
		return infraCheck(infraReasonOf(err), err)
	case !found:
		return failedf("JSON target file not found: %s", name)
	}
	var document any
	if err := json.Unmarshal([]byte(content), &document); err != nil {
		return failedf("%s is not JSON: %v", name, err)
	}
	value, exists := readJSONPath(document, criterion.Path)
	if criterion.Kind == kindJSONPathExists {
		if exists {
			return passed()
		}
		return failedf("expected JSON path %s", criterion.Path)
	}
	if exists && valuesMatch(value, exists, criterion) {
		return passed()
	}
	return failedf("expected JSON path %s to equal %s", criterion.Path, criterion.Equals)
}

// valuesMatch compares the JSON forms of the observed value and the criterion's equals, or their similarity
// when the criterion sets similarity_threshold and both are strings.
func valuesMatch(value any, exists bool, criterion Criterion) bool {
	var want any
	if json.Unmarshal(criterion.Equals, &want) != nil {
		return false
	}
	if threshold, ok := similarityThreshold(criterion); ok {
		got, gotText := value.(string)
		wanted, wantText := want.(string)
		if exists && gotText && wantText {
			return similarity(got, wanted) >= threshold
		}
	}
	gotText, gotDefined := jsonText(value, exists)
	wantText, _ := jsonText(want, true)
	return gotDefined && gotText == wantText
}

func similarityThreshold(criterion Criterion) (float64, bool) {
	threshold, ok := normalizeJSON(criterion.Raw[fieldSimilarityThreshold]).(float64)
	return threshold, ok
}

// similarity is one minus the edit distance over the longer length, in characters.
func similarity(a, b string) float64 {
	left, right := []rune(a), []rune(b)
	if len(left) == 0 && len(right) == 0 {
		return 1
	}
	previous := make([]int, len(right)+1)
	for index := range previous {
		previous[index] = index
	}
	for i := range left {
		current := make([]int, len(right)+1)
		current[0] = i + 1
		for j := range right {
			cost := 1
			if left[i] == right[j] {
				cost = 0
			}
			current[j+1] = min(previous[j+1]+1, current[j]+1, previous[j]+cost)
		}
		previous = current
	}
	return 1 - float64(previous[len(right)])/float64(max(len(left), len(right)))
}

// readJSONPath selects the value at a $.a.b[0] path. An array takes an integer index; an object, a key.
func readJSONPath(document any, jsonPath string) (any, bool) {
	if jsonPath == jsonPathRoot {
		return document, true
	}
	if !strings.HasPrefix(jsonPath, jsonPathRoot+".") {
		return nil, false
	}
	tokens := strings.FieldsFunc(strings.ReplaceAll(jsonPath[2:], "]", ""), func(r rune) bool {
		return r == '.' || r == '['
	})
	cursor := document
	for _, token := range tokens {
		switch node := cursor.(type) {
		case []any:
			index, err := strconv.Atoi(token)
			if err != nil || index < 0 || index >= len(node) {
				return nil, false
			}
			cursor = node[index]
		case map[string]any:
			value, ok := node[token]
			if !ok {
				return nil, false
			}
			cursor = value
		default:
			return nil, false
		}
	}
	return cursor, true
}

// criterionRoot opens the directory that a criterion path resolves in: a relative path resolves in the
// workspace, and an absolute path, such as an expanded $REQUEST_FIXTURE, must lie inside the sandbox.
func (e *StepExecutor) criterionRoot(name string) (*os.Root, string, error) {
	expanded, err := e.expand(name)
	if err != nil {
		return nil, "", &InfrastructureError{Reason: InfraVariableUnset, Err: err}
	}
	base, rel := e.sandbox.workspaceRoot, expanded
	if filepath.IsAbs(expanded) {
		base = e.sandbox.rootDir
		if rel, err = filepath.Rel(base, expanded); err != nil {
			rel = expanded
		}
	}
	rel = filepath.FromSlash(rel)
	if !filepath.IsLocal(rel) {
		return nil, "", &InfrastructureError{
			Reason: InfraSandboxPathRejected, Err: fmt.Errorf("%q leaves the sandbox", name),
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, "", &InfrastructureError{Reason: InfraCriterionUnreadable, Err: err}
	}
	return root, rel, nil
}

// readCriterionFile reads a criterion file of at most MaxStepOutputBytes. A missing file is not an error.
func (e *StepExecutor) readCriterionFile(name string) (content string, found bool, err error) {
	root, rel, rootErr := e.criterionRoot(name)
	if rootErr != nil {
		return "", false, rootErr
	}
	defer func() { _ = root.Close() }()
	file, openErr := root.Open(rel)
	if errors.Is(openErr, fs.ErrNotExist) {
		return "", false, nil
	}
	if openErr != nil {
		return "", false, &InfrastructureError{Reason: InfraCriterionUnreadable, Err: openErr}
	}
	defer func() { _ = file.Close() }()
	data, readErr := io.ReadAll(io.LimitReader(file, MaxStepOutputBytes+1))
	if readErr != nil {
		return "", false, &InfrastructureError{Reason: InfraCriterionUnreadable, Err: readErr}
	}
	if len(data) > MaxStepOutputBytes {
		return "", false, &InfrastructureError{
			Reason: InfraOutputTooLarge, Err: fmt.Errorf("%s exceeds %d bytes", name, MaxStepOutputBytes),
		}
	}
	return string(data), true, nil
}

func infraReasonOf(err error) string {
	if infra, ok := errors.AsType[*InfrastructureError](err); ok {
		return infra.Reason
	}
	return InfraStepInvalid
}

func notPassed(result CriterionResult) bool { return result.Status != CriterionPassed }

func firstInfra(results []CriterionResult) *CriterionResult {
	index := slices.IndexFunc(results, func(result CriterionResult) bool { return result.InfraReason != "" })
	if index < 0 {
		return nil
	}
	return &results[index]
}

// normalizeJSON converts a decoded YAML or JSON value to the types that encoding/json decodes.
func normalizeJSON(value any) any {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var normalized any
	if json.Unmarshal(raw, &normalized) != nil {
		return nil
	}
	return normalized
}

// jsonText is the JSON text of a value with sorted object keys and no HTML escaping. An undefined value
// has no text, as JSON.stringify(undefined) has none.
func jsonText(value any, defined bool) (string, bool) {
	if !defined {
		return "", false
	}
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return "", false
	}
	return strings.TrimSuffix(buffer.String(), "\n"), true
}

// containsValue compares by JSON text, so that an object or a list member never panics a comparison.
func containsValue(items []any, value any) bool {
	want, _ := jsonText(value, true)
	return slices.ContainsFunc(items, func(item any) bool {
		got, _ := jsonText(item, true)
		return got == want
	})
}

// journalEvent is one journal row as the journal-event-exists criterion reads it.
type journalEvent struct {
	ActionType string `json:"action_type"`
	EventType  string `json:"event_type"`
	TraceID    string `json:"trace_id"`
	Payload    any    `json:"payload"`
}

// checkJournalEvent finds an event of the criterion's type in its journal_file, or in the sandbox journal.
// With trace_scope current, only events of the scenario's request match; without a request the criterion fails.
func (e *StepExecutor) checkJournalEvent(ctx context.Context, criterion Criterion) criterionCheck {
	trace := ""
	if criterion.TraceScope == traceScopeCurrent {
		if trace = e.traceID; trace == "" {
			return failedf("trace_scope current needs a request trace, and no request was created")
		}
	}
	events, err := e.journalEvents(ctx, criterion, trace)
	if errors.Is(err, errNoJournal) {
		return failedf("the journal does not exist")
	}
	if err != nil {
		return infraCheck(InfraJournalUnreadable, err)
	}
	events = slices.DeleteFunc(events, func(event journalEvent) bool {
		typed := event.ActionType == criterion.EventType || event.EventType == criterion.EventType
		return !typed || (trace != "" && event.TraceID != trace)
	})
	if slices.ContainsFunc(events, func(event journalEvent) bool { return payloadMatches(event, criterion.Raw) }) {
		return passed()
	}
	if len(events) == 0 {
		return failedf("expected journal event type %s", criterion.EventType)
	}
	return failedf("no %s event has the expected payload", criterion.EventType)
}

func (e *StepExecutor) journalEvents(ctx context.Context, criterion Criterion, trace string) ([]journalEvent, error) {
	if criterion.JournalFile != "" {
		if content, found, err := e.readCriterionFile(criterion.JournalFile); err == nil && found {
			if events, ok := parseJournalLines(content); ok {
				return events, nil
			}
		}
	}
	store, err := e.openJournal(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = store.Close() }()
	rows, err := store.List(ctx, journalstore.ActivityFilter{
		ActionType: criterion.EventType, TraceID: trace, Limit: journalstore.MaxListLimit,
	}, journalstore.ListOptions{})
	if err != nil {
		return nil, err
	}
	events := make([]journalEvent, 0, len(rows))
	for _, row := range rows {
		events = append(events, journalEvent{ActionType: row.ActionType, TraceID: row.TraceID, Payload: row.Payload})
	}
	return events, nil
}

func parseJournalLines(content string) ([]journalEvent, bool) {
	var events []journalEvent
	for line := range strings.Lines(content) {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var event journalEvent
		if json.Unmarshal([]byte(line), &event) != nil {
			return nil, false
		}
		events = append(events, event)
	}
	return events, true
}

// payloadMatches applies payload_equals, then payload_includes, then payload_absent; without any of them the
// event type alone matches.
func payloadMatches(event journalEvent, raw map[string]any) bool {
	payload := eventPayload(event)
	if equals, ok := normalizeJSON(raw[fieldPayloadEquals]).(map[string]any); ok {
		return payloadEquals(payload, equals)
	}
	if includes, ok := normalizeJSON(raw[fieldPayloadIncludes]).(map[string]any); ok {
		return payloadIncludes(payload, includes)
	}
	if absent, ok := normalizeJSON(raw[fieldPayloadAbsent]).(map[string]any); ok {
		return !payloadContains(payload, absent)
	}
	return true
}

func eventPayload(event journalEvent) map[string]any {
	value := event.Payload
	if text, ok := value.(string); ok {
		if json.Unmarshal([]byte(text), &value) != nil {
			return nil
		}
	}
	payload, _ := value.(map[string]any)
	return payload
}

func payloadEquals(payload, expected map[string]any) bool {
	if payload == nil {
		return false
	}
	for key, want := range expected {
		path := jsonPathRoot + key
		if !strings.HasPrefix(key, ".") {
			path = jsonPathRoot + "." + key
		}
		value, exists := readJSONPath(payload, path)
		gotText, gotDefined := jsonText(value, exists)
		wantText, _ := jsonText(want, true)
		if !gotDefined || gotText != wantText {
			return false
		}
	}
	return true
}

func payloadContains(payload, expected map[string]any) bool {
	if payload == nil {
		return false
	}
	for key, want := range expected {
		value, exists := payload[key]
		gotText, _ := jsonText(value, exists)
		wantText, _ := jsonText(want, true)
		if !exists || gotText != wantText {
			return false
		}
	}
	return true
}

func payloadIncludes(payload, expected map[string]any) bool {
	if payload == nil {
		return false
	}
	for key, wanted := range expected {
		actual, isList := payload[key].([]any)
		values, _ := wanted.([]any)
		if !isList || slices.ContainsFunc(values, func(value any) bool { return !containsValue(actual, value) }) {
			return false
		}
	}
	return true
}
