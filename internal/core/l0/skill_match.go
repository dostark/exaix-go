package l0

import (
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	defaultSkillKeywordMinLength  = 3
	defaultSkillFallbackMinWord   = 4
	defaultSkillFallbackMaxWords  = 32
	defaultSkillMaxPerRequest     = 5
	defaultSkillKeywordSaturation = 2
	skillKeywordMaxScore          = 1.0
	skillTaskTypeMaxScore         = 0.8
	skillFilePatternMaxScore      = 0.5
	skillTagMaxScore              = 0.3
	skillBodyTextWeight           = 0.5
	skillStopWordFrom             = "from"
	skillStopWordOther            = "other"
)

//nolint:gochecknoglobals // Fixed kept stop-word vocabulary.
var skillStopWords = map[string]struct{}{
	"the": {}, "a": {}, "an": {}, "and": {}, "or": {}, "but": {}, "in": {}, "on": {}, "at": {},
	"to": {}, "for": {}, "of": {}, "with": {}, "by": {}, skillStopWordFrom: {}, "is": {}, "are": {}, "was": {},
	"were": {}, "be": {}, "been": {}, "being": {}, "have": {}, "has": {}, "had": {}, "do": {},
	"does": {}, "did": {}, "will": {}, "would": {}, "could": {}, "should": {}, "may": {}, "might": {},
	"must": {}, "shall": {}, "can": {}, "need": {}, "this": {}, "that": {}, "these": {}, "those": {},
	"it": {}, "its": {}, "i": {}, "you": {}, "he": {}, "she": {}, "we": {}, "they": {}, "me": {},
	"him": {}, "her": {}, "us": {}, "them": {}, "my": {}, "your": {}, "his": {}, "our": {},
	"their": {}, "what": {}, "which": {}, "who": {}, "whom": {}, "whose": {}, "when": {}, "where": {},
	"why": {}, "how": {}, "all": {}, "each": {}, "every": {}, "both": {}, "few": {}, "more": {},
	"most": {}, skillStopWordOther: {}, "some": {}, "such": {}, "no": {}, "not": {}, "only": {}, "same": {},
	"so": {}, "than": {}, "too": {}, "very": {}, "just": {}, "also": {}, "now": {}, "here": {},
	"there": {}, "if": {}, "then": {}, "else": {}, "as": {}, "please": {}, "help": {}, "want": {},
	"like": {}, "make": {}, "get": {},
}

//nolint:gochecknoglobals // Fixed kept fallback stop-word vocabulary.
var skillFallbackStopWords = map[string]struct{}{
	"about": {}, "after": {}, "also": {}, "and": {}, "are": {}, "before": {}, "for": {},
	skillStopWordFrom: {}, "into": {}, "more": {}, "that": {}, "the": {}, "their": {}, "then": {},
	"these": {}, "this": {}, "through": {}, "using": {}, "when": {}, "where": {}, "which": {},
	"with": {}, "your": {},
}

// SkillMatchRequest carries the request facts that trigger matching scores.
type SkillMatchRequest struct {
	Text      string
	Tags      []string
	TaskType  string
	FilePaths []string
}

// SkillMatchResult carries the matched skills and the fields of the skills.match_completed row.
type SkillMatchResult struct {
	Matched              []SkillMatch
	TotalAvailable       int
	MaxPerRequest        int
	BudgetTruncated      bool
	TriggersSourceByName map[string]string
}

// SkillTriggerEntry is one active skill of the matcher catalog.
type SkillTriggerEntry struct {
	Name     string
	Triggers schemas.SkillTriggers
	Tools    []string
	Source   schemas.SkillTriggersSource
	// Skill is the prompt-ready form used for the context-budget block length and the returned match.
	Skill SkillMatch
}

// ExtractKeywords splits lowercase ASCII words, drops short words and stop words and keeps first order.
func ExtractKeywords(text string, minLength ...int) []string {
	if text == "" {
		return nil
	}
	minimum := defaultSkillKeywordMinLength
	if len(minLength) > 0 {
		minimum = minLength[0]
	}
	words := asciiWords(strings.ToLower(text))
	seen := map[string]struct{}{}
	out := make([]string, 0, len(words))
	for _, word := range words {
		if len(word) < minimum {
			continue
		}
		if _, stop := skillStopWords[word]; stop {
			continue
		}
		if _, duplicate := seen[word]; duplicate {
			continue
		}
		seen[word] = struct{}{}
		out = append(out, word)
	}
	return out
}

// FallbackSkillKeywords derives description triggers for a skill that authored no triggers.
func FallbackSkillKeywords(name, description string, settings schemas.SkillsConfig) []string {
	minWordChars := int(settings.FallbackMinWordChars)
	if minWordChars <= 0 {
		minWordChars = defaultSkillFallbackMinWord
	}
	maxKeywords := int(settings.FallbackMaxKeywords)
	if maxKeywords <= 0 {
		maxKeywords = defaultSkillFallbackMaxWords
	}
	terms := make([]string, 0)
	terms = append(terms, asciiWords(strings.ToLower(norm.NFKC.String(name)))...)
	for _, word := range asciiWords(strings.ToLower(norm.NFKC.String(description))) {
		if len(word) >= minWordChars {
			terms = append(terms, word)
		}
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, min(len(terms), maxKeywords))
	for _, term := range terms {
		if _, stop := skillFallbackStopWords[term]; stop {
			continue
		}
		if _, duplicate := seen[term]; duplicate {
			continue
		}
		seen[term] = struct{}{}
		out = append(out, term)
		if len(out) == maxKeywords {
			break
		}
	}
	return out
}

func asciiWords(text string) []string {
	words := make([]string, 0)
	start := -1
	for index := range len(text) {
		ch := text[index]
		alnum := ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9'
		if alnum && start < 0 {
			start = index
		}
		if !alnum && start >= 0 {
			words = append(words, text[start:index])
			start = -1
		}
	}
	if start >= 0 {
		words = append(words, text[start:])
	}
	return words
}

// MatchSkills scores the catalog with the kept trigger weights and settings.
func MatchSkills(
	catalog []SkillTriggerEntry, req SkillMatchRequest, settings schemas.SkillsConfig,
) SkillMatchResult {
	saturation := settings.KeywordMatchSaturation
	if saturation <= 0 {
		saturation = defaultSkillKeywordSaturation
	}
	maxPerRequest := settings.MaxPerRequest
	if maxPerRequest <= 0 {
		maxPerRequest = defaultSkillMaxPerRequest
	}
	threshold := settings.MatchThreshold
	requestKeywords := ExtractKeywords(req.Text)
	type scoredMatch struct {
		entry      SkillTriggerEntry
		confidence float64
		triggers   MatchedTriggers
	}
	matches := make([]scoredMatch, 0, len(catalog))
	for _, entry := range catalog {
		confidence, matched := scoreSkillTriggers(entry.Triggers, req, requestKeywords, saturation)
		if confidence >= threshold {
			matches = append(matches, scoredMatch{entry: entry, confidence: confidence, triggers: matched})
		}
	}
	slices.SortStableFunc(matches, func(left, right scoredMatch) int {
		switch {
		case left.confidence > right.confidence:
			return -1
		case left.confidence < right.confidence:
			return 1
		default:
			return 0
		}
	})
	totalAvailable := len(matches)
	limited := matches
	if len(limited) > maxPerRequest {
		limited = limited[:maxPerRequest]
	}
	result := SkillMatchResult{
		Matched:              []SkillMatch{},
		TotalAvailable:       totalAvailable,
		MaxPerRequest:        maxPerRequest,
		TriggersSourceByName: map[string]string{},
	}
	remainingBudget := settings.ContextBudgetChars
	for _, scored := range limited {
		skill := skillMatchForEntry(scored.entry, scored.confidence, scored.triggers)
		blockLength := utf8.RuneCountInString(RenderSkillEntry(skill, true))
		if blockLength > remainingBudget {
			result.BudgetTruncated = true
			continue
		}
		remainingBudget -= blockLength
		result.Matched = append(result.Matched, skill)
		result.TriggersSourceByName[scored.entry.Name] = string(scored.entry.Source)
	}
	return result
}

func skillMatchForEntry(entry SkillTriggerEntry, confidence float64, matched MatchedTriggers) SkillMatch {
	skill := entry.Skill
	skill.SkillID = entry.Name
	if skill.Name == "" {
		skill.Name = entry.Name
	}
	if skill.Tags == nil && entry.Triggers.Tags.IsSet() {
		skill.Tags = slices.Clone(entry.Triggers.Tags.Value)
	}
	skill.Confidence = confidence
	skill.MatchedTriggers = matched
	skill.Source = leaf.SkillMatchMatched
	return skill
}

func scoreSkillTriggers(
	triggers schemas.SkillTriggers, req SkillMatchRequest, requestKeywords []string, saturation float64,
) (float64, MatchedTriggers) {
	var total, possible float64
	var matched MatchedTriggers
	keywordScore, keywordMax, keywordMatches := scoreKeywordTriggers(
		triggerField(triggers.Keywords), requestKeywords, saturation)
	total += keywordScore
	possible += keywordMax
	if len(keywordMatches) > 0 {
		matched.Keywords = keywordMatches
	}
	taskScore, taskMax, taskMatches := scoreTaskTypeTriggers(triggerField(triggers.TaskTypes), req.TaskType)
	total += taskScore
	possible += taskMax
	if len(taskMatches) > 0 {
		matched.TaskTypes = taskMatches
	}
	fileScore, fileMax, fileMatches := scoreFilePatternTriggers(
		triggerField(triggers.FilePatterns), req.FilePaths)
	total += fileScore
	possible += fileMax
	if len(fileMatches) > 0 {
		matched.FilePatterns = fileMatches
	}
	tagScore, tagMax, tagMatches := scoreTagTriggers(triggerField(triggers.Tags), req.Tags)
	total += tagScore
	possible += tagMax
	if len(tagMatches) > 0 {
		matched.Tags = tagMatches
	}
	if req.Text != "" && triggers.Keywords.IsSet() {
		bodyScore, bodyMax, _ := scoreKeywordTriggers(
			triggerField(triggers.Keywords), ExtractKeywords(req.Text), saturation)
		total += bodyScore * skillBodyTextWeight
		possible += bodyMax * skillBodyTextWeight
	}
	if possible == 0 {
		return 0, matched
	}
	return total / possible, matched
}

func triggerField(field schemas.Field[[]string]) []string {
	if !field.IsSet() {
		return nil
	}
	return field.Value
}

func scoreKeywordTriggers(
	triggerKeywords, requestKeywords []string, saturation float64,
) (score, maxScore float64, matched []string) {
	if len(triggerKeywords) == 0 {
		return 0, 0, nil
	}
	maxValue := skillKeywordMaxScore
	if len(requestKeywords) == 0 {
		return 0, maxValue, nil
	}
	lowered := make([]string, len(requestKeywords))
	for index, keyword := range requestKeywords {
		lowered[index] = strings.ToLower(keyword)
	}
	matches := make([]string, 0, len(triggerKeywords))
	for _, trigger := range triggerKeywords {
		if slices.Contains(lowered, strings.ToLower(trigger)) {
			matches = append(matches, trigger)
		}
	}
	if len(matches) == 0 {
		return 0, maxValue, nil
	}
	value := math.Min(float64(len(matches))/saturation, 1.0) * maxValue
	return value, maxValue, matches
}

func scoreTaskTypeTriggers(
	triggerTaskTypes []string, requestTaskType string,
) (score, maxScore float64, matched []string) {
	if len(triggerTaskTypes) == 0 {
		return 0, 0, nil
	}
	maxValue := skillTaskTypeMaxScore
	if requestTaskType == "" {
		return 0, maxValue, nil
	}
	if slices.Contains(triggerTaskTypes, strings.ToLower(requestTaskType)) {
		return maxValue, maxValue, []string{requestTaskType}
	}
	return 0, maxValue, nil
}

func scoreFilePatternTriggers(
	triggerPatterns, requestPaths []string,
) (score, maxScore float64, matched []string) {
	if len(triggerPatterns) == 0 {
		return 0, 0, nil
	}
	maxValue := skillFilePatternMaxScore
	if len(requestPaths) == 0 {
		return 0, maxValue, nil
	}
	matches := make([]string, 0, len(triggerPatterns))
	for _, pattern := range triggerPatterns {
		for _, path := range requestPaths {
			if strings.HasPrefix(pattern, "*.") {
				if strings.HasSuffix(path, pattern[1:]) {
					matches = append(matches, pattern)
					break
				}
			} else if path == pattern {
				matches = append(matches, pattern)
				break
			}
		}
	}
	if len(matches) == 0 {
		return 0, maxValue, nil
	}
	return maxValue, maxValue, matches
}

func scoreTagTriggers(triggerTags, requestTags []string) (score, maxScore float64, matched []string) {
	if len(triggerTags) == 0 {
		return 0, 0, nil
	}
	maxValue := skillTagMaxScore
	if len(requestTags) == 0 {
		return 0, maxValue, nil
	}
	matches := make([]string, 0, len(triggerTags))
	for _, tag := range triggerTags {
		if slices.Contains(requestTags, tag) {
			matches = append(matches, tag)
		}
	}
	if len(matches) == 0 {
		return 0, maxValue, nil
	}
	return maxValue, maxValue, matches
}
