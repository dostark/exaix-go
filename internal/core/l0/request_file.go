package l0

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// RequestSourceCLI marks a request created from command-line text.
	RequestSourceCLI = "cli"
	// RequestSourceFile marks a request created from a file.
	RequestSourceFile = "file"
	// RequestStatusPendingValue is the initial request status of a formatted file.
	RequestStatusPendingValue = "pending"
	// RequestPriorityNormal is the default request priority.
	RequestPriorityNormal = "normal"

	requestFileTimeLayout          = "2006-01-02T15:04:05.000Z"
	requestFieldDivider            = ","
	keyRequestTraceID              = "trace_id"
	keyRequestDescription          = "description"
	keyRequestScope                = "scope"
	keyRequestThinking             = "thinking"
	keyRequestPriority             = "priority"
	keyRequestEffort               = "effort"
	keyRequestModel                = "model"
	keyRequestCreated              = "created"
	keyRequestStatus               = "status"
	keyRequestAgentRole            = "agent_role"
	keyRequestSource               = "source"
	keyRequestCreatedBy            = "created_by"
	keyRequestSubject              = "subject"
	keyRequestPortal               = "portal"
	keyRequestTargetBranch         = "target_branch"
	keyRequestAnalyze              = "analyze"
	keyRequestSkills               = "skills"
	keyRequestTags                 = "tags"
	keyRequestFlow                 = "flow"
	subjectLeaderMarks             = "#-*>."
	utf16HighSurrogateFirst        = 0xD800
	utf16HighSurrogateLast         = 0xDBFF
	jsonTrueLiteral                = "true"
	jsonFalseLiteral               = "false"
	jsonNullLiteral                = "null"
	declarationTrueLiteral         = "true"
	declarationFalseLiteral        = "false"
	declarationAutoLiteral         = "auto"
	requestCreateHeader            = "\n\n# Request\n\n"
	requestFileSuffix              = "\n"
	defaultSubjectMaxLength        = 60
	requestFrontmatterLineOverhead = 2

	// WarningFrontmatterScopeMalformed reports a scope field that is not a mapping.
	WarningFrontmatterScopeMalformed = "frontmatter.scope.malformed"
	// WarningFrontmatterAcceptanceCriteriaMalformed reports acceptance_criteria that is not a string list.
	WarningFrontmatterAcceptanceCriteriaMalformed = "frontmatter.acceptance_criteria.malformed"
	// WarningFrontmatterExpectedOutcomesMalformed reports expected_outcomes that is not a string list.
	WarningFrontmatterExpectedOutcomesMalformed = "frontmatter.expected_outcomes.malformed"
	// WarningFrontmatterAnalyzeMalformed reports an analyze value outside the analysis mode set.
	WarningFrontmatterAnalyzeMalformed = "frontmatter.analyze.malformed"

	// RequestFileErrorFrontmatterInvalid reports a missing or malformed frontmatter block.
	RequestFileErrorFrontmatterInvalid = "frontmatter_invalid"
	// RequestFileErrorParseFailed reports a frontmatter block that is not valid YAML.
	RequestFileErrorParseFailed = "file.parse_failed"
	// RequestFileErrorMissingTraceID reports a frontmatter block without a trace_id.
	RequestFileErrorMissingTraceID = "missing_trace_id"
	// RequestFileErrorEffortInvalid reports a rejected effort declaration.
	RequestFileErrorEffortInvalid = "effort_invalid"
	// RequestFileErrorThinkingInvalid reports a rejected thinking declaration.
	RequestFileErrorThinkingInvalid = "thinking_invalid"
)

// RequestCreateInput is the trusted input of one kept request file.
type RequestCreateInput struct {
	Description  string
	AgentRole    string
	Portal       string
	TargetBranch string
	Analyze      leaf.AnalysisMode
	Priority     string
	Subject      string
	Skills       []string
	Tags         []string
	Source       string
	CreatedBy    string
	TraceID      string
	CreatedAt    time.Time
}

// RequestFileError reports a request file that the parser refused.
type RequestFileError struct {
	Category string
	Field    string
}

// Error returns the bounded refusal category.
func (e *RequestFileError) Error() string { return e.Category }

var (
	requestFilePattern = regexp.MustCompile(`^---\s*\n([\s\S]*?)\n---\s*\n?([\s\S]*)$`)
	requestUUIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func validRequestPriority(priority string) bool {
	switch priority {
	case "low", RequestPriorityNormal, "high", "critical":
		return true
	}
	return false
}

// ResolveSubject returns the explicit subject, or a bounded fallback from the first non-empty line.
func ResolveSubject(explicit, description string) string {
	if jsTrim(explicit) != "" {
		return jsTrim(explicit)
	}
	return extractFallbackSubject(description, defaultSubjectMaxLength)
}

// extractFallbackSubject ports the frozen TypeScript helper. The maxLength argument counts UTF-16 code units,
// as the JavaScript string length does. A cut inside a surrogate pair drops the high surrogate, because JavaScript
// would keep a lone surrogate and Go keeps the subject valid UTF-8 (D-261-12).
func extractFallbackSubject(text string, maxLength int) string {
	if text == "" {
		return ""
	}
	firstLine := ""
	for line := range strings.SplitSeq(text, "\n") {
		if jsTrim(line) != "" {
			firstLine = line
			break
		}
	}
	cleaned := jsTrim(strings.TrimLeftFunc(firstLine, isSubjectLeader))
	units := utf16.Encode([]rune(cleaned))
	if len(units) <= maxLength {
		return cleaned
	}
	head := units[:maxLength]
	if last := rune(head[len(head)-1]); last >= utf16HighSurrogateFirst && last <= utf16HighSurrogateLast {
		head = head[:len(head)-1]
	}
	return trimTrailingWord(string(utf16.Decode(head))) + "…"
}

// isSubjectLeader matches the characters that the frozen helper strips from the start of a subject.
func isSubjectLeader(r rune) bool {
	return isJSWhitespace(r) || strings.ContainsRune(subjectLeaderMarks, r) || ('0' <= r && r <= '9')
}

// trimTrailingWord removes the last whitespace run and the partial word after it, as /\s+\S*$/ does.
func trimTrailingWord(text string) string {
	last := strings.LastIndexFunc(text, isJSWhitespace)
	if last < 0 {
		return text
	}
	kept := strings.LastIndexFunc(text[:last], func(r rune) bool { return !isJSWhitespace(r) })
	if kept < 0 {
		return ""
	}
	_, size := utf8.DecodeRuneInString(text[kept:])
	return text[:kept+size]
}

// SplitInputFrontmatter splits an input file into its frontmatter and body. It returns nil frontmatter
// for a file without a block, malformed YAML, or a document that is not a mapping.
func SplitInputFrontmatter(raw string) (frontmatter *RequestFrontmatter, body string) {
	match := requestFilePattern.FindStringSubmatch(raw)
	if match == nil {
		return nil, raw
	}
	value, err := schemas.DecodeYAML([]byte(match[1]), schemas.DefaultLimits())
	if err != nil || value.Kind != schemas.KindMap {
		return nil, raw
	}
	parsed := requestFrontmatterFromValue(value)
	return &parsed, match[2]
}

// FormatRequestFile formats one kept request file and its filename.
func FormatRequestFile(in RequestCreateInput) (filename, content string, err error) {
	description := strings.TrimSpace(in.Description)
	if description == "" {
		return "", "", &RequestFileError{Category: RequestFileErrorFrontmatterInvalid, Field: keyRequestDescription}
	}
	priority := in.Priority
	if priority == "" {
		priority = RequestPriorityNormal
	}
	if !validRequestPriority(priority) {
		return "", "", &RequestFileError{Category: RequestFileErrorFrontmatterInvalid, Field: keyRequestPriority}
	}
	traceID := strings.TrimSpace(in.TraceID)
	if !requestUUIDPattern.MatchString(traceID) {
		return "", "", &RequestFileError{Category: RequestFileErrorFrontmatterInvalid, Field: keyRequestTraceID}
	}
	subject := ResolveSubject(in.Subject, description)
	fields := [][2]string{
		{keyRequestTraceID, traceID},
		{keyRequestCreated, in.CreatedAt.UTC().Format(requestFileTimeLayout)},
		{keyRequestStatus, RequestStatusPendingValue},
		{keyRequestPriority, priority},
	}
	if in.AgentRole != "" {
		fields = append(fields, [2]string{keyRequestAgentRole, in.AgentRole})
	}
	fields = append(fields,
		[2]string{keyRequestSource, in.Source},
		[2]string{keyRequestCreatedBy, in.CreatedBy},
		[2]string{keyRequestSubject, subject},
	)
	if in.Portal != "" {
		fields = append(fields, [2]string{keyRequestPortal, in.Portal})
	}
	if in.TargetBranch != "" {
		fields = append(fields, [2]string{keyRequestTargetBranch, in.TargetBranch})
	}
	if in.Analyze != "" {
		fields = append(fields, [2]string{keyRequestAnalyze, string(in.Analyze)})
	}
	if encoded, err := json.Marshal(in.Skills); err == nil && len(in.Skills) > 0 {
		fields = append(fields, [2]string{keyRequestSkills, string(encoded)})
	}
	if encoded, err := json.Marshal(in.Tags); err == nil && len(in.Tags) > 0 {
		fields = append(fields, [2]string{keyRequestTags, string(encoded)})
	}
	lines := make([]string, 0, len(fields)+requestFrontmatterLineOverhead)
	lines = append(lines, "---")
	for _, field := range fields {
		lines = append(lines, formatRequestField(field[0], field[1]))
	}
	lines = append(lines, "---")
	content = strings.Join(lines, "\n") + requestCreateHeader + description + requestFileSuffix
	return "request-" + traceID[:8] + ".md", content, nil
}

// formatRequestField keeps the frozen output when it decodes back to value. Otherwise it writes a YAML
// double-quoted scalar, so a value with quotes, a comment marker or a YAML keyword stays a string (D-261-12).
// The skills and tags lists keep the frozen flow form.
func formatRequestField(key, value string) string {
	kept := keptRequestField(key, value)
	if key == keyRequestSkills || key == keyRequestTags || requestFieldDecodes(kept, key, value) {
		return kept
	}
	return key + ": " + quoteYAMLScalar(value)
}

func keptRequestField(key, value string) string {
	if strings.Contains(value, ":") || requestUUIDPattern.MatchString(value) {
		return key + `: "` + value + `"`
	}
	return key + ": " + value
}

func requestFieldDecodes(line, key, value string) bool {
	decoded, err := schemas.DecodeYAML([]byte(line), schemas.DefaultLimits())
	if err != nil || decoded.Kind != schemas.KindMap {
		return false
	}
	field, ok := decoded.Fields[key]
	return ok && field.Kind == schemas.KindString && field.Text == value
}

// quoteYAMLScalar writes value as a JSON string, which is also a valid YAML double-quoted scalar.
func quoteYAMLScalar(value string) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return strconv.Quote(value)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

// ParseRequestFile parses a kept request file and returns its normalized frontmatter and body.
func ParseRequestFile(raw string) (ParsedRequestFile, error) {
	match := requestFilePattern.FindStringSubmatch(raw)
	if match == nil {
		return ParsedRequestFile{}, &RequestFileError{Category: RequestFileErrorFrontmatterInvalid}
	}
	value, err := schemas.DecodeYAML([]byte(match[1]), schemas.DefaultLimits())
	if err != nil {
		return ParsedRequestFile{}, &RequestFileError{Category: RequestFileErrorParseFailed}
	}
	if value.Kind != schemas.KindMap {
		return ParsedRequestFile{}, &RequestFileError{Category: RequestFileErrorFrontmatterInvalid}
	}
	frontmatter, warnings, rejection := parseRequestFrontmatter(value)
	if rejection != nil {
		return ParsedRequestFile{}, rejection
	}
	if frontmatter.TraceID == "" {
		return ParsedRequestFile{}, &RequestFileError{Category: RequestFileErrorMissingTraceID}
	}
	flow, declared := value.Fields[keyRequestFlow]
	return ParsedRequestFile{
		Frontmatter:  frontmatter,
		Body:         match[2],
		Warnings:     warnings,
		RawContent:   raw,
		FlowDeclared: declared && flow.Kind != schemas.KindNull,
	}, nil
}

func parseRequestFrontmatter(value schemas.Value) (RequestFrontmatter, []string, error) {
	out := requestFrontmatterFromValue(value)
	if status, err := leaf.ParseRequestStatus(string(out.Status)); err == nil {
		out.Status = status
	} else {
		out.Status = leaf.RequestStatusPending
	}
	warnings := stripMalformedLists(value, &out)
	if err := parseEffort(value, &out); err != nil {
		return RequestFrontmatter{}, nil, err
	}
	if err := parseThinking(value, &out); err != nil {
		return RequestFrontmatter{}, nil, err
	}
	return out, warnings, nil
}

func stripMalformedLists(value schemas.Value, out *RequestFrontmatter) []string {
	var warnings []string
	if _, present := value.Fields["acceptance_criteria"]; present {
		if criteria, ok := stringList(value.Fields["acceptance_criteria"]); ok {
			out.AcceptanceCriteria = criteria
		} else {
			warnings = append(warnings, WarningFrontmatterAcceptanceCriteriaMalformed)
		}
	}
	if _, present := value.Fields["expected_outcomes"]; present {
		if outcomes, ok := stringList(value.Fields["expected_outcomes"]); ok {
			out.ExpectedOutcomes = outcomes
		} else {
			warnings = append(warnings, WarningFrontmatterExpectedOutcomesMalformed)
		}
	}
	if _, present := value.Fields[keyRequestScope]; present {
		scope, ok := requestScope(value.Fields[keyRequestScope])
		if !ok {
			warnings = append(warnings, WarningFrontmatterScopeMalformed)
			out.Scope = nil
		} else {
			out.Scope = scope
		}
	}
	if field, present := value.Fields[keyRequestAnalyze]; present {
		if analyzeMode(field) == nil {
			warnings = append(warnings, WarningFrontmatterAnalyzeMalformed)
		}
	}
	return warnings
}

func parseEffort(value schemas.Value, out *RequestFrontmatter) error {
	effort, present := value.Fields[keyRequestEffort]
	if !present {
		return nil
	}
	if effort.Kind != schemas.KindString {
		return &RequestFileError{Category: RequestFileErrorEffortInvalid, Field: keyRequestEffort}
	}
	parsed, err := schemas.ParseEffortDeclaration(effort.Text)
	if err != nil {
		return &RequestFileError{Category: RequestFileErrorEffortInvalid, Field: keyRequestEffort}
	}
	out.Effort = &parsed
	return nil
}

func parseThinking(value schemas.Value, out *RequestFrontmatter) error {
	thinking, present := value.Fields[keyRequestThinking]
	if !present {
		return nil
	}
	raw, err := thinkingJSON(thinking)
	if err != nil {
		return &RequestFileError{Category: RequestFileErrorThinkingInvalid, Field: keyRequestThinking}
	}
	out.Thinking = raw
	return nil
}

func requestFrontmatterFromValue(value schemas.Value) RequestFrontmatter {
	out := RequestFrontmatter{
		TraceID:   stringField(value, keyRequestTraceID),
		Created:   stringField(value, keyRequestCreated),
		Priority:  stringField(value, keyRequestPriority),
		Source:    stringField(value, keyRequestSource),
		CreatedBy: stringField(value, keyRequestCreatedBy),
		Status:    leaf.RequestStatus(stringField(value, keyRequestStatus)),
	}
	out.AgentRole = optionalStringField(value, keyRequestAgentRole)
	out.Flow = optionalStringField(value, keyRequestFlow)
	out.Portal = optionalStringField(value, keyRequestPortal)
	out.TargetBranch = optionalStringField(value, keyRequestTargetBranch)
	if field, ok := value.Fields[keyRequestAnalyze]; ok {
		out.Analyze = analyzeMode(field)
	}
	out.Model = optionalStringField(value, keyRequestModel)
	out.ModelSize = optionalStringField(value, "model_size")
	out.PreferredProvider = optionalStringField(value, "preferred_provider")
	out.Subject = optionalStringField(value, keyRequestSubject)
	out.PlanContextRef = optionalStringField(value, "plan_context_ref")
	out.Skills = rawField(value, "skills")
	out.Tags = rawField(value, "tags")
	if scope, present := value.Fields[keyRequestScope]; present {
		out.Scope, _ = requestScope(scope)
	}
	return out
}

func stringField(value schemas.Value, key string) string {
	field, ok := value.Fields[key]
	if !ok {
		return ""
	}
	switch field.Kind {
	case schemas.KindString:
		if parsed, err := time.Parse(time.RFC3339Nano, field.Text); err == nil {
			return parsed.UTC().Format(requestFileTimeLayout)
		}
		return field.Text
	case schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return field.Text
	case schemas.KindDatetime:
		parsed, err := time.Parse(time.RFC3339Nano, field.Text)
		if err != nil {
			return field.Text
		}
		return parsed.UTC().Format(requestFileTimeLayout)
	default:
		return ""
	}
}

func analyzeMode(value schemas.Value) *leaf.AnalysisMode {
	if value.Kind != schemas.KindString {
		return nil
	}
	mode, err := leaf.ParseAnalysisMode(value.Text)
	if err != nil {
		return nil
	}
	return &mode
}

func optionalStringField(value schemas.Value, key string) *string {
	field, ok := value.Fields[key]
	if !ok || field.Kind == schemas.KindNull {
		return nil
	}
	if field.Kind != schemas.KindString {
		return nil
	}
	text := field.Text
	return &text
}

func rawField(value schemas.Value, key string) json.RawMessage {
	field, ok := value.Fields[key]
	if !ok || field.Kind == schemas.KindNull {
		return nil
	}
	raw, err := fieldJSON(field)
	if err != nil {
		return nil
	}
	return raw
}

func fieldJSON(value schemas.Value) (json.RawMessage, error) {
	switch value.Kind {
	case schemas.KindNull, schemas.KindBool, schemas.KindInt, schemas.KindFloat,
		schemas.KindString, schemas.KindDatetime, schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return scalarJSON(value)
	case schemas.KindList:
		return listJSON(value)
	case schemas.KindMap:
		return mapJSON(value)
	case schemas.KindAbsent:
		return nil, errors.New("absent")
	default:
		return nil, errors.New("unsupported value")
	}
}

func scalarJSON(value schemas.Value) (json.RawMessage, error) {
	switch value.Kind {
	case schemas.KindNull:
		return json.RawMessage(jsonNullLiteral), nil
	case schemas.KindBool:
		if value.Bool {
			return json.RawMessage(jsonTrueLiteral), nil
		}
		return json.RawMessage(jsonFalseLiteral), nil
	case schemas.KindInt, schemas.KindFloat:
		return json.RawMessage(value.Number), nil
	case schemas.KindString, schemas.KindDatetime, schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return json.Marshal(value.Text)
	default:
		return nil, errors.New("unsupported scalar")
	}
}

func listJSON(value schemas.Value) (json.RawMessage, error) {
	items := make([]json.RawMessage, len(value.Items))
	for index, item := range value.Items {
		raw, err := fieldJSON(item)
		if err != nil {
			return nil, err
		}
		items[index] = raw
	}
	return json.Marshal(items)
}

func mapJSON(value schemas.Value) (json.RawMessage, error) {
	keys := make([]string, 0, len(value.Fields))
	for key := range value.Fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	fields := make(map[string]json.RawMessage, len(keys))
	for _, key := range keys {
		raw, err := fieldJSON(value.Fields[key])
		if err != nil {
			return nil, err
		}
		fields[key] = raw
	}
	return json.Marshal(fields)
}

func thinkingJSON(value schemas.Value) (json.RawMessage, error) {
	switch value.Kind {
	case schemas.KindBool:
		return fieldJSON(value)
	case schemas.KindString:
		if validThinkingLiteral(value.Text) {
			return fieldJSON(value)
		}
	default:
	}
	return nil, errors.New("invalid thinking")
}

func stringList(value schemas.Value) ([]string, bool) {
	if value.Kind != schemas.KindList {
		return nil, false
	}
	items := make([]string, 0, len(value.Items))
	for _, item := range value.Items {
		if item.Kind != schemas.KindString {
			return nil, false
		}
		items = append(items, item.Text)
	}
	return items, true
}

func requestScope(value schemas.Value) (*RequestScope, bool) {
	if value.Kind != schemas.KindMap {
		return nil, false
	}
	scope := &RequestScope{}
	if include, present := value.Fields["include"]; present {
		items, ok := stringList(include)
		if !ok {
			return nil, false
		}
		scope.Include = items
	}
	if exclude, present := value.Fields["exclude"]; present {
		items, ok := stringList(exclude)
		if !ok {
			return nil, false
		}
		scope.Exclude = items
	}
	return scope, true
}

func validThinkingLiteral(text string) bool {
	switch text {
	case declarationTrueLiteral, declarationFalseLiteral, declarationAutoLiteral:
		return true
	default:
		return false
	}
}

// NormalizeFrontmatterList normalizes a YAML string, a JSON array string or an array into a list.
func NormalizeFrontmatterList(raw json.RawMessage) []string {
	if len(raw) == 0 || string(raw) == jsonNullLiteral {
		return nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		if items := trimRequestList(list); len(items) > 0 {
			return items
		}
		return nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return nil
	}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil
	}
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		var parsedList []string
		if err := json.Unmarshal([]byte(trimmed), &parsedList); err == nil {
			if items := trimRequestList(parsedList); len(items) > 0 {
				return items
			}
		}
	}
	return trimRequestList(strings.Split(trimmed, requestFieldDivider))
}

func trimRequestList(items []string) []string {
	out := make([]string, 0, len(items))
	for _, item := range items {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
