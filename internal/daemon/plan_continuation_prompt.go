package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// builtPrompt is one assembled planning prompt and the limits that every validation retry of it must fit.
type builtPrompt struct {
	text         string
	feedback     l0.PlanFeedbackLimits
	budget       l0.PromptBudget
	match        *l0.SkillMatchResult
	matchedTools [][]string
	agentRole    string
	resolved     *resolvedSkills
	// skillsSlot is the encoded list of the skills whose text is in the prompt.
	skillsSlot []byte
}

// resolvedSkills carries the kept skills.resolved payload of one admitted run.
type resolvedSkills struct {
	skillIDs   []string
	pinned     []string
	matched    []string
	defaults   []string
	suppressed []string
	digests    map[string]string
}

const (
	outputContractSkillPlan        = "response-contract"
	outputContractSkillAnalysis    = "response-contract-code-analysis"
	outputContractSkillSecurity    = "response-contract-security-analysis"
	outputContractSkillQA          = "response-contract-qa"
	outputContractSkillPerformance = "response-contract-performance"
	outputContractSkillVerdict     = "response-contract-judge"
	unknownAgentRole               = "unknown"
)

func resolvedDefaultSkills(
	contract schemas.Field[leaf.OutputContract], defaults []string,
) []string {
	ids := make([]string, 0, len(defaults)+1)
	if contract.IsSet() {
		if skill := outputContractSkill(contract.Value); skill != "" {
			ids = append(ids, skill)
		}
	}
	for _, id := range defaults {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func outputContractSkill(contract leaf.OutputContract) string {
	switch contract {
	case leaf.OutputContractPlan:
		return outputContractSkillPlan
	case leaf.OutputContractAnalysis:
		return outputContractSkillAnalysis
	case leaf.OutputContractSecurity:
		return outputContractSkillSecurity
	case leaf.OutputContractQA:
		return outputContractSkillQA
	case leaf.OutputContractPerformance:
		return outputContractSkillPerformance
	case leaf.OutputContractVerdict:
		return outputContractSkillVerdict
	default:
		return ""
	}
}

// presentSuppressedSkills returns the suppressed ids that are present in the merged set, in merge order.
func presentSuppressedSkills(merged, suppressed []string) []string {
	present := make([]string, 0)
	for _, id := range merged {
		if slices.Contains(suppressed, id) {
			present = append(present, id)
		}
	}
	return present
}

// filterSuppressedSkills removes the suppressed ids from the loaded skill context.
func filterSuppressedSkills(skills *l0.SkillsContext, suppressed []string) *l0.SkillsContext {
	if skills == nil || len(suppressed) == 0 {
		return skills
	}
	matches := make([]l0.SkillMatch, 0, len(skills.Matched))
	for _, match := range skills.Matched {
		if !slices.Contains(suppressed, match.SkillID) {
			matches = append(matches, match)
		}
	}
	if len(matches) == 0 {
		return nil
	}
	return &l0.SkillsContext{Matched: matches, TotalAvailable: int64(len(matches))}
}

// filterSuppressedMatchedTools drops the matched-skill tool entries for suppressed matched ids.
func filterSuppressedMatchedTools(matchedIDs []string, matchedTools [][]string, suppressed []string) [][]string {
	if len(suppressed) == 0 || len(matchedTools) == 0 || len(matchedTools) != len(matchedIDs) {
		return matchedTools
	}
	filtered := make([][]string, 0, len(matchedTools))
	for index, tools := range matchedTools {
		if slices.Contains(suppressed, matchedIDs[index]) {
			continue
		}
		filtered = append(filtered, tools)
	}
	return filtered
}

// buildPrompt returns the assembled prompt, or the refusal reason when the skills cannot load or the skills slot
// cannot hold them (skill_load_failed) or the prompt cannot fit its budget (prompt_budget_exceeded).
//
//nolint:revive // The explicit inputs keep prompt assembly readable.
func (c *PlanContinuation) buildPrompt(
	ctx context.Context, snapshot PlanningConfigSnapshot, request schemas.FactoryRequest, run schemas.Run,
	loaded l1.LoadedBlueprint, parsed l0.ParsedRequestFile, portalContext string,
	analysis *schemas.RequestAnalysis,
) (prompt builtPrompt, refusal string) {
	requested := requestedSkills(parsed.Frontmatter.Skills)
	defaults := resolvedDefaultSkills(loaded.Frontmatter.OutputContract, loaded.Frontmatter.DefaultSkills.Value)
	match := l0.SkillMatchRequest{
		Text: parsed.Body, Tags: l0.NormalizeFrontmatterList(parsed.Frontmatter.Tags),
	}
	if analysis != nil {
		match = l0.ApplyAnalysis(match, *analysis)
	}
	loadedSkills, err := c.cfg.Skills.LoadSkills(ctx, SkillLoadRequest{
		Requested: requested, Defaults: defaults,
		Match: match, Settings: snapshot.Config.Skills,
	})
	if err != nil {
		if tier0Err, ok := errors.AsType[*l0.SkillTier0Error](err); ok {
			skillID := ""
			if loadErr, hasID := errors.AsType[*SkillLoadError](err); hasID {
				skillID = loadErr.SkillID
			}
			c.cfg.Logger.Warn(EventSkillTier0Rejected,
				fieldRunID, string(run.RunID),
				fieldSkillID, skillID,
				fieldRule, tier0Err.Rule,
				fieldReasonCode, tier0Err.Detail,
			)
		}
		return builtPrompt{}, reasonSkillLoadFailed
	}
	matchedIDs := make([]string, 0)
	if loadedSkills.Match != nil {
		for _, match := range loadedSkills.Match.Matched {
			matchedIDs = append(matchedIDs, match.SkillID)
		}
	}
	suppressed := presentSuppressedSkills(
		l0.MergePlanningSkills(requested, matchedIDs, defaults, nil), c.cfg.SuppressedSkills,
	)
	resolved := &resolvedSkills{
		skillIDs: l0.MergePlanningSkills(requested, matchedIDs, defaults, c.cfg.SuppressedSkills),
		pinned:   append([]string{}, requested...), matched: matchedIDs, defaults: defaults,
		suppressed: suppressed,
	}
	agentRole := loaded.AgentRole
	if agentRole == "" {
		agentRole = unknownAgentRole
	}
	skills := filterSuppressedSkills(loadedSkills.Skills, c.cfg.SuppressedSkills)
	matchedTools := filterSuppressedMatchedTools(matchedIDs, loadedSkills.MatchedTools, c.cfg.SuppressedSkills)
	model := run.Agent.Model
	if model == "" {
		model = c.cfg.Model
	}
	result, err := l0.AssemblePlanningPrompt(l0.PlanningPromptInput{
		Blueprint: loaded.SystemPrompt, TaskBody: request.Objective, Enrichment: c.runEnrichment(ctx, run.RunID),
		Skills:        skills,
		PortalContext: portalContext, ModelID: model, ContextWindow: c.cfg.ContextWindow,
		BudgetPolicy: c.cfg.BudgetPolicy, Tokenizer: c.cfg.Tokenizer,
	})
	built := builtPrompt{
		match: loadedSkills.Match, matchedTools: matchedTools, agentRole: agentRole, resolved: resolved,
	}
	if err != nil {
		return built, reasonPromptBudgetExceeded
	}
	resolvedEntries := resolvedSkillEntries(result.Skills)
	resolved.digests = skillDigestsMap(resolvedEntries)
	// The slot is written after the provider call, so its limits must refuse here.
	built.skillsSlot, err = l1.EncodeResolvedSkillsState(l1.ResolvedSkillsState{
		SchemaVersion: l1.ResolvedSkillsSchemaV1, Skills: resolvedEntries,
	})
	if err != nil {
		return built, reasonSkillLoadFailed
	}
	c.cfg.Logger.Info(RecordPlanningPromptBudget, fieldRunID, string(run.RunID),
		fieldIncluded, result.Included, fieldDropped, result.Dropped)
	feedback := l0.PlanFeedbackLimits{
		MaxBytes: leaf.MaxPlanningPromptBytes, Tokenizer: c.cfg.Tokenizer, ModelID: model,
	}
	// A retry prompt fits the same token total as the first prompt; a relaxed budget keeps the byte bound only.
	if l0.PromptBudgetEnforced(c.cfg.BudgetPolicy, false) {
		feedback.MaxTokens = result.Budget.TotalBudgetTokens
	}
	built.text, built.feedback, built.budget = result.Prompt, feedback, result.Budget
	return built, ""
}

func (c *PlanContinuation) journalSkillRows(
	ctx context.Context, admitted AdmittedIngress, prompt builtPrompt,
) error {
	if prompt.match != nil {
		if err := c.appendRequired(ctx, EventSkillsMatchCompleted, admitted,
			skillsMatchCompletedPayload(*prompt.match)); err != nil {
			return err
		}
	}
	if prompt.resolved != nil {
		c.append(ctx, EventSkillsResolved, admitted, skillsResolvedPayload(prompt.agentRole, *prompt.resolved))
	}
	return nil
}

func skillsResolvedPayload(agentRole string, resolved resolvedSkills) map[string]any {
	digests := resolved.digests
	if digests == nil {
		digests = map[string]string{}
	}
	return map[string]any{
		"agent_role":           agentRole,
		"skill_ids":            resolved.skillIDs,
		"skill_count":          len(resolved.skillIDs),
		"pinned_skill_ids":     resolved.pinned,
		"matched_skill_ids":    resolved.matched,
		"default_skill_ids":    resolved.defaults,
		"suppressed_skill_ids": resolved.suppressed,
		"skill_digests":        digests,
	}
}

func skillDigestsMap(entries []l1.ResolvedSkill) map[string]string {
	digests := make(map[string]string, len(entries))
	for _, entry := range entries {
		if formatted := l1.FormatSkillDigest(entry.SHA256); formatted != "" {
			digests[entry.ID] = formatted
		}
	}
	return digests
}

func skillsMatchCompletedPayload(result l0.SkillMatchResult) map[string]any {
	ids := make([]string, 0, len(result.Matched))
	confidences := make(map[string]float64, len(result.Matched))
	triggers := make(map[string]string, len(result.Matched))
	for _, match := range result.Matched {
		ids = append(ids, match.SkillID)
		confidences[match.SkillID] = match.Confidence
		triggers[match.SkillID] = result.TriggersSourceByName[match.SkillID]
	}
	return map[string]any{
		"matched_skill_ids":       ids,
		"matched_count":           len(result.Matched),
		"confidence_by_name":      confidences,
		"triggers_source_by_name": triggers,
		"total_available":         result.TotalAvailable,
		"max_per_request":         result.MaxPerRequest,
		"budget_truncated":        result.BudgetTruncated,
	}
}

// requestedSkills reads the request skill pins with the kept normalizer: a YAML list, one string, a comma list or a
// JSON-array string. Duplicates stay; l0.MergePlanningSkills keeps the first.
func requestedSkills(raw json.RawMessage) []string {
	return l0.NormalizeFrontmatterList(raw)
}

func (c *PlanContinuation) publishPlan(
	ctx context.Context, admitted AdmittedIngress, plan schemas.Plan, revision int,
) (string, schemas.Plan, error) {
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return "", schemas.Plan{}, err
	}
	item, err := l1.PlanSlotItemForRevision(revision)
	if err != nil {
		return "", schemas.Plan{}, err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, item)
	if err != nil {
		return "", schemas.Plan{}, err
	}
	encoded, err := schemas.EncodePlan(plan)
	if err != nil {
		return "", schemas.Plan{}, err
	}
	if _, err = schemas.DecodePlan(encoded, schemas.DefaultLimits()); err != nil {
		return "", schemas.Plan{}, err
	}
	published, err := runDir.PublishRunContent(ctx, slot, encoded)
	if err != nil {
		if slotConflict(err) {
			return "", schemas.Plan{}, corruptRunContent()
		}
		return "", schemas.Plan{}, err
	}
	stored, err := runDir.ReadRunContent(ctx, slot)
	if err != nil {
		return "", schemas.Plan{}, err
	}
	storedPlan, err := schemas.DecodePlan(stored, schemas.DefaultLimits())
	if err != nil {
		return "", schemas.Plan{}, &l1.RunDirectoryError{Category: l1.RunErrorCorrupt}
	}
	return published.Digest, storedPlan, nil
}

func slotConflict(err error) bool {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	return ok && runErr.Category == l1.RunErrorConflict
}

// publishSkills stores the skills that shaped the plan. Execution loads the same names and compares them.
func (c *PlanContinuation) publishSkills(
	ctx context.Context, admitted AdmittedIngress, encoded []byte,
) error {
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotSkills, SkillsSlotItem)
	if err != nil {
		return err
	}
	_, err = runDir.PublishRunContent(ctx, slot, encoded)
	return err
}

func resolvedSkillEntries(skills []l0.SkillMatch) []l1.ResolvedSkill {
	entries := make([]l1.ResolvedSkill, 0, len(skills))
	for _, skill := range skills {
		entries = append(entries, l1.ResolvedSkill{
			ID: skill.SkillID, SHA256: skill.ContentSha256, Critical: skill.Critical,
		})
	}
	return entries
}

// commitRevision commits the plan revision rows and awaiting state in one transaction.
func (c *PlanContinuation) commitRevision(
	ctx context.Context, admitted AdmittedIngress, revision int, digest string,
) (time.Time, error) {
	state := l1.PlanRevisionState{
		RunID: admitted.RunID, PlanDigest: leaf.Digest(digest), PlanRevision: revision,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		return time.Time{}, err
	}
	if _, err = l1.DecodePlanRevisionState(raw, schemas.DefaultLimits()); err != nil {
		return time.Time{}, err
	}
	committedAt := c.cfg.Clock()
	_, err = c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(admitted.RunID)
		if readErr != nil {
			return readErr
		}
		event, transitionErr := l0.TransitionRunState(
			admitted.RunID, leaf.Digest(digest), events, leaf.RunStateAwaitingPlanApproval,
		)
		if transitionErr != nil {
			return transitionErr
		}
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: committedAt,
			},
			Event: event,
		}
		if appendErr := tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry}); appendErr != nil {
			return appendErr
		}
		return tx.AppendInputs([]l1.JournalInput{
			c.journalInputAt(admitted, EventPlanParsed, raw, committedAt),
			c.journalInputAt(admitted, EventPlanCreated, raw, committedAt),
		})
	})
	if err != nil {
		return time.Time{}, err
	}
	return committedAt, nil
}

func (c *PlanContinuation) journalInputAt(
	admitted AdmittedIngress, action string, payload []byte, at time.Time,
) l1.JournalInput {
	return l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: payload, Timestamp: at,
	}
}

// planViewState carries the parsed plan and trusted facts of one view.
type planViewState struct {
	run     schemas.Run
	request schemas.FactoryRequest
	parsed  l0.ParsedRequestFile
	plan    schemas.Plan
	thought string
	digest  string
}

func (c *PlanContinuation) writeView(
	ctx context.Context, admitted AdmittedIngress, state planViewState, createdAt time.Time,
) {
	filename, markdown, err := c.renderPlanView(ctx, admitted, state, createdAt)
	if err == nil {
		err = c.storePlanView(ctx, filename, []byte(markdown))
	}
	if err != nil {
		c.logPlanViewWriteFailed(admitted.RunID, state.request.RequestID, err)
		return
	}
	c.cfg.Logger.Info(RecordPlanViewWritten, fieldRunID, string(admitted.RunID),
		fieldRequestID, string(state.request.RequestID), fieldPlanDigest, state.digest)
}

func (c *PlanContinuation) renderPlanView(
	ctx context.Context, admitted AdmittedIngress, state planViewState, createdAt time.Time,
) (filename, markdown string, err error) {
	usage, err := c.cfg.Tokens(ctx, admitted.TraceID)
	if err != nil {
		return "", "", err
	}
	// The view keeps the originating request subject and never the subject the model wrote, as the frozen
	// PlanWriter does. A request without a subject gives a view without one.
	subject := ""
	if state.parsed.Frontmatter.Subject != nil {
		subject = *state.parsed.Frontmatter.Subject
	}
	targetBranch := state.run.WorkingBranch
	if state.parsed.Frontmatter.TargetBranch != nil && *state.parsed.Frontmatter.TargetBranch != "" {
		targetBranch = *state.parsed.Frontmatter.TargetBranch
	}
	portal := ""
	if state.parsed.Frontmatter.Portal != nil {
		portal = *state.parsed.Frontmatter.Portal
	}
	filename, markdown, err = l0.RenderPlanMarkdown(l0.PlanRenderInput{
		Plan: state.plan, Thought: state.thought, RequestID: string(admitted.RequestID),
		TraceID: admitted.TraceID, AgentRole: state.run.Agent.Blueprint, Model: state.run.Agent.Model,
		Portal: portal, TargetBranch: targetBranch, Subject: subject, CreatedAt: createdAt,
		Usage: usage,
	})
	if err != nil {
		return "", "", err
	}
	if _, idErr := l0.ApprovedArchiveName(string(admitted.RequestID), createdAt, 0); idErr != nil ||
		!ValidRequestFileName(filename) {
		return "", "", &PlanViewError{Reason: PlanViewReasonInvalidRequest}
	}
	return filename, markdown, nil
}

func (c *PlanContinuation) storePlanView(ctx context.Context, filename string, data []byte) error {
	if c.cfg.Views == nil {
		return ErrInvalidStartup
	}
	return c.cfg.Views(ctx, filename, data)
}

func (c *PlanContinuation) logPlanViewWriteFailed(
	runID leaf.RunID, requestID leaf.RequestID, err error,
) {
	c.cfg.Logger.Error(RecordPlanViewWriteFailed, fieldRunID, string(runID),
		fieldRequestID, string(requestID), fieldReasonCode, planViewFailureReason(err))
}

// PlanReplyDigest returns the SHA-256 digest of one plan reply.
func PlanReplyDigest(reply []byte) leaf.Digest {
	sum := sha256.Sum256(reply)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}
