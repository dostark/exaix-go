package l0

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

// SkillExamplesHeading is the heading that separates the examples section from a skill body.
const SkillExamplesHeading = "## Examples"

var nextHeadingPattern = regexp.MustCompile(`\n##[` + jsSpaceClass + `]`)

// PortalContextArgs are the inputs of a portal context block. An empty RepositoryRoot means the portal root.
type PortalContextArgs struct {
	PortalAlias    string
	PortalRoot     string
	RepositoryRoot string
	FileList       string
}

// BuildPortalContextBlock renders the portal context block of a prompt.
func BuildPortalContextBlock(args PortalContextArgs) string {
	repositoryRoot := args.RepositoryRoot
	if repositoryRoot == "" {
		repositoryRoot = args.PortalRoot
	}
	actions := leaf.PortalContextRequiredActions()
	for i, action := range actions {
		actions[i] = "- " + action
	}
	lines := []string{
		"## " + leaf.PortalContextSectionTitle,
		leaf.PortalContextAliasLabel + ": " + args.PortalAlias,
		leaf.PortalContextRootLabel + ": " + args.PortalRoot,
		leaf.PortalContextRepositoryLabel + ": " + repositoryRoot,
	}
	if args.FileList != "" {
		lines = append(lines, "", "### File List:", args.FileList)
	}
	lines = append(lines, "", leaf.PortalContextRequiredActionsTitle+":", strings.Join(actions, "\n"))
	return strings.Join(lines, "\n")
}

func isJSLineTerminator(r rune) bool {
	return r == '\n' || r == '\r' || r == ' ' || r == ' '
}

// examplesHeadingIndex finds a line that holds only the examples heading.
func examplesHeadingIndex(body string) (int, bool) {
	for offset := 0; offset < len(body); {
		found := strings.Index(body[offset:], SkillExamplesHeading)
		if found < 0 {
			return 0, false
		}
		start := offset + found
		end := start + len(SkillExamplesHeading)
		before, _ := utf8.DecodeLastRuneInString(body[:start])
		after, _ := utf8.DecodeRuneInString(body[end:])
		if (start == 0 || isJSLineTerminator(before)) && (end == len(body) || isJSLineTerminator(after)) {
			return start, true
		}
		offset = start + 1
	}
	return 0, false
}

// splitExamples splits the text after the examples heading at the next level two heading.
func splitExamples(body string, index int) (before, examples, after string) {
	rest := strings.TrimLeft(body[index+len(SkillExamplesHeading):], "\n")
	before = strings.TrimRight(body[:index], "\n")
	next := nextHeadingPattern.FindStringIndex(rest)
	if next == nil {
		return before, strings.TrimRight(rest, "\n"), ""
	}
	return before, strings.TrimRight(rest[:next[0]], "\n"), strings.TrimLeft(rest[next[0]:], "\n")
}

// StripExamplesSection removes the examples section and joins the other sections with one blank line.
func StripExamplesSection(body string) string {
	index, found := examplesHeadingIndex(body)
	if !found {
		return body
	}
	before, _, after := splitExamples(body, index)
	if before != "" && after != "" {
		return before + "\n\n" + after
	}
	if before != "" {
		return before
	}
	return after
}

func renderLinkedReferences(skill SkillMatch) string {
	linked := make([]SkillReferenceFile, 0, len(skill.References))
	for _, reference := range skill.References {
		if reference.Linked {
			linked = append(linked, reference)
		}
	}
	slices.SortStableFunc(linked, func(a, b SkillReferenceFile) int { return strings.Compare(a.Path, b.Path) })
	var out strings.Builder
	for _, reference := range linked {
		fmt.Fprintf(&out, "##### Reference: %s\n%s\n\n", reference.Path, reference.Content)
	}
	return out.String()
}

// RenderSkillEntry renders one skill block. The trimmed form drops the examples and the reference files.
func RenderSkillEntry(skill SkillMatch, includeExamples bool) string {
	var out strings.Builder
	fmt.Fprintf(&out, "#### %s\n%s\n\n", skill.Name, skill.Description)
	instructions := skill.Content
	if !includeExamples {
		instructions = StripExamplesSection(skill.Content)
	}
	fmt.Fprintf(&out, "**Instructions:**\n%s\n\n", instructions)
	if includeExamples {
		out.WriteString(renderLinkedReferences(skill))
	}
	if len(skill.Tags) > 0 {
		fmt.Fprintf(&out, "*Tags: %s*\n\n", strings.Join(skill.Tags, ", "))
	}
	return out.String()
}

const (
	criticalSkillsLead = "### REQUIRED SKILLS & CONTRACT\n" +
		"The following procedures are MANDATORY and must be applied in full:\n\n"
	ordinarySkillsLead = "### APPLICABLE SKILLS & PROCEDURES\n" +
		"The following specialized procedures should be applied to this task:\n\n"
)

func renderSkillBlock(lead string, skills []SkillMatch, includeExamples bool) string {
	if len(skills) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString(lead)
	for _, skill := range skills {
		out.WriteString(RenderSkillEntry(skill, includeExamples))
	}
	return out.String()
}

func skillsWhere(skills []SkillMatch, critical bool) []SkillMatch {
	var selected []SkillMatch
	for _, skill := range skills {
		if skill.Critical == critical {
			selected = append(selected, skill)
		}
	}
	return selected
}

// RenderSkillsSection renders the ordinary skills. The trimmed form drops each examples section.
func RenderSkillsSection(context *SkillsContext, trimmed bool) string {
	if context == nil || len(context.Matched) == 0 {
		return ""
	}
	output := renderSkillBlock(
		ordinarySkillsLead,
		skillsWhere(context.Matched, false),
		!trimmed,
	)
	if output != "" && int64(len(context.Matched)) < context.TotalAvailable {
		output += fmt.Sprintf(
			"*(Note: %d additional skills were matched but omitted due to context budget)*\n",
			context.TotalAvailable-int64(len(context.Matched)),
		)
	}
	return jsTrim(output)
}

// RenderCriticalSkillsSection renders the critical skills in full.
func RenderCriticalSkillsSection(context *SkillsContext) string {
	if context == nil || len(context.Matched) == 0 {
		return ""
	}
	return jsTrim(renderSkillBlock(
		criticalSkillsLead,
		skillsWhere(context.Matched, true),
		true,
	))
}

// ExecutionSkillsText is the skills section of an execution prompt.
type ExecutionSkillsText struct {
	Text string
	// Dropped holds the IDs of the ordinary skills that did not fit.
	Dropped []string
	// CriticalDropped is true when a critical skill did not fit. The text then has no valid use.
	CriticalDropped bool
}

// FitExecutionSkills renders the critical skills and then the ordinary skills in at most maxRunes runes. It
// keeps or drops each skill as a whole, and it keeps a later skill that still fits. Zero sets no bound.
func FitExecutionSkills(skills []SkillMatch, maxRunes int) ExecutionSkillsText {
	critical, dropped := fitSkillEntries(criticalSkillsLead, skillsWhere(skills, true), maxRunes)
	fitted := ExecutionSkillsText{Text: critical, CriticalDropped: len(dropped) > 0}
	lead := ordinarySkillsLead
	if critical != "" {
		lead = critical + promptSegmentJoin + lead
	}
	ordinary, dropped := fitSkillEntries(lead, skillsWhere(skills, false), maxRunes)
	if ordinary != "" {
		fitted.Text = ordinary
	}
	fitted.Dropped = dropped
	return fitted
}

// fitSkillEntries returns lead and the entries that fit, without space at the end, and the IDs of the others.
// It returns no text when no entry fits. It renders each skill once and counts the runes as it adds an entry.
func fitSkillEntries(lead string, skills []SkillMatch, maxRunes int) (text string, dropped []string) {
	var out strings.Builder
	out.WriteString(lead)
	runes := utf8.RuneCountInString(lead)
	for _, skill := range skills {
		entry := RenderSkillEntry(skill, true)
		// Only the last entry loses its space at the end, and each entry starts with visible text.
		if maxRunes != 0 && runes+utf8.RuneCountInString(jsTrim(entry)) > maxRunes {
			dropped = append(dropped, skill.SkillID)
			continue
		}
		out.WriteString(entry)
		runes += utf8.RuneCountInString(entry)
	}
	if out.Len() == len(lead) {
		return "", dropped
	}
	return jsTrim(out.String()), dropped
}
