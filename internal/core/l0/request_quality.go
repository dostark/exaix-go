package l0

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// GateOutcome is the intake decision of the request quality gate.
type GateOutcome string

// GateOutcome values are the four intake decisions.
const (
	GateProceed GateOutcome = "proceed"
	GateEnrich  GateOutcome = "enrich"
	GateClarify GateOutcome = "clarify"
	GateBlock   GateOutcome = "block"
)

// ErrGateModeUnsupported reports an enabled gate whose mode is not heuristic, llm or hybrid.
var ErrGateModeUnsupported = errors.New("quality gate mode unsupported")

// ClarificationQuestion is one question that a held request asks the operator.
type ClarificationQuestion struct {
	ID       string                              `json:"id"`
	Text     string                              `json:"text"`
	Severity schemas.RequestQualityIssueSeverity `json:"severity"`
}

const (
	// A request scores excellent from excellentQualityScore up, whatever the thresholds.
	excellentQualityScore = 85
	maxQualityScore       = 100
	minStructuredItems    = 2

	// MaxClarificationQuestions is the most questions that one held revision asks.
	MaxClarificationQuestions = 5
	// MaxClarificationQuestionBytes bounds the text of one question after control characters are replaced.
	MaxClarificationQuestionBytes = 512
	clarificationFallbackQuestion = "Describe the change you expect, the files or components it touches, " +
		"and how to check the result."
	clarificationQuestionPrefix = "q"

	emptyBodyDescription = "Request body is empty"
	emptyBodySuggestion  = "Provide a description of what you want to achieve"
	shortBodyDescription = "Request body is too short (%d characters)"
	shortBodySuggestion  = "Provide a more detailed description with specific requirements"
	noVerbsDescription   = "Request does not contain action verbs indicating what to do"
	noVerbsSuggestion    = "Use action verbs like 'implement', 'fix', 'add', 'create', 'update' " +
		"to specify what should be done"
	onlyQuestionsDesc     = "Request contains only questions with no directives"
	onlyQuestionsSugg     = "Rephrase as instructions rather than questions"
	noSpecificsDesc       = "Request lacks specific file names, component names, or technical terms"
	noSpecificsSuggestion = "Reference specific files, components, APIs, or technologies involved"
)

var (
	qualityFileReference = regexp.MustCompile(`(?:` + strings.Join(leaf.QgFileRefPatterns(), `)|(?:`) + `)`)
	// A bare file name such as README.md or go.mod is a file reference too (D-275-17). The name has at least two
	// characters, so abbreviations such as e.g. and i.e. do not match.
	qualityBareFileName = regexp.MustCompile(
		`(?:^|[^A-Za-z0-9_./-])[A-Za-z0-9][A-Za-z0-9_-]+\.[a-z]{1,4}(?:$|[^A-Za-z0-9_-])`)
	qualityTechSpecifics = regexp.MustCompile(leaf.QgTechSpecificsPattern)
	qualityBulletItem    = regexp.MustCompile(
		jsLineStart + `[` + jsSpaceClass + `]*[-*\x{2022}][` + jsSpaceClass + `]+` + jsDotClass + `+`)
	qualityNumberedItem = regexp.MustCompile(
		jsLineStart + `[` + jsSpaceClass + `]*\d+[.)][` + jsSpaceClass + `]+` + jsDotClass + `+`)
	qualityContextHeading = regexp.MustCompile(
		jsLineStart + `#+[` + jsSpaceClass + `]+(?:context|background|overview|description)`)
	qualityContextLabel = regexp.MustCompile(jsLineStart + `(?:context|background)[` + jsSpaceClass + `]*:`)
)

// AssessHeuristic scores a request body with the kept heuristic. The level and the recommendation use the
// configured thresholds. The caller stamps the metadata time and duration.
func AssessHeuristic(body string, thresholds schemas.QualityGateThresholds) schemas.RequestQualityAssessment {
	trimmed := jsTrim(body)
	var score int
	var issues []schemas.RequestQualityIssue
	if trimmed == "" {
		issues = []schemas.RequestQualityIssue{{
			Type: schemas.RequestQualityIssueVague, Description: emptyBodyDescription,
			Severity: schemas.RequestQualitySeverityBlocker, Suggestion: emptyBodySuggestion,
		}}
	} else {
		score, issues = heuristicScan(trimmed)
		score = min(max(score, 0), maxQualityScore)
	}
	return schemas.RequestQualityAssessment{
		Score:          score,
		Level:          qualityLevel(score, thresholds),
		Issues:         issues,
		Recommendation: qualityRecommendation(score, thresholds),
		Metadata:       schemas.RequestQualityMetadata{Mode: leaf.QualityGateHeuristic},
	}
}

func heuristicScan(text string) (int, []schemas.RequestQualityIssue) {
	score := leaf.QgHeuristicScoreBaseline
	var issues []schemas.RequestQualityIssue
	penalize := func(penalty int, issue schemas.RequestQualityIssue) {
		score -= penalty
		issues = append(issues, issue)
	}
	if length := utf8.RuneCountInString(text); length < leaf.QgShortBodyMaxChars {
		penalize(leaf.QgShortBodyPenalty, schemas.RequestQualityIssue{
			Type: schemas.RequestQualityIssueVague, Description: fmt.Sprintf(shortBodyDescription, length),
			Severity: schemas.RequestQualitySeverityMajor, Suggestion: shortBodySuggestion,
		})
	}
	lower := jsLowerCase(text)
	if !containsAny(lower, leaf.QgActionVerbs()) {
		penalize(leaf.QgNoActionVerbsPenalty, schemas.RequestQualityIssue{
			Type: schemas.RequestQualityIssueMissingContext, Description: noVerbsDescription,
			Severity: schemas.RequestQualitySeverityMajor, Suggestion: noVerbsSuggestion,
		})
	}
	if onlyQuestions(text) {
		penalize(leaf.QgQuestionsOnlyPenalty, schemas.RequestQualityIssue{
			Type: schemas.RequestQualityIssueAmbiguous, Description: onlyQuestionsDesc,
			Severity: schemas.RequestQualitySeverityMajor, Suggestion: onlyQuestionsSugg,
		})
	}
	folded := jsIgnoreCaseASCII(text)
	fileReference := hasFileReference(text)
	technical := qualityTechSpecifics.MatchString(folded)
	if !fileReference && !technical {
		penalize(leaf.QgNoSpecificNounsPenalty, schemas.RequestQualityIssue{
			Type: schemas.RequestQualityIssueMissingContext, Description: noSpecificsDesc,
			Severity: schemas.RequestQualitySeverityMinor, Suggestion: noSpecificsSuggestion,
		})
	}
	score += bonusIf(fileReference, leaf.QgFileReferenceBonus)
	score += bonusIf(containsAny(lower, leaf.QgAcceptanceCriteriaKeywords()), leaf.QgAcceptanceCriteriaBonus)
	score += bonusIf(structuredRequirements(text), leaf.QgStructuredRequirementsBonus)
	score += bonusIf(technical, leaf.QgTechnicalSpecificsBonus)
	score += bonusIf(qualityContextHeading.MatchString(folded) || qualityContextLabel.MatchString(folded),
		leaf.QgContextSectionBonus)
	return score, issues
}

func bonusIf(present bool, bonus int) int {
	if present {
		return bonus
	}
	return 0
}

func containsAny(text string, words []string) bool {
	return slices.ContainsFunc(words, func(word string) bool { return strings.Contains(text, word) })
}

func hasFileReference(text string) bool {
	return qualityFileReference.MatchString(text) || qualityBareFileName.MatchString(text)
}

// onlyQuestions reports whether every non-empty sentence, split at "." and "!", contains a question mark.
func onlyQuestions(text string) bool {
	sentences := 0
	for _, piece := range strings.FieldsFunc(text, func(r rune) bool { return r == '.' || r == '!' }) {
		sentence := jsTrim(piece)
		if sentence == "" {
			continue
		}
		if !strings.Contains(sentence, "?") {
			return false
		}
		sentences++
	}
	return sentences > 0
}

func structuredRequirements(text string) bool {
	return len(qualityBulletItem.FindAllStringIndex(text, minStructuredItems)) >= minStructuredItems ||
		len(qualityNumberedItem.FindAllStringIndex(text, minStructuredItems)) >= minStructuredItems
}

func qualityLevel(score int, t schemas.QualityGateThresholds) schemas.RequestQualityLevel {
	switch {
	case score >= excellentQualityScore:
		return schemas.RequestQualityLevelExcellent
	case score >= t.Proceed:
		return schemas.RequestQualityLevelGood
	case score >= t.Enrichment:
		return schemas.RequestQualityLevelAcceptable
	case score >= t.Minimum:
		return schemas.RequestQualityLevelPoor
	default:
		return schemas.RequestQualityLevelUnactionable
	}
}

func qualityRecommendation(score int, t schemas.QualityGateThresholds) schemas.RequestQualityRecommendation {
	switch {
	case score >= t.Proceed:
		return schemas.RequestQualityRecommendationProceed
	case score >= t.Enrichment:
		return schemas.RequestQualityRecommendationAutoEnrich
	case score >= t.Minimum:
		return schemas.RequestQualityRecommendationNeedsClarification
	default:
		return schemas.RequestQualityRecommendationReject
	}
}

// GateDecision decides the intake outcome of an assessment. A disabled gate proceeds. With block_unactionable a
// blocker issue blocks. Otherwise the configured thresholds decide in this order, so unordered thresholds stay
// defined: at or above proceed proceeds; at or above enrichment enriches with auto_enrich and proceeds without it; at
// or above minimum clarifies; below minimum blocks with block_unactionable and clarifies without it.
func GateDecision(a schemas.RequestQualityAssessment, cfg schemas.QualityGateConfig) (GateOutcome, error) {
	if !cfg.Enabled {
		return GateProceed, nil
	}
	if _, err := leaf.ParseQualityGateMode(string(cfg.Mode)); err != nil {
		return "", ErrGateModeUnsupported
	}
	blocker := slices.ContainsFunc(a.Issues, func(issue schemas.RequestQualityIssue) bool {
		return issue.Severity == schemas.RequestQualitySeverityBlocker
	})
	t := cfg.Thresholds
	switch {
	case cfg.BlockUnactionable && blocker:
		return GateBlock, nil
	case a.Score >= t.Proceed:
		return GateProceed, nil
	case a.Score >= t.Enrichment && cfg.AutoEnrich:
		return GateEnrich, nil
	case a.Score >= t.Enrichment:
		return GateProceed, nil
	case a.Score >= t.Minimum || !cfg.BlockUnactionable:
		return GateClarify, nil
	default:
		return GateBlock, nil
	}
}

func severityRank(severity schemas.RequestQualityIssueSeverity) int {
	return slices.Index([]schemas.RequestQualityIssueSeverity{
		schemas.RequestQualitySeverityBlocker, schemas.RequestQualitySeverityMajor, schemas.RequestQualitySeverityMinor,
	}, severity)
}

// ClarificationQuestions builds the one to five questions of a held revision from the assessment issues: blocker,
// then major, then minor, then issue order. The text is the issue suggestion, or its description when the suggestion
// is empty, with every control character replaced by U+FFFD and then cut at MaxClarificationQuestionBytes on a rune
// boundary. An issue whose text is empty after trimming gives no question. When no issue gives one, the round asks
// the fallback question. IDs are q<round>-<n>.
func ClarificationQuestions(a schemas.RequestQualityAssessment, round int) []ClarificationQuestion {
	issues := slices.Clone(a.Issues)
	slices.SortStableFunc(issues, func(left, right schemas.RequestQualityIssue) int {
		return severityRank(left.Severity) - severityRank(right.Severity)
	})
	var questions []ClarificationQuestion
	for _, issue := range issues {
		if len(questions) == MaxClarificationQuestions {
			break
		}
		text := issue.Suggestion
		if strings.TrimSpace(text) == "" {
			text = issue.Description
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		questions = append(questions, ClarificationQuestion{
			ID: clarificationQuestionID(round, len(questions)+1), Text: boundedQuestionText(text),
			Severity: issue.Severity,
		})
	}
	if len(questions) == 0 {
		questions = append(questions, ClarificationQuestion{
			ID: clarificationQuestionID(round, 1), Text: clarificationFallbackQuestion,
			Severity: schemas.RequestQualitySeverityMajor,
		})
	}
	return questions
}

func clarificationQuestionID(round, index int) string {
	return clarificationQuestionPrefix + strconv.Itoa(round) + "-" + strconv.Itoa(index)
}

// boundedQuestionText replaces invalid bytes, control characters and bidirectional controls with U+FFFD,
// then cuts on a rune boundary. A bidirectional control could reorder the question on the operator's terminal.
func boundedQuestionText(text string) string {
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return utf8.RuneError
		}
		return r
	}, strings.ToValidUTF8(text, string(utf8.RuneError)))
	if len(text) <= MaxClarificationQuestionBytes {
		return text
	}
	cut := MaxClarificationQuestionBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
