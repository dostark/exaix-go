package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	requestWord              = "request"
	requestCreateWord        = "create"
	requestErrorPrefix       = "request error: "
	requestCreatedEvent      = "request.created"
	requestUnchanged         = "unchanged"
	requestCreated           = "created"
	requestSkillsFlag        = "--skills"
	requestTagsFlag          = "--tags"
	requestFlowFlag          = "--flow"
	requestAnalyzeFlag       = "--analyze"
	requestEngineFlag        = "--engine"
	requestPriorityFlag      = "--priority"
	requestSubjectFlag       = "--subject"
	requestTargetFlag        = "--target-branch"
	requestAgentFlag         = "--agent"
	requestAgentRoleFlag     = "--agent-role"
	requestPortalFlag        = "--portal"
	requestTraceIDFlag       = "--trace-id"
	requestFileFlag          = "--file"
	requestTextOutput        = "text"
	requestJSONOutput        = "json"
	requestPriorityLow       = "low"
	requestPriorityHigh      = "high"
	requestPriorityCrit      = "critical"
	requestTimeLayout        = time.RFC3339Nano
	requestFieldDivider      = ","
	requestDirMode           = 0o750
	requestDaemonUnavailable = "daemon_unavailable"
	requestTracePrefixLen    = 8
)

const requestCreateSyntax = "exactl request create --file <path> [--agent <role> | --agent-role <role>] " +
	"[--portal <alias>] [--trace-id <uuid>] [--priority <low|normal|high|critical>] [--subject <text>] " +
	"[--skills <a,b>] [--tags <a,b>] [--target-branch <ref>] [--analyze] [--engine <heuristic|llm>] " +
	"[--config <path>] [-o <text|json>]"

var requestTracePattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

type requestCreateOptions struct {
	file         string
	agent        string
	agentRole    string
	portal       string
	traceID      string
	priority     string
	subject      string
	targetBranch string
	configPath   string
	output       string
	skills       []string
	tags         []string
	flow         bool
	analyze      bool
	engine       string
}

type requestCreateOutput struct {
	Event     string `json:"event"`
	TraceID   string `json:"trace_id"`
	RequestID string `json:"request_id"`
	Path      string `json:"path"`
	AgentRole string `json:"agent_role"`
	Subject   string `json:"subject"`
	Outcome   string `json:"outcome"`
}

type requestDirs struct {
	requests    *os.Root
	requestsRel string
	workspace   string
	runtime     string
	root        string
}

func requestCreateWords() []string { return []string{requestWord, requestCreateWord} }

func isRequestCreate(args []string) bool {
	words := requestCreateWords()
	if len(args) < len(words) {
		return false
	}
	for index, word := range words {
		if args[index] != word {
			return false
		}
	}
	return true
}

func runRequestCreate(args []string, stdout, stderr io.Writer) int {
	opts, valid := parseRequestCreateOptions(args)
	if !valid {
		return writeLine(stderr, "usage: "+requestCreateSyntax, exitUsage)
	}
	if opts.file == "" || (opts.traceID != "" && !requestTracePattern.MatchString(opts.traceID)) {
		return writeLine(stderr, "usage: "+requestCreateSyntax, exitUsage)
	}
	if reason := requestCreateRefusal(opts); reason != "" {
		return writeLine(stderr, requestErrorPrefix+reason, exitFailure)
	}
	dirs, err := requestCreateDirectories(opts)
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+err.Error(), exitFailure)
	}
	defer func() { _ = dirs.requests.Close() }()
	raw, err := platform.ReadBoundedInputFile(opts.file, schemas.MaxDocumentBytes)
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+boundedInputReason(err), exitFailure)
	}
	description, merged, err := mergeRequestInput(string(raw), opts)
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+err.Error(), exitFailure)
	}
	traceID := opts.traceID
	if traceID == "" {
		if traceID, err = newUUIDv4(); err != nil {
			return writeLine(stderr, requestErrorPrefix+"internal_error", exitFailure)
		}
	}
	prepared, err := prepareRequestFile(description, merged, traceID, dirs.requests)
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+requestFileReason(err), exitFailure)
	}
	var outcome string
	if merged.portal != "" {
		outcome, err = submitPreparedRequest(merged.portal, prepared, traceID, dirs)
	} else {
		outcome, err = publishPreparedRequest(dirs.requests, prepared.filename, prepared.content, traceID)
	}
	if err != nil {
		return writeLine(stderr, requestErrorPrefix+requestFileReason(err), exitFailure)
	}
	relPath := filepath.ToSlash(filepath.Join(dirs.workspace, dirs.requestsRel, prepared.filename))
	return writeRequestCreated(stdout, opts.output, requestCreateOutput{
		Event: requestCreatedEvent, TraceID: traceID, RequestID: strings.TrimSuffix(prepared.filename, ".md"),
		Path: relPath, AgentRole: prepared.agentRole, Subject: prepared.subject, Outcome: outcome,
	})
}

func requestCreateRefusal(opts requestCreateOptions) string {
	if opts.flow {
		return "flow_unsupported"
	}
	return ""
}

func requestCreateDirectories(opts requestCreateOptions) (requestDirs, error) {
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	startup, configDir, err := loadDaemonStartupConfig(ctx, opts.configPath, rand.Text(), nil)
	if err != nil {
		return requestDirs{}, errors.New(configQueryCategory(ctx, err))
	}
	root, err := platform.ResolveWorkspaceRoot(configDir, startup.Config.System.Root)
	if err != nil {
		return requestDirs{}, errors.New(configQueryCategory(ctx, err))
	}
	workspaceRoot, err := requestWorkspaceRoot(root, startup.Config.Paths.Workspace)
	if err != nil {
		return requestDirs{}, errors.New("watch_path_unsafe")
	}
	requests, requestsRel, err := platform.OpenLocalDir(workspaceRoot, startup.Config.Paths.Requests)
	if err != nil {
		return requestDirs{}, errors.New("watch_path_unsafe")
	}
	return requestDirs{
		requests: requests, requestsRel: requestsRel, workspace: startup.Config.Paths.Workspace,
		runtime: startup.Config.Paths.Runtime, root: root,
	}, nil
}

func requestWorkspaceRoot(root, configured string) (string, error) {
	if filepath.IsAbs(configured) {
		if err := os.MkdirAll(configured, requestDirMode); err != nil {
			return "", err
		}
		return filepath.Clean(configured), nil
	}
	workspace, _, err := platform.EnsureLocalDir(root, configured)
	return workspace, err
}

// preparedRequest is one formatted request file. Its subject and agentRole fields come from parsing content
// back, so the receipt reports what the stored file says.
type preparedRequest struct {
	filename  string
	content   string
	createdAt time.Time
	subject   string
	agentRole string
}

func prepareRequestFile(description string, merged mergedRequest, traceID string, requests *os.Root) (
	preparedRequest, error,
) {
	filename := "request-" + traceID[:requestTracePrefixLen] + ".md"
	createdAt := time.Now().UTC()
	existing, readErr := platform.ReadBoundedRequestFile(
		context.Background(), requests, filename, schemas.MaxDocumentBytes,
	)
	if readErr == nil {
		parsed, parseErr := l0.ParseRequestFile(string(existing))
		if parseErr != nil || parsed.Frontmatter.TraceID != traceID {
			return preparedRequest{}, platform.ErrRequestNameOccupied
		}
		if created, createErr := time.Parse(requestTimeLayout, parsed.Frontmatter.Created); createErr == nil {
			createdAt = created
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return preparedRequest{}, platform.ErrRequestNameOccupied
	}
	input := requestCreateInput(description, merged, traceID, createdAt)
	_, content, err := l0.FormatRequestFile(input)
	if err != nil {
		return preparedRequest{}, err
	}
	stored, err := l0.ParseRequestFile(content)
	if err != nil {
		return preparedRequest{}, err
	}
	prepared := preparedRequest{filename: filename, content: content, createdAt: createdAt}
	if stored.Frontmatter.Subject != nil {
		prepared.subject = *stored.Frontmatter.Subject
	}
	if stored.Frontmatter.AgentRole != nil {
		prepared.agentRole = *stored.Frontmatter.AgentRole
	}
	return prepared, nil
}

func submitPreparedRequest(portal string, prepared preparedRequest, traceID string, dirs requestDirs) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), configCheckTimeout)
	defer cancel()
	rtDir, err := daemonhost.OpenExistingRuntimeDir(dirs.root, dirs.runtime)
	if err != nil {
		return "", errors.New(requestDaemonUnavailable)
	}
	defer func() { _ = rtDir.Close() }()
	client, err := rtDir.Dial(ctx)
	if err != nil {
		return "", errors.New(requestDaemonUnavailable)
	}
	defer func() { _ = client.Close() }()
	sum := sha256.Sum256([]byte(prepared.content))
	resp, err := client.RequestSubmit(ctx, daemon.ControlRequest{
		Op: daemon.ControlOpRequestSubmit, Portal: portal, RequestName: prepared.filename,
		Request: []byte(prepared.content), FileSHA256: hex.EncodeToString(sum[:]), TraceID: traceID,
	})
	if err != nil {
		return "", errors.New(requestDaemonUnavailable)
	}
	if !resp.OK {
		if resp.Reason == "" {
			return "", errors.New(requestDaemonUnavailable)
		}
		return "", errors.New(resp.Reason)
	}
	if resp.Result == nil || resp.Result.Outcome == "" {
		return requestCreated, nil
	}
	return resp.Result.Outcome, nil
}

func publishPreparedRequest(requests *os.Root, filename, content, traceID string) (string, error) {
	existing, err := platform.ReadBoundedRequestFile(context.Background(), requests, filename, schemas.MaxDocumentBytes)
	if err == nil {
		parsed, parseErr := l0.ParseRequestFile(string(existing))
		if parseErr != nil || parsed.Frontmatter.TraceID != traceID {
			return "", platform.ErrRequestNameOccupied
		}
		if string(existing) == content {
			return requestUnchanged, nil
		}
		return "", errors.New("request_conflict")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", platform.ErrRequestNameOccupied
	}
	if writeErr := platform.WriteRequestFileNoReplace(requests, filename, []byte(content)); writeErr != nil {
		return "", writeErr
	}
	return requestCreated, nil
}

type mergedRequest struct {
	agentRole    string
	portal       string
	targetBranch string
	analyze      leaf.AnalysisMode
	priority     string
	subject      string
	skills       []string
	tags         []string
}

func mergeRequestInput(raw string, opts requestCreateOptions) (string, mergedRequest, error) {
	frontmatter, body := l0.SplitInputFrontmatter(raw)
	description := strings.TrimSpace(body)
	if description == "" {
		description = strings.TrimSpace(raw)
	}
	merged := initialMergedRequest(opts)
	if frontmatter == nil {
		return description, merged, nil
	}
	if frontmatter.Flow != nil {
		return "", mergedRequest{}, errors.New("flow_unsupported")
	}
	return description, mergeFrontmatter(frontmatter, merged), nil
}

func initialMergedRequest(opts requestCreateOptions) mergedRequest {
	agentRole := opts.agentRole
	if agentRole == "" {
		agentRole = opts.agent
	}
	analyze := leaf.AnalysisMode("")
	if opts.analyze {
		if opts.engine == string(leaf.AnalysisModeLLM) {
			analyze = leaf.AnalysisModeLLM
		} else {
			analyze = leaf.AnalysisModeHeuristic
		}
	}
	return mergedRequest{
		agentRole: agentRole, portal: opts.portal, targetBranch: opts.targetBranch, analyze: analyze,
		priority: opts.priority, subject: opts.subject, skills: opts.skills, tags: opts.tags,
	}
}

func mergeFrontmatter(frontmatter *l0.RequestFrontmatter, merged mergedRequest) mergedRequest {
	if merged.agentRole == "" && frontmatter.AgentRole != nil {
		merged.agentRole = *frontmatter.AgentRole
	}
	if merged.portal == "" && frontmatter.Portal != nil {
		merged.portal = *frontmatter.Portal
	}
	if merged.targetBranch == "" && frontmatter.TargetBranch != nil {
		merged.targetBranch = *frontmatter.TargetBranch
	}
	if merged.analyze == "" && frontmatter.Analyze != nil {
		merged.analyze = *frontmatter.Analyze
	}
	if merged.priority == "" {
		merged.priority = frontmatter.Priority
	}
	if merged.subject == "" && frontmatter.Subject != nil {
		merged.subject = *frontmatter.Subject
	}
	if len(merged.skills) == 0 {
		merged.skills = l0.NormalizeFrontmatterList(frontmatter.Skills)
	}
	if len(merged.tags) == 0 {
		merged.tags = l0.NormalizeFrontmatterList(frontmatter.Tags)
	}
	return merged
}

func requestCreateInput(
	description string, merged mergedRequest, traceID string, createdAt time.Time,
) l0.RequestCreateInput {
	agentRole := merged.agentRole
	if agentRole == "" {
		agentRole = leaf.DefaultAgentRole
	}
	return l0.RequestCreateInput{
		Description: description, AgentRole: agentRole, Portal: merged.portal,
		TargetBranch: merged.targetBranch, Analyze: merged.analyze, Priority: merged.priority, Subject: merged.subject,
		Skills: merged.skills, Tags: merged.tags, Source: l0.RequestSourceFile,
		CreatedBy: "operator", TraceID: traceID, CreatedAt: createdAt,
	}
}

func boundedInputReason(err error) string {
	if errors.Is(err, platform.ErrRequestFileTooLarge) {
		return "request_too_large"
	}
	return "request_invalid"
}

func requestFileReason(err error) string {
	switch {
	case errors.Is(err, platform.ErrRequestNameOccupied):
		return "request_filename_collision"
	case errors.Is(err, platform.ErrRequestFileTooLarge):
		return "request_too_large"
	case errors.Is(err, platform.ErrRequestInputInvalid):
		return "request_invalid"
	}
	if fileErr, ok := errors.AsType[*l0.RequestFileError](err); ok {
		return fileErr.Category
	}
	return err.Error()
}

func writeRequestCreated(out io.Writer, format string, value requestCreateOutput) int {
	if format == requestJSONOutput {
		encoded, err := json.Marshal(value)
		if err != nil {
			return exitFailure
		}
		return writeLine(out, string(encoded), exitOK)
	}
	return writeLine(out, fmt.Sprintf(
		"%s %s (trace_id=%s, outcome=%s)", value.Event, value.Path, value.TraceID, value.Outcome,
	), exitOK)
}

func parseRequestCreateOptions(args []string) (requestCreateOptions, bool) {
	var opts requestCreateOptions
	for len(args) > 0 {
		option, value, rest := takeConfigOption(args[0], args[1:])
		if !opts.set(option, value) {
			return requestCreateOptions{}, false
		}
		args = rest
	}
	if opts.output == "" {
		opts.output = requestTextOutput
	}
	if opts.output != requestTextOutput && opts.output != requestJSONOutput {
		return requestCreateOptions{}, false
	}
	return opts, true
}

func (o *requestCreateOptions) set(option, value string) bool {
	if o.setValue(option, value) {
		return true
	}
	return o.setListOrFlag(option, value)
}

func (o *requestCreateOptions) setValue(option, value string) bool {
	switch option {
	case requestFileFlag:
		return setLogValue(&o.file, value)
	case requestAgentFlag:
		return setLogValue(&o.agent, value)
	case requestAgentRoleFlag:
		return setLogValue(&o.agentRole, value)
	case requestPortalFlag:
		return setLogValue(&o.portal, value)
	case requestTraceIDFlag:
		return setLogValue(&o.traceID, value)
	case requestPriorityFlag:
		if !validRequestPriority(value) {
			return false
		}
		return setLogValue(&o.priority, value)
	case requestSubjectFlag:
		return setLogValue(&o.subject, value)
	case requestTargetFlag:
		return setLogValue(&o.targetBranch, value)
	case configPathFlag:
		return setLogValue(&o.configPath, value)
	case configOutputShort, configOutputLong:
		return setLogValue(&o.output, value)
	default:
		return false
	}
}

func (o *requestCreateOptions) setListOrFlag(option, value string) bool {
	switch option {
	case requestSkillsFlag:
		o.skills = splitRequestList(value)
		return true
	case requestTagsFlag:
		o.tags = splitRequestList(value)
		return true
	case requestFlowFlag:
		o.flow = true
		return value == ""
	case requestAnalyzeFlag:
		o.analyze = true
		return value == ""
	case requestEngineFlag:
		return setLogValue(&o.engine, value)
	default:
		return false
	}
}

func validRequestPriority(value string) bool {
	switch value {
	case requestPriorityLow, l0.RequestPriorityNormal, requestPriorityHigh, requestPriorityCrit:
		return true
	default:
		return false
	}
}

func splitRequestList(value string) []string {
	parts := strings.Split(value, requestFieldDivider)
	items := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			items = append(items, trimmed)
		}
	}
	return items
}
