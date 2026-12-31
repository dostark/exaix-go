package memorystore

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	metaTraceKey     = "trace_id"
	metaRunKey       = "run_id"
	metaPrincipalKey = "principal"
	metaTrustKey     = "trust"
	metaExpiresKey   = "expires_at"
	metaSourceKey    = "source"

	sourceRun      = "run"
	sourceOperator = "operator"
	sourceImport   = "import"

	shortTraceIDLength = 8
)

type memoryEntry struct {
	ID         string
	Kind       leaf.MemoryType
	Portal     string
	Title      string
	Body       string
	Tags       []string
	Trust      schemas.MemoryTrust
	TraceID    string
	RunID      string
	Principal  string
	Source     string
	CreatedAt  string
	ExpiresAt  string
	Status     string
	CodeHash   string
	Supersedes string
	IsOKF      bool
}

type entryMeta struct {
	TraceID   string
	RunID     string
	Principal string
	Source    string
	ExpiresAt string
	Trust     schemas.MemoryTrust
	HasTrust  bool
}

func parseRawObject(data []byte) map[string]any {
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	return raw
}

func rawString(raw map[string]any, key string) string {
	value, _ := raw[key].(string)
	return value
}

func normalizeSource(raw string) string {
	switch raw {
	case sourceRun, sourceOperator, sourceImport:
		return raw
	default:
		return ""
	}
}

func readMeta(raw map[string]any) entryMeta {
	if raw == nil {
		return entryMeta{}
	}
	meta := entryMeta{
		TraceID: rawString(raw, metaTraceKey), RunID: rawString(raw, metaRunKey),
		Principal: rawString(raw, metaPrincipalKey), Source: normalizeSource(rawString(raw, metaSourceKey)),
		ExpiresAt: rawString(raw, metaExpiresKey),
	}
	if rawTrust, ok := raw[metaTrustKey].(string); ok {
		meta.Trust = schemas.ParseMemoryTrust(rawTrust)
		meta.HasTrust = true
	}
	return meta
}

func parseTimestamp(raw string) (time.Time, bool) {
	if raw == "" {
		return time.Time{}, false
	}
	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}, false
	}
	return parsed.UTC(), true
}

func computeExpires(trust schemas.MemoryTrust, createdAt, explicit string) string {
	if explicit != "" {
		if parsed, ok := parseTimestamp(explicit); ok {
			return parsed.Format(timestampLayout)
		}
	}
	if trust != schemas.MemoryTrustRunDerived && trust != schemas.MemoryTrustImported {
		return ""
	}
	created, ok := parseTimestamp(createdAt)
	if !ok {
		return ""
	}
	return created.Add(runDerivedExpiryDays * 24 * time.Hour).Format(timestampLayout)
}

func deriveLearningSource(meta entryMeta, source leaf.MemoryBankSource, traceID, runID string) string {
	if meta.Source != "" {
		return meta.Source
	}
	if traceID != "" || runID != "" {
		return sourceRun
	}
	switch source {
	case leaf.MemorySourceExecution, leaf.MemorySourceAgent, leaf.MemorySourceLearned, leaf.MemorySourceLLM:
		return sourceRun
	case leaf.MemorySourceUser:
		return sourceOperator
	default:
		return sourceImport
	}
}

func collectEntries(root *os.Root) ([]memoryEntry, error) {
	projectEntries, err := collectProjectEntries(root)
	if err != nil {
		return nil, err
	}
	executionEntries, err := collectExecutionEntries(root)
	if err != nil {
		return nil, err
	}
	globalEntries, err := collectGlobalEntries(root)
	if err != nil {
		return nil, err
	}
	okfEntries, err := collectOKFEntries(root)
	if err != nil {
		return nil, err
	}
	entries := make([]memoryEntry, 0, len(projectEntries)+len(executionEntries)+len(globalEntries)+len(okfEntries))
	entries = append(entries, projectEntries...)
	entries = append(entries, executionEntries...)
	entries = append(entries, globalEntries...)
	entries = append(entries, okfEntries...)
	return entries, nil
}

func collectOKFEntries(root *os.Root) ([]memoryEntry, error) {
	portals, err := listSubdirs(root, "OKF")
	if err != nil {
		return nil, err
	}
	parsed := make([]l1.OKFEntry, 0)
	timestamps := make([]string, 0)
	for _, portal := range portals {
		portalParsed, portalTimestamps, portalErr := collectPortalOKFEntries(root, portal)
		if portalErr != nil {
			return nil, portalErr
		}
		parsed = append(parsed, portalParsed...)
		timestamps = append(timestamps, portalTimestamps...)
	}
	resolved := l1.ResolveOKFSupersedeChain(parsed)
	entries := make([]memoryEntry, 0, len(resolved))
	for i, okf := range resolved {
		entries = append(entries, okfMemoryEntry(okf, timestamps[i]))
	}
	return entries, nil
}

func collectPortalOKFEntries(root *os.Root, portal string) ([]l1.OKFEntry, []string, error) {
	base := "OKF/" + portal
	files, err := listMarkdownFiles(root, base)
	if err != nil {
		return nil, nil, err
	}
	parsed := make([]l1.OKFEntry, 0, len(files))
	timestamps := make([]string, 0, len(files))
	for _, name := range files {
		rel := base + "/" + name
		data, readErr := safeRead(root, rel, maxMemoryFileBytes)
		if readErr != nil {
			return nil, nil, readErr
		}
		okf, parseErr := l1.ParseOKFEntry(data)
		if parseErr != nil {
			return nil, nil, parseErr
		}
		if okf.Portal == "" {
			okf.Portal = portal
		} else if okf.Portal != portal {
			return nil, nil, fmt.Errorf(
				"%w: okf portal %q does not match directory %q",
				ErrPathRefused,
				okf.Portal,
				portal,
			)
		}
		parsed = append(parsed, okf)
		timestamps = append(timestamps, fileTimestamp(root, rel))
	}
	return parsed, timestamps, nil
}

func okfMemoryEntry(okf l1.OKFEntry, fallbackTimestamp string) memoryEntry {
	traceID := okf.TraceID
	if traceID == "" {
		traceID = syntheticTraceID(okf.ID)
	}
	principal := okf.Principal
	if principal == "" {
		principal = sourceOperator
	}
	source := okf.Source
	if source == "" {
		source = sourceOperator
	}
	createdAt := okf.CreatedAt
	if createdAt == "" {
		createdAt = fallbackTimestamp
	}
	return memoryEntry{
		ID:         okf.ID,
		Kind:       leaf.MemoryTypeLearning,
		Portal:     okf.Portal,
		Title:      okf.Title,
		Body:       okf.Body,
		Tags:       append([]string{}, okf.Tags...),
		Trust:      okf.TrustLevel,
		TraceID:    traceID,
		Principal:  principal,
		Source:     source,
		CreatedAt:  createdAt,
		ExpiresAt:  computeExpires(okf.TrustLevel, createdAt, ""),
		Status:     string(okf.Status),
		CodeHash:   okf.CodeHash,
		Supersedes: okf.Supersedes,
		IsOKF:      true,
	}
}

func collectProjectEntries(root *os.Root) ([]memoryEntry, error) {
	portals, err := listSubdirs(root, "Projects")
	if err != nil {
		return nil, err
	}
	entries := make([]memoryEntry, 0)
	for _, portal := range portals {
		portalEntries, err := collectPortalEntries(root, portal)
		if err != nil {
			return nil, err
		}
		entries = append(entries, portalEntries...)
	}
	return entries, nil
}

func collectPortalEntries(root *os.Root, portal string) ([]memoryEntry, error) {
	base := "Projects/" + portal
	overview, err := readOptionalFile(root, base+"/overview.md")
	if err != nil {
		return nil, err
	}
	patternsData, err := readOptionalFile(root, base+"/patterns.md")
	if err != nil {
		return nil, err
	}
	decisionsData, err := readOptionalFile(root, base+"/decisions.md")
	if err != nil {
		return nil, err
	}
	entries := make([]memoryEntry, 0)
	if body := strings.TrimSpace(string(overview)); body != "" {
		entries = append(entries, memoryEntry{
			ID: "project:" + portal + ":overview", Kind: leaf.MemoryTypeProject, Portal: portal,
			Title: portal + " Overview", Body: body, Trust: schemas.MemoryTrustUntrusted,
			TraceID:   syntheticTraceID("project:" + portal + ":overview"),
			Principal: sourceOperator, Source: sourceOperator,
			CreatedAt: fileTimestamp(root, base+"/overview.md"),
		})
	}
	entries = append(entries, projectPatternEntries(root, portal, base, string(patternsData))...)
	entries = append(entries, projectDecisionEntries(root, portal, base, string(decisionsData))...)
	return entries, nil
}

func projectPatternEntries(root *os.Root, portal, base, content string) []memoryEntry {
	created := fileTimestamp(root, base+"/patterns.md")
	patterns := parsePatternsMarkdown(content)
	entries := make([]memoryEntry, 0, len(patterns))
	for _, pattern := range patterns {
		id := pattern.ID
		if id == "" {
			id = "pattern:" + portal + ":" + pattern.Name
		}
		body := pattern.Description
		if len(pattern.Examples) > 0 {
			body += "\n\nExamples:\n- " + strings.Join(pattern.Examples, "\n- ")
		}
		entries = append(entries, memoryEntry{
			ID: id, Kind: leaf.MemoryTypePattern, Portal: portal, Title: pattern.Name, Body: body,
			Tags: pattern.Tags, Trust: schemas.MemoryTrustUntrusted, TraceID: syntheticTraceID(id),
			Principal: sourceOperator, Source: sourceOperator, CreatedAt: created,
		})
	}
	return entries
}

func projectDecisionEntries(root *os.Root, portal, base, content string) []memoryEntry {
	created := fileTimestamp(root, base+"/decisions.md")
	decisions := parseDecisionsMarkdown(content)
	entries := make([]memoryEntry, 0, len(decisions))
	for _, decision := range decisions {
		id := decision.ID
		if id == "" {
			id = "decision:" + portal + ":" + decision.Date + ":" + decision.Decision
		}
		body := decision.Decision
		if decision.Rationale != "" {
			body += "\n\n" + decision.Rationale
		}
		if len(decision.Alternatives) > 0 {
			body += "\n\nAlternatives: " + strings.Join(decision.Alternatives, ", ")
		}
		entries = append(entries, memoryEntry{
			ID: id, Kind: leaf.MemoryTypeDecision, Portal: portal, Title: "Decision: " + decision.Date,
			Body: body, Tags: decision.Tags, Trust: schemas.MemoryTrustUntrusted,
			TraceID: syntheticTraceID(id), Principal: sourceOperator, Source: sourceOperator,
			CreatedAt: created,
		})
	}
	return entries
}

func collectExecutionEntries(root *os.Root) ([]memoryEntry, error) {
	traceDirs, err := listSubdirs(root, "Execution")
	if err != nil {
		return nil, err
	}
	entries := make([]memoryEntry, 0)
	for _, traceDir := range traceDirs {
		entry, ok, err := executionEntry(root, traceDir)
		if err != nil {
			return nil, err
		}
		if ok {
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func executionEntry(root *os.Root, traceDir string) (memoryEntry, bool, error) {
	data, err := readOptionalFile(root, "Execution/"+traceDir+"/context.json")
	if err != nil || data == nil {
		return memoryEntry{}, false, err
	}
	execution, err := schemas.DecodeExecutionMemory(data, schemas.DefaultLimits())
	if err != nil {
		return memoryEntry{}, false, err
	}
	meta := readMeta(parseRawObject(data))
	trust := schemas.MemoryTrustRunDerived
	if meta.HasTrust {
		trust = meta.Trust
	}
	principal := execution.AgentRole
	if meta.Principal != "" {
		principal = meta.Principal
	}
	source := sourceRun
	if meta.Source != "" {
		source = meta.Source
	}
	body := execution.Summary
	if execution.LessonsLearned.IsSet() && len(execution.LessonsLearned.Value) > 0 {
		body += "\n\nLessons learned:\n- " + strings.Join(execution.LessonsLearned.Value, "\n- ")
	}
	return memoryEntry{
		ID: execution.TraceID, Kind: leaf.MemoryTypeExecution, Portal: execution.Portal,
		Title: "Execution: " + shortTraceID(execution.TraceID), Body: body, Trust: trust,
		TraceID: execution.TraceID, RunID: meta.RunID, Principal: principal, Source: source,
		CreatedAt: execution.StartedAt, ExpiresAt: computeExpires(trust, execution.StartedAt, meta.ExpiresAt),
	}, true, nil
}

func syntheticTraceID(entryID string) string {
	return "memory:" + entryID
}

func shortTraceID(traceID string) string {
	if len(traceID) <= shortTraceIDLength {
		return traceID
	}
	return traceID[:shortTraceIDLength]
}

func rawLearningMetadata(data []byte) map[string]map[string]any {
	var document struct {
		Learnings []map[string]any `json:"learnings"`
	}
	if err := json.Unmarshal(data, &document); err != nil {
		return nil
	}
	result := make(map[string]map[string]any, len(document.Learnings))
	for _, learning := range document.Learnings {
		if id := rawString(learning, "id"); id != "" {
			result[id] = learning
		}
	}
	return result
}

func collectGlobalEntries(root *os.Root) ([]memoryEntry, error) {
	data, err := readOptionalFile(root, "Global/learnings.json")
	if err != nil || data == nil {
		return nil, err
	}
	global, err := schemas.DecodeGlobalMemory(data, schemas.DefaultLimits())
	if err != nil {
		return nil, err
	}
	rawByID := rawLearningMetadata(data)
	entries := make([]memoryEntry, 0, len(global.Learnings))
	for _, learning := range global.Learnings {
		if learning.Status != leaf.MemoryStatusApproved || learning.DeletedAt.IsSet() ||
			learning.DeleteReason.IsSet() {
			continue
		}
		entries = append(entries, learningEntry(learning, rawByID[learning.ID]))
	}
	return entries, nil
}

func learningEntry(learning schemas.Learning, raw map[string]any) memoryEntry {
	meta := readMeta(raw)
	trust := schemas.MemoryTrustUntrusted
	if meta.HasTrust {
		trust = meta.Trust
	}
	traceID := meta.TraceID
	if traceID == "" {
		traceID = syntheticTraceID(learning.ID)
	}
	runID := meta.RunID
	principal := meta.Principal
	if principal == "" {
		principal = "memory"
	}
	source := deriveLearningSource(meta, learning.Source, meta.TraceID, meta.RunID)
	portal := ""
	if learning.Project.IsSet() {
		portal = learning.Project.Value
	}
	title := learning.Title
	if title == "" {
		title = "Untitled learning"
	}
	return memoryEntry{
		ID: learning.ID, Kind: leaf.MemoryTypeLearning, Portal: portal, Title: title,
		Body: learning.Description, Tags: append([]string{}, learning.Tags...), Trust: trust,
		TraceID: traceID, RunID: runID, Principal: principal, Source: source,
		CreatedAt: learning.CreatedAt, ExpiresAt: computeExpires(trust, learning.CreatedAt, meta.ExpiresAt),
	}
}
