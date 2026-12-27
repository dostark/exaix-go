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

func renderSkillBlock(heading, intro string, skills []SkillMatch, includeExamples bool) string {
	if len(skills) == 0 {
		return ""
	}
	var out strings.Builder
	fmt.Fprintf(&out, "### %s\n%s\n\n", heading, intro)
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
		"APPLICABLE SKILLS & PROCEDURES",
		"The following specialized procedures should be applied to this task:",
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
		"REQUIRED SKILLS & CONTRACT",
		"The following procedures are MANDATORY and must be applied in full:",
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
	var fitted ExecutionSkillsText
	var kept []SkillMatch
	for _, skill := range slices.Concat(skillsWhere(skills, true), skillsWhere(skills, false)) {
		next := append(slices.Clip(kept), skill)
		text := executionSkillsText(next)
		switch {
		case maxRunes == 0 || utf8.RuneCountInString(text) <= maxRunes:
			kept, fitted.Text = next, text
		case skill.Critical:
			fitted.CriticalDropped = true
		default:
			fitted.Dropped = append(fitted.Dropped, skill.SkillID)
		}
	}
	return fitted
}

func executionSkillsText(skills []SkillMatch) string {
	context := skillsContext(skills)
	critical, ordinary := RenderCriticalSkillsSection(context), RenderSkillsSection(context, false)
	if critical != "" && ordinary != "" {
		return critical + promptSegmentJoin + ordinary
	}
	return critical + ordinary
}
