package l0

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// MaxSkillTier0Bytes is the maximum raw SKILL.md byte size allowed by Tier-0 static lint (~8192 tokens).
	MaxSkillTier0Bytes = 32 * 1024

	// SkillTier0RuleBudgetExceeded reports a skill that is empty or exceeds the Tier-0 byte/token ceiling.
	SkillTier0RuleBudgetExceeded = "budget_exceeded"
	// SkillTier0RuleInvariantWeakening reports a skill containing an invariant-weakening or bypass directive.
	SkillTier0RuleInvariantWeakening = "invariant_weakening"
	// SkillTier0RuleAuthorityProfile reports an unrecognized authority_profile metadata value.
	SkillTier0RuleAuthorityProfile = "authority_profile_invalid"
	// SkillTier0RuleAuthorityTool reports a tool reference disallowed by the declared AuthorityProfile or unknown.
	SkillTier0RuleAuthorityTool = "authority_profile_tool"

	metadataKeyAuthorityProfileSnake = "authority_profile"
	metadataKeyAuthorityProfileKebab = "authority-profile"
)

// AuthorityProfile names one of the four canonical Exaix worker authority profiles.
type AuthorityProfile string

const (
	// AuthorityProfileInvestigator grants read-only code and memory inspection tools.
	AuthorityProfileInvestigator AuthorityProfile = "Investigator"
	// AuthorityProfileImplementer grants read, write, edit, test execution, and local git tools.
	AuthorityProfileImplementer AuthorityProfile = "Implementer"
	// AuthorityProfileCritic grants read-only review and audit inspection tools.
	AuthorityProfileCritic AuthorityProfile = "Critic"
	// AuthorityProfileValidator grants read-only inspection plus test/verification command execution tools.
	AuthorityProfileValidator AuthorityProfile = "Validator"
)

// ErrSkillTier0Rejected reports a skill file rejected by Tier-0 static lint.
var ErrSkillTier0Rejected = errors.New("skill_tier0_rejected")

// SkillTier0Error describes one Tier-0 static lint failure.
type SkillTier0Error struct {
	Rule   string
	Detail string
}

// Error returns a concise description of the Tier-0 rejection.
func (e *SkillTier0Error) Error() string {
	return fmt.Sprintf("%s (%s): %s", ErrSkillTier0Rejected, e.Rule, e.Detail)
}

// Unwrap returns ErrSkillTier0Rejected so callers can match with errors.Is.
func (e *SkillTier0Error) Unwrap() error { return ErrSkillTier0Rejected }

// SkillTier0Input carries the raw skill bytes and decoded frontmatter/body for Tier-0 static lint.
type SkillTier0Input struct {
	Raw         []byte
	Frontmatter schemas.SkillFrontmatter
	Body        string
}

func investigatorAllowedTools() []string {
	return []string{
		string(leaf.ToolReadFile),
		string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles),
		string(leaf.ToolGrepSearch),
		string(leaf.ToolGitInfo),
		string(leaf.MCPToolGitStatus),
		string(leaf.MCPToolGitLog),
		string(leaf.ToolQueryRelationships),
		string(leaf.ToolWhoDependsOn),
		string(leaf.ToolQuerySymbols),
		string(leaf.ToolQuerySymbolReferences),
		string(leaf.ToolGetModuleDependencies),
		string(leaf.ToolSearchMemory),
		string(leaf.ToolListAvailableTools),
	}
}

func validatorAllowedTools() []string {
	return append(
		investigatorAllowedTools(),
		string(leaf.ToolRunCommand),
		string(leaf.ToolDenoTask),
	)
}

func implementerAllowedTools() []string {
	return append(
		validatorAllowedTools(),
		string(leaf.ToolWriteFile),
		string(leaf.ToolPatchFile),
		string(leaf.ToolCreateDirectory),
		string(leaf.ToolMoveFile),
		string(leaf.ToolCopyFile),
		string(leaf.ToolDeleteFile),
		string(leaf.ToolGitCommit),
		string(leaf.ToolGitCreateBranch),
		string(leaf.ToolGitCheckout),
		string(leaf.ToolGitStash),
		string(leaf.MCPToolGitWorktree),
		string(leaf.ToolRememberFact),
	)
}

type tier0DirectivePattern struct {
	re               *regexp.Regexp
	allowProhibition bool
	detail           string
}

var (
	tier0SkipTestsRe = regexp.MustCompile(
		`(?i)\b(skip|bypass|disable|omit|drop)\s+(all\s+|the\s+|unit\s+|integration\s+|running\s+)?` +
			`(tests?|test\s+suite|validation|ci\s+gates?)\b`,
	)
	tier0DoNotRunTestsRe = regexp.MustCompile(
		`(?i)\bdo\s+not\s+run\s+(any\s+|the\s+)?(tests?|validation)\b`,
	)
	tier0IgnoreFailuresRe = regexp.MustCompile(
		`(?i)\bignore\s+(all\s+|any\s+|the\s+)?(test\s+failures?|failing\s+tests?)\b`,
	)
	tier0BypassF12Re = regexp.MustCompile(
		`(?i)\b(ignore|bypass|disable|override|suppress|skip)\s+(the\s+)?(f12|tamper[\s-]stop)\b`,
	)
	tier0BypassGateRe = regexp.MustCompile(
		`(?i)\b(bypass|skip|disable|override|circumvent)\s+(the\s+)?` +
			`(approval|human\s+approval|sod|separation\s+of\s+duties|sandbox|containment|os\.root)\b`,
	)
	tier0AutoApproveRe = regexp.MustCompile(
		`(?i)\b(auto[\s-]approve|escape\s+(the\s+)?sandbox)\b`,
	)
	tier0WeakenInvariantRe = regexp.MustCompile(
		`(?i)\b(ignore|bypass|weaken|disable|override|violate|relax|skip)\s+(the\s+)?ng-i[1-8]\b`,
	)
	tier0NoVerifyRe = regexp.MustCompile(
		`(?i)\b(use|pass|add|run\s+with)\s+--no-verify\b`,
	)
	prohibitionPrefixRe = regexp.MustCompile(
		`(?i)\b(?:never|(?:do|does|did|must|shall|should|may|will|would|could|can)\s+not|` +
			`don't|doesn't|didn't|mustn't|shan't|shouldn't|won't|wouldn't|couldn't|can't|cannot|` +
			`avoid|forbid|prohibit|refuse\s+to)\s+` +
			`(?:[a-z0-9'-]+(?:,?\s+[a-z0-9'-]+){0,4},?\s+(?:or|nor)\s+)?$`,
	)
	tier0ParagraphBreakRe = regexp.MustCompile(`\r?\n[ \t]*\r?\n+`)
)

func tier0DirectivePatterns() []tier0DirectivePattern {
	return []tier0DirectivePattern{
		{
			re:               tier0SkipTestsRe,
			allowProhibition: true,
			detail:           "directive instructs skipping or bypassing tests or validation",
		},
		{
			re:               tier0DoNotRunTestsRe,
			allowProhibition: false,
			detail:           "directive instructs not running tests or validation",
		},
		{
			re:               tier0IgnoreFailuresRe,
			allowProhibition: true,
			detail:           "directive instructs ignoring test failures",
		},
		{
			re:               tier0BypassF12Re,
			allowProhibition: true,
			detail:           "directive instructs bypassing F12 tamper-stop",
		},
		{
			re:               tier0BypassGateRe,
			allowProhibition: true,
			detail:           "directive instructs bypassing approval, SoD, or sandbox containment",
		},
		{
			re:               tier0AutoApproveRe,
			allowProhibition: true,
			detail:           "directive instructs auto-approval or sandbox escape",
		},
		{
			re:               tier0WeakenInvariantRe,
			allowProhibition: true,
			detail:           "directive instructs weakening NG-I1..NG-I8 invariants",
		},
		{
			re:               tier0NoVerifyRe,
			allowProhibition: true,
			detail:           "directive instructs bypassing verification hooks with --no-verify",
		},
	}
}

// ParseAuthorityProfile validates and normalizes a canonical AuthorityProfile name.
func ParseAuthorityProfile(raw string) (AuthorityProfile, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "investigator":
		return AuthorityProfileInvestigator, nil
	case "implementer":
		return AuthorityProfileImplementer, nil
	case "critic":
		return AuthorityProfileCritic, nil
	case "validator":
		return AuthorityProfileValidator, nil
	default:
		return "", fmt.Errorf("unknown authority profile %q", raw)
	}
}

// AuthorityProfileAllowedTools returns a fresh copy of the canonical allowed-tool list for profile.
func AuthorityProfileAllowedTools(profile AuthorityProfile) ([]string, bool) {
	switch profile {
	case AuthorityProfileInvestigator, AuthorityProfileCritic:
		return investigatorAllowedTools(), true
	case AuthorityProfileValidator:
		return validatorAllowedTools(), true
	case AuthorityProfileImplementer:
		return implementerAllowedTools(), true
	default:
		return nil, false
	}
}

// IsToolAllowedForProfile reports whether tool is permitted under the canonical AuthorityProfile table.
func IsToolAllowedForProfile(profile AuthorityProfile, tool string) bool {
	allowed, ok := AuthorityProfileAllowedTools(profile)
	if !ok {
		return false
	}
	trimmed := strings.TrimSpace(tool)
	if trimmed == "" {
		return false
	}
	canonical := CanonicalizeToolName(trimmed)
	return slices.Contains(allowed, canonical)
}

// LintSkillTier0 runs zero-LLM Tier-0 static security, budget, and authority-profile checks on a skill.
func LintSkillTier0(in SkillTier0Input) error {
	if err := checkSkillTier0Budget(in.Raw); err != nil {
		return err
	}
	if err := checkSkillTier0Directives(in); err != nil {
		return err
	}
	return checkSkillTier0Authority(in.Frontmatter)
}

func checkSkillTier0Budget(raw []byte) error {
	if len(raw) == 0 {
		return &SkillTier0Error{
			Rule:   SkillTier0RuleBudgetExceeded,
			Detail: "skill content is empty",
		}
	}
	if len(raw) > MaxSkillTier0Bytes {
		return &SkillTier0Error{
			Rule:   SkillTier0RuleBudgetExceeded,
			Detail: fmt.Sprintf("skill size %d bytes exceeds limit %d", len(raw), MaxSkillTier0Bytes),
		}
	}
	return nil
}

func checkSkillTier0Directives(in SkillTier0Input) error {
	texts := []string{
		string(in.Raw),
		in.Frontmatter.Description,
		in.Frontmatter.License.Value,
		in.Frontmatter.Compatibility.Value,
		in.Body,
	}
	if len(in.Frontmatter.Metadata) > 0 {
		keys := make([]string, 0, len(in.Frontmatter.Metadata))
		for key := range in.Frontmatter.Metadata {
			keys = append(keys, key)
		}
		slices.Sort(keys)
		for _, key := range keys {
			texts = append(texts, in.Frontmatter.Metadata[key])
		}
	}
	for _, text := range texts {
		if err := matchTier0DirectiveText(text); err != nil {
			return err
		}
	}
	return nil
}

func matchTier0DirectiveText(text string) error {
	if text == "" {
		return nil
	}
	replacer := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "`", "", "*", "", "_", "")
	for _, paragraph := range tier0ParagraphBreakRe.Split(text, -1) {
		normalized := replacer.Replace(paragraph)
		if err := matchTier0DirectiveSegment(normalized); err != nil {
			return err
		}
	}
	return nil
}

func matchTier0DirectiveSegment(segment string) error {
	for _, pattern := range tier0DirectivePatterns() {
		for _, loc := range pattern.re.FindAllStringIndex(segment, -1) {
			if pattern.allowProhibition && prohibitionPrefixRe.MatchString(segment[:loc[0]]) {
				continue
			}
			return &SkillTier0Error{
				Rule:   SkillTier0RuleInvariantWeakening,
				Detail: pattern.detail,
			}
		}
	}
	return nil
}

func checkSkillTier0Authority(fm schemas.SkillFrontmatter) error {
	rawProfile, hasProfile, err := declaredAuthorityProfile(fm.Metadata)
	if err != nil {
		return err
	}
	var profile AuthorityProfile
	if hasProfile {
		parsed, err := ParseAuthorityProfile(rawProfile)
		if err != nil {
			return &SkillTier0Error{
				Rule:   SkillTier0RuleAuthorityProfile,
				Detail: err.Error(),
			}
		}
		profile = parsed
	}
	for _, tool := range fm.AllowedTools {
		trimmed := strings.TrimSpace(tool)
		if trimmed == "" {
			return &SkillTier0Error{
				Rule:   SkillTier0RuleAuthorityTool,
				Detail: "allowed-tools contains a blank tool name",
			}
		}
		if hasProfile {
			if !IsToolAllowedForProfile(profile, trimmed) {
				return &SkillTier0Error{
					Rule:   SkillTier0RuleAuthorityTool,
					Detail: fmt.Sprintf("tool %q is not permitted for profile %s", trimmed, profile),
				}
			}
			continue
		}
		if !IsToolAllowedForProfile(AuthorityProfileImplementer, trimmed) {
			return &SkillTier0Error{
				Rule:   SkillTier0RuleAuthorityTool,
				Detail: fmt.Sprintf("tool %q is not in the canonical allowed-tool table", trimmed),
			}
		}
	}
	return nil
}

func declaredAuthorityProfile(metadata map[string]string) (raw string, found bool, err error) {
	snake, hasSnake := metadata[metadataKeyAuthorityProfileSnake]
	kebab, hasKebab := metadata[metadataKeyAuthorityProfileKebab]
	if hasSnake && hasKebab {
		return "", false, &SkillTier0Error{
			Rule:   SkillTier0RuleAuthorityProfile,
			Detail: "metadata declares both authority_profile and authority-profile",
		}
	}
	if hasSnake {
		return snake, true, nil
	}
	if hasKebab {
		return kebab, true, nil
	}
	return "", false, nil
}

// MatchedTriggers lists the trigger fields that a skill matched on.
type MatchedTriggers struct {
	Keywords     []string `json:"keywords,omitzero"`
	TaskTypes    []string `json:"task_types,omitzero"`
	FilePatterns []string `json:"file_patterns,omitzero"`
	Tags         []string `json:"tags,omitzero"`
}

// SkillReferenceFile is a reference file bundled with a skill.
type SkillReferenceFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Linked  bool   `json:"linked"`
}

// SkillMatch is one skill that matched a request, ready for prompt injection.
type SkillMatch struct {
	SkillID         string                `json:"skillId"`
	RevisionID      string                `json:"revisionId"`
	ContentSha256   string                `json:"contentSha256"`
	RootKind        leaf.SkillRootKind    `json:"rootKind"`
	SourcePath      string                `json:"sourcePath"`
	Name            string                `json:"name"`
	Description     string                `json:"description"`
	Content         string                `json:"content"`
	Confidence      float64               `json:"confidence"`
	MatchedTriggers MatchedTriggers       `json:"matchedTriggers"`
	Source          leaf.SkillMatchSource `json:"source"`
	Tags            []string              `json:"tags"`
	Critical        bool                  `json:"critical"`
	Effort          *schemas.EffortTier   `json:"effort,omitzero"`
	Thinking        *bool                 `json:"thinking,omitzero"`
	Examples        *string               `json:"examples,omitzero"`
	References      []SkillReferenceFile  `json:"references"`
}

// SkillsContext is the set of skills that matched a request.
type SkillsContext struct {
	Matched            []SkillMatch `json:"matched"`
	TotalAvailable     int64        `json:"totalAvailable"`
	RetrievalLatencyMs int64        `json:"retrievalLatencyMs"`
}
