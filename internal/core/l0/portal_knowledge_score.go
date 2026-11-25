package l0

import (
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// PortalKnowledgeRequestSignals are the request signals that rank portal knowledge.
type PortalKnowledgeRequestSignals struct {
	TaskType   string
	Tags       []string
	FilePaths  []string
	UserPrompt string
}

type scoringSignals struct {
	paths     []string
	bodyTerms map[string]struct{}
	taskTerms map[string]struct{}
}

type scoreTarget struct {
	fields     []string
	paths      []string
	symbolName string
}

func lastSegment(portalPath string) string {
	return strings.ToLower(portalPath[strings.LastIndex(portalPath, "/")+1:])
}

func (s scoringSignals) matchesExactPath(paths []string) bool {
	return slices.ContainsFunc(paths, func(portalPath string) bool {
		return slices.ContainsFunc(s.paths, func(signal string) bool { return strings.EqualFold(signal, portalPath) })
	})
}

func (s scoringSignals) matchesBasename(paths []string) bool {
	return slices.ContainsFunc(paths, func(portalPath string) bool {
		return slices.ContainsFunc(s.paths, func(signal string) bool {
			return lastSegment(signal) == lastSegment(portalPath)
		})
	})
}

func scoreFields(target scoreTarget, signals scoringSignals) float64 {
	paths := normalizePortalPaths(target.paths)
	score := 0
	if signals.matchesExactPath(paths) {
		score += leaf.PortalKnowledgeScoreExactPath
	} else if signals.matchesBasename(paths) {
		score += leaf.PortalKnowledgeScoreBasename
	}
	if target.symbolName != "" {
		score += matchedTermCount(signals.bodyTerms, []string{target.symbolName}) * leaf.PortalKnowledgeScoreSymbolName
	}
	score += matchedTermCount(signals.taskTerms, target.fields) * leaf.PortalKnowledgeScoreTagOrTask
	score += matchedTermCount(signals.bodyTerms, target.fields) * leaf.PortalKnowledgeScoreBodyTerm
	return float64(score)
}

type candidateEntry struct {
	kind, id, detail, reference string
	score                       float64
}

func (c candidateEntry) entry() (schemas.PortalKnowledgeRelevanceEntry, bool) {
	if c.score <= 0 {
		return schemas.PortalKnowledgeRelevanceEntry{}, false
	}
	label := SanitizePortalKnowledgeText(c.id)
	if label == "" {
		return schemas.PortalKnowledgeRelevanceEntry{}, false
	}
	detail := SanitizePortalKnowledgeText(c.detail)
	if detail == "" {
		detail = "(no description)"
	}
	return schemas.PortalKnowledgeRelevanceEntry{
		Kind: c.kind, ID: c.id, Label: label, Detail: detail, Reference: c.reference, Score: c.score,
	}, true
}

func fieldOrEmpty(field schemas.Field[string]) string {
	if field.IsSet() {
		return field.Value
	}
	return ""
}

func firstOr(paths []string, fallback string) string {
	if len(paths) > 0 {
		return paths[0]
	}
	return fallback
}

func candidatesOf(knowledge schemas.PortalKnowledge, signals scoringSignals) []candidateEntry {
	var out []candidateEntry
	for _, symbol := range knowledge.SymbolMap {
		portalPath, ok := NormalizePortalPath(symbol.File)
		if !ok {
			continue
		}
		doc := fieldOrEmpty(symbol.Doc)
		detail := doc
		if detail == "" {
			detail = symbol.Signature
		}
		target := scoreTarget{
			fields: []string{symbol.Name, symbol.Signature, doc, portalPath}, paths: []string{portalPath},
			symbolName: symbol.Name,
		}
		out = append(out, candidateEntry{"symbol", symbol.Name, detail, portalPath, scoreFields(target, signals)})
	}
	for _, file := range knowledge.KeyFiles {
		portalPath, ok := NormalizePortalPath(file.Path)
		if !ok {
			continue
		}
		target := scoreTarget{fields: []string{portalPath, file.Role, file.Description}, paths: []string{portalPath}}
		out = append(out, candidateEntry{
			"key_file", portalPath, file.Role + ": " + file.Description, portalPath, scoreFields(target, signals),
		})
	}
	for _, layer := range knowledge.Layers {
		paths := normalizePortalPaths(slices.Concat(layer.Paths, layer.KeyFiles))
		target := scoreTarget{fields: slices.Concat([]string{layer.Name, layer.Responsibility}, paths), paths: paths}
		reference := firstOr(paths, "layer:"+SanitizePortalKnowledgeText(layer.Name))
		out = append(out, candidateEntry{
			"layer", layer.Name, layer.Responsibility, reference, scoreFields(target, signals),
		})
	}
	for _, convention := range knowledge.Conventions {
		paths := normalizePortalPaths(convention.Examples)
		target := scoreTarget{
			fields: slices.Concat([]string{convention.Name, convention.Description, convention.Category}, paths),
			paths:  paths,
		}
		reference := firstOr(paths, "convention:"+SanitizePortalKnowledgeText(convention.Name))
		out = append(out, candidateEntry{
			"convention", convention.Name, convention.Description, reference, scoreFields(target, signals),
		})
	}
	return out
}

func compareEntries(a, b schemas.PortalKnowledgeRelevanceEntry) int {
	switch {
	case a.Score != b.Score:
		if a.Score > b.Score {
			return -1
		}
		return 1
	case a.Kind != b.Kind:
		return strings.Compare(a.Kind, b.Kind)
	case a.ID != b.ID:
		return strings.Compare(a.ID, b.ID)
	}
	return strings.Compare(a.Reference, b.Reference)
}

// ScorePortalKnowledge scores every matching item of the portal knowledge. The caller applies its own entry cap.
func ScorePortalKnowledge(
	knowledge schemas.PortalKnowledge, request PortalKnowledgeRequestSignals,
) []schemas.PortalKnowledgeRelevanceEntry {
	taskText := strings.Join(slices.DeleteFunc(
		slices.Concat([]string{request.TaskType}, request.Tags), func(value string) bool { return value == "" },
	), " ")
	signals := scoringSignals{
		paths:     normalizePortalPaths(request.FilePaths),
		bodyTerms: terms(request.UserPrompt),
		taskTerms: terms(taskText),
	}
	if len(signals.paths) == 0 && len(signals.bodyTerms) == 0 && len(signals.taskTerms) == 0 {
		return []schemas.PortalKnowledgeRelevanceEntry{}
	}
	entries := []schemas.PortalKnowledgeRelevanceEntry{}
	for _, candidate := range candidatesOf(knowledge, signals) {
		if entry, ok := candidate.entry(); ok {
			entries = append(entries, entry)
		}
	}
	slices.SortStableFunc(entries, compareEntries)
	seen := map[string]struct{}{}
	unique := entries[:0]
	for _, entry := range entries {
		key := entry.Kind + "\x00" + strings.ToLower(entry.Reference) + "\x00" + entry.ID
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, entry)
	}
	return unique
}
