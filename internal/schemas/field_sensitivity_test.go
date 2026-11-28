package schemas

import (
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

// sensitivity tunes the field-sensitivity check for one decoder. Every entry names an input path and a reason.
type sensitivity struct {
	// Alternatives lists the values that replace a leaf when the generic variants are not valid for it.
	Alternatives map[string][]any
	// Fixed names a leaf that has exactly one valid value.
	Fixed map[string]string
	// Dropped names a leaf that the decoder validates and does not keep.
	Dropped map[string]string
	// Renames maps an input path to the output path that holds its value.
	Renames map[string]string
	// Derived maps an input path to the other output paths that the decoder computes from it.
	Derived map[string][]string
	// Transforms names a leaf whose output holds a different form of the same value.
	Transforms map[string]string
	// PrefixRenames maps a normalized input prefix to the output prefix that holds its members.
	PrefixRenames map[string]string
	// SegmentRenames maps a leaf pattern to the output path that holds its value. Both use * for list indices.
	SegmentRenames map[string]string
}

type sampleLeaf struct {
	path  []string
	value any
}

func collectLeaves(v any, path []string, out *[]sampleLeaf) {
	switch node := v.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(node)) {
			collectLeaves(node[key], append(slices.Clone(path), key), out)
		}
	case []any:
		for i, item := range node {
			collectLeaves(item, append(slices.Clone(path), strconv.Itoa(i)), out)
		}
	case nil:
	default:
		*out = append(*out, sampleLeaf{path: slices.Clone(path), value: node})
	}
}

func cloneJSON(v any) any {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		panic(err)
	}
	return out
}

func setLeaf(root any, path []string, value any) {
	node := root
	for _, segment := range path[:len(path)-1] {
		node = child(node, segment)
	}
	last := path[len(path)-1]
	switch parent := node.(type) {
	case map[string]any:
		parent[last] = value
	case []any:
		index, _ := strconv.Atoi(last)
		parent[index] = value
	}
}

func child(node any, segment string) any {
	switch parent := node.(type) {
	case map[string]any:
		return parent[segment]
	case []any:
		index, _ := strconv.Atoi(segment)
		return parent[index]
	}
	return nil
}

// patternKey names a leaf for the options: list indices become *.
func patternKey(path []string) string {
	parts := make([]string, len(path))
	for i, segment := range path {
		if _, err := strconv.Atoi(segment); err == nil {
			parts[i] = "*"
		} else {
			parts[i] = segment
		}
	}
	return strings.Join(parts, ".")
}

func normalizedInputPath(path []string) string {
	parts := make([]string, len(path))
	for i, segment := range path {
		parts[i] = normalizeName(segment)
	}
	return strings.Join(parts, ".")
}

// genericAlternatives lists values that differ from the authored leaf and keep its type.
func genericAlternatives(value any) []any {
	switch v := value.(type) {
	case bool:
		return []any{!v}
	case float64:
		return []any{v + 1, v - 1, v * 2, v + 7, v / 2}
	case string:
		out := []any{v + "x", "alt-" + v}
		if at, err := time.Parse(time.RFC3339Nano, v); err == nil {
			out = append(out, at.Add(time.Second).UTC().Format(time.RFC3339Nano))
		}
		if v != "" {
			for _, last := range []string{"0", "1", "a", "b"} {
				if v[len(v)-1:] != last {
					out = append(out, v[:len(v)-1]+last)
				}
			}
		}
		return out
	}
	return nil
}

func flattenDecoded(decoded any) map[string]any {
	out := map[string]any{}
	flattenValue(reflect.ValueOf(decoded), "", out)
	flat := make(map[string]any, len(out))
	for path, value := range out {
		flat[strings.TrimPrefix(path, ".")] = value
	}
	return flat
}

func changedOutputs(before, after map[string]any) []string {
	var changed []string
	for path, value := range after {
		if old, ok := before[path]; !ok || old != value {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			changed = append(changed, path)
		}
	}
	slices.Sort(changed)
	return changed
}

// fieldSensitivityViolations changes each leaf of a valid sample to another valid value and decodes it again. The
// decoded field with the same normalized name must take the new value, and no other field may change. The input key
// names are the oracle, so the check holds no expected literal. It returns one line for each violation.
func fieldSensitivityViolations(decode func([]byte) (any, error), sample any, opt sensitivity) []string {
	report := fieldSensitivity(decode, sample, opt)
	return append(report.violations, report.untested...)
}

// sensitivityReport separates the leaves that break the property from the leaves that no valid value could test.
type sensitivityReport struct {
	violations []string
	untested   []string
}

func fieldSensitivity(decode func([]byte) (any, error), sample any, opt sensitivity) sensitivityReport {
	base := cloneJSON(sample)
	baseRaw, _ := json.Marshal(base)
	baseOut, err := decode(baseRaw)
	if err != nil {
		return sensitivityReport{violations: []string{fmt.Sprintf("the sample is not valid: %v", err)}}
	}
	before := flattenDecoded(baseOut)
	var leaves []sampleLeaf
	collectLeaves(base, nil, &leaves)
	var report sensitivityReport
	for _, target := range leaves {
		violations, untested := checkLeaf(decode, base, before, target, opt)
		report.violations = append(report.violations, violations...)
		if untested != "" {
			report.untested = append(report.untested, untested)
		}
	}
	return report
}

func checkLeaf(
	decode func([]byte) (any, error), base any, before map[string]any, target sampleLeaf, opt sensitivity,
) (violations []string, untested string) {
	key := patternKey(target.path)
	if _, ok := opt.Dropped[key]; ok {
		return nil, ""
	}
	candidates := append(slices.Clone(opt.Alternatives[key]), genericAlternatives(target.value)...)
	for _, candidate := range candidates {
		if candidate == target.value {
			continue
		}
		mutated := cloneJSON(base)
		setLeaf(mutated, target.path, candidate)
		raw, _ := json.Marshal(mutated)
		out, err := decode(raw)
		if err != nil {
			continue
		}
		after := flattenDecoded(out)
		return judgeChange(key, target, candidate, changedOutputs(before, after), after, opt), ""
	}
	if _, ok := opt.Fixed[key]; ok {
		return nil, ""
	}
	return nil, key
}

func outputPath(key string, path []string, opt sensitivity) string {
	indices := listIndices(path)
	if renamed, ok := opt.Renames[key]; ok {
		return fillIndices(renamed, indices)
	}
	normalized := normalizedInputPath(path)
	for prefix, replacement := range opt.PrefixRenames {
		if rest, found := strings.CutPrefix(normalized, prefix+"."); found {
			return replacement + "." + rest
		}
	}
	for pattern, replacement := range opt.SegmentRenames {
		if renamed, ok := renameSegment(path, pattern, replacement); ok {
			return renamed
		}
	}
	return normalized
}

// renameSegment inserts a segment after the one that the pattern names, for example criteria.*.description.
func renameSegment(path []string, pattern, replacement string) (string, bool) {
	if patternKey(path) != pattern {
		return "", false
	}
	return fillIndices(replacement, listIndices(path)), true
}

func listIndices(path []string) []string {
	var indices []string
	for _, segment := range path {
		if _, err := strconv.Atoi(segment); err == nil {
			indices = append(indices, segment)
		}
	}
	return indices
}

// fillIndices replaces each * of a template with the next list index of the leaf and normalizes the names.
func fillIndices(template string, indices []string) string {
	parts := strings.Split(template, ".")
	next := 0
	for i, part := range parts {
		switch {
		case part == "*" && next < len(indices):
			parts[i] = indices[next]
			next++
		case part != "*":
			parts[i] = normalizeName(part)
		}
	}
	return strings.Join(parts, ".")
}

func judgeChange(
	key string, target sampleLeaf, candidate any, changed []string, after map[string]any, opt sensitivity,
) []string {
	want := outputPath(key, target.path, opt)
	allowed := append([]string{want}, opt.Derived[key]...)
	var violations []string
	if !slices.Contains(changed, want) {
		violations = append(violations,
			fmt.Sprintf("%s: the decoded field %s did not change (changed: %v)", key, want, changed))
	} else if _, skip := opt.Transforms[key]; !skip && after[want] != candidate {
		violations = append(violations,
			fmt.Sprintf("%s: the decoded field %s holds %v, want %v", key, want, after[want], candidate))
	}
	for _, path := range changed {
		if !slices.Contains(allowed, path) {
			violations = append(violations, fmt.Sprintf("%s: the unrelated field %s also changed", key, path))
		}
	}
	return violations
}

type faithfulRecord struct {
	Name   string
	Count  int
	Active bool
	Inner  struct{ Label string }
}

// decodeRecord is a small decoder with one defect that a test chooses.
func decodeRecord(defect string) func([]byte) (any, error) {
	return func(raw []byte) (any, error) {
		var doc struct {
			Name   string `json:"name"`
			Count  int    `json:"count"`
			Active bool   `json:"active"`
			Inner  struct {
				Label string `json:"label"`
			} `json:"inner"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, err
		}
		out := faithfulRecord{Name: doc.Name, Count: doc.Count, Active: doc.Active}
		out.Inner.Label = doc.Inner.Label
		switch defect {
		case "drops a field":
			out.Count = 0
		case "swaps two fields":
			out.Name, out.Inner.Label = doc.Inner.Label, doc.Name
		case "copies a field into another":
			out.Count = len(doc.Name)
		case "rewrites a value":
			out.Name = strings.ToUpper(doc.Name)
		}
		return out, nil
	}
}

// TestFieldSensitivityDetectsDecoderDefects shows that the harness fails for each kind of decoder defect and passes
// for a decoder without one.
func TestFieldSensitivityDetectsDecoderDefects(t *testing.T) {
	t.Parallel()

	sample := map[string]any{
		"name": "alpha", "count": float64(3), "active": true, "inner": map[string]any{"label": "beta"},
	}
	if violations := fieldSensitivityViolations(decodeRecord(""), sample, sensitivity{}); len(violations) > 0 {
		t.Fatalf("a faithful decoder was reported: %v", violations)
	}
	defects := []string{"drops a field", "swaps two fields", "copies a field into another", "rewrites a value"}
	for _, defect := range defects {
		t.Run(defect, func(t *testing.T) {
			t.Parallel()
			violations := fieldSensitivityViolations(decodeRecord(defect), sample, sensitivity{})
			if len(violations) == 0 {
				t.Errorf("a decoder that %s was not reported", defect)
			}
		})
	}
	t.Run("a field derived from another field must be listed", func(t *testing.T) {
		t.Parallel()
		opt := sensitivity{
			Derived:    map[string][]string{"name": {"count"}},
			Transforms: map[string]string{"name": "upper case"},
		}
		decode := decodeRecord("")
		combined := func(raw []byte) (any, error) {
			out, err := decode(raw)
			if record, ok := out.(faithfulRecord); ok {
				record.Count = len(record.Name)
				return record, err
			}
			return out, err
		}
		if violations := fieldSensitivityViolations(combined, sample, opt); len(violations) != 1 ||
			!strings.Contains(violations[0], "count") {
			t.Errorf("only the count leaf should be reported, got %v", violations)
		}
	})
}

// texts lists typed enum members as candidate values.
func texts[T ~string](members ...T) []any {
	out := make([]any, len(members))
	for i, member := range members {
		out[i] = string(member)
	}
	return out
}

// adaptDecoder turns a typed decoder with the published default limits into the form that the harness takes.
func adaptDecoder[T any](decode func([]byte, Limits) (T, error)) func([]byte) (any, error) {
	return func(raw []byte) (any, error) {
		return decode(raw, DefaultLimits())
	}
}

func mustSample(t *testing.T, doc string) any {
	t.Helper()
	var sample any
	if err := json.Unmarshal([]byte(doc), &sample); err != nil {
		t.Fatalf("sample %s: %v", doc, err)
	}
	return sample
}

type sensitivitySubject struct {
	name   string
	decode func([]byte) (any, error)
	sample string
	opt    sensitivity
}

// TestDecoderFieldSensitivity runs the field-sensitivity check over the Factory decoders. A decoder that drops,
// misroutes or rewrites an authored field fails with the path of the leaf.
func TestDecoderFieldSensitivity(t *testing.T) {
	t.Parallel()

	for _, subject := range factorySubjects() {
		t.Run(subject.name, func(t *testing.T) {
			t.Parallel()
			sample := mustSample(t, subject.sample)
			for _, violation := range fieldSensitivityViolations(subject.decode, sample, subject.opt) {
				t.Error(violation)
			}
		})
	}
}

func withAction(subject sensitivitySubject) sensitivitySubject {
	subject.opt.Alternatives["scope.action"] = allActionKinds()
	return subject
}

func allActionKinds() []any {
	return texts(leaf.ActionKindRead, leaf.ActionKindWrite, leaf.ActionKindExecute, leaf.ActionKindGitWrite,
		leaf.ActionKindDelegate, leaf.ActionKindEgress, leaf.ActionKindIntegrate)
}

func oneVersion() map[string]string {
	return map[string]string{"schema_version": "the format has one version", "version": "the format has one version"}
}

func factorySubjects() []sensitivitySubject {
	checkKinds := texts(leaf.EvidenceCheckExecutable, leaf.EvidenceCheckHoldoutScenario, leaf.EvidenceCheckJudged)
	decisionOutcomes := texts(leaf.DecisionOutcomeApproved, leaf.DecisionOutcomeRejected,
		leaf.DecisionOutcomeAmendmentRequested)
	approverKinds := texts(ApproverKindPerson, ApproverKindPolicy)
	gateFixed := "the scope shape depends on the gate"
	decision := func(name, sample, member string) sensitivitySubject {
		return sensitivitySubject{name: name, decode: adaptDecoder(DecodeDecision), sample: sample, opt: sensitivity{
			Fixed:         map[string]string{"schema_version": "the format has one version", "gate": gateFixed},
			Alternatives:  map[string][]any{"outcome": decisionOutcomes, "approver.kind": approverKinds},
			PrefixRenames: map[string]string{"scope": "scope." + member},
		}}
	}
	subjects := append(eventSubjects(), []sensitivitySubject{
		{
			name: "run", decode: adaptDecoder(DecodeRun), sample: runJSON(""), opt: sensitivity{
				Fixed: oneVersion(),
				Alternatives: map[string][]any{"deliverable": texts(
					leaf.DeliverableCodeChange, leaf.DeliverableSpecification, leaf.DeliverableBrief,
					leaf.DeliverablePlan, leaf.DeliverableInvestigation,
				)},
			},
		},
		{
			name: "acceptance criterion", decode: adaptDecoder(DecodeAcceptanceCriterion),
			sample: criterionJSON("c-1", hiddenText, "visible", ""), opt: sensitivity{
				Fixed: oneVersion(),
				Alternatives: map[string][]any{
					"check_kind": checkKinds,
					"visibility": texts(leaf.CriterionVisibilityVisible, leaf.CriterionVisibilityHidden),
				},
			},
		},
		decision("plan decision", decisionWithHoldouts(`["`+specDigest+`"]`), "plan"),
		withAction(decision("action decision", actionDecisionJSON(), "action")),
		decision("integration decision", integrationDecisionJSON(), "integration"),
		{
			name: "approval grant", decode: adaptDecoder(DecodeApprovalGrant), sample: grantJSON(""),
			opt: sensitivity{Fixed: oneVersion()},
		},
		{
			name: "effect intent", decode: adaptDecoder(DecodeEffectIntent),
			sample: effectJSON(`,"pinned_commit_date":"2026-01-01T00:00:00Z"`), opt: sensitivity{
				Fixed: oneVersion(),
				Alternatives: map[string][]any{"kind": texts(leaf.EffectKindMerge, leaf.EffectKindBranchDelete,
					leaf.EffectKindArtifactWrite, leaf.EffectKindRefUpdate, leaf.EffectKindExternalDispatch)},
			},
		},
		{
			name: "evidence", decode: adaptDecoder(DecodeEvidence),
			sample: evidenceJSON(`,"journal_rows":[4,5],"cost_usd":0.02`), opt: sensitivity{
				Fixed: oneVersion(),
				Alternatives: map[string][]any{
					"check_kind": checkKinds,
					"result":     texts(EvidenceResultPassed, EvidenceResultFailed, EvidenceResultError),
				},
			},
		},
		{name: "escalation", decode: adaptDecoder(DecodeEscalation), sample: escalationJSON(""), opt: sensitivity{
			Fixed: oneVersion(),
			Alternatives: map[string][]any{
				"kind": texts(leaf.EscalationKindAccessDenied, leaf.EscalationKindBudgetExceeded,
					leaf.EscalationKindApprovalRequired, leaf.EscalationKindBlocked),
				"required_decision.gate": texts(
					leaf.DecisionGatePlan, leaf.DecisionGateAction, leaf.DecisionGateIntegration,
				),
			},
		}},
		{name: "security event", decode: adaptDecoder(DecodeSecurityEvent), sample: securityEventDoc, opt: sensitivity{
			Fixed: oneVersion(),
			Alternatives: map[string][]any{"outcome": texts(SecurityOutcomeDenied, SecurityOutcomeApprovalRequired,
				SecurityOutcomeApproved, SecurityOutcomeUnknown)},
		}},
		{
			name: "authority binding record", decode: adaptDecoder(DecodeAuthorityBindingRecord),
			sample: `{"authority_binding_id":"b-1","authority_binding_digest":"` + specDigest + `"}`,
		},
		{name: "policy", decode: adaptDecoder(DecodePolicy), sample: policyDoc, opt: sensitivity{
			Fixed: oneVersion(),
			Alternatives: map[string][]any{
				"default_outcome":   texts(leaf.PolicyOutcomeDeny),
				"rules.*.namespace": texts(leaf.PolicyNamespaceSecurity, leaf.PolicyNamespaceIntegration),
				"rules.*.outcome":   texts(leaf.PolicyOutcomeAllow, leaf.PolicyOutcomeDeny, leaf.PolicyOutcomeAsk),
				"rules.*.action":    allActionKinds(),
			},
		}},
	}...)
	return subjects
}

const policyDoc = `{"schema_version":1,"policy_id":"pol-1","digest":"` + specDigest + `","default_outcome":"ask",` +
	`"rules":[{"namespace":"integration","outcome":"ask","action":"integrate","resource":"main"}],` +
	`"integration":{"required_checks":["test","lint"]}}`

// eventSubjects returns one subject for each Factory event type. The type member selects the shape of the other
// members, so it has one valid value. The state members hold the output field of their event.
func eventSubjects() []sensitivitySubject {
	renames := map[string]string{
		"state": "runstate", "status": "effectstatus", "version": "version",
	}
	events := validEvents()
	subjects := make([]sensitivitySubject, 0, len(events))
	for _, name := range slices.Sorted(maps.Keys(events)) {
		doc := events[name]
		opt := sensitivity{
			Fixed: map[string]string{
				"type": "the type selects the other members", "version": "the format has one version",
			},
			Renames: map[string]string{},
			Alternatives: map[string][]any{
				"state":   texts(leaf.RunStateQueued, leaf.RunStatePlanning, leaf.RunStateExecuting),
				"status":  texts(leaf.EffectStatusSucceeded, leaf.EffectStatusFailed),
				"outcome": texts(leaf.DecisionOutcomeApproved, leaf.DecisionOutcomeRejected),
			},
		}
		maps.Copy(opt.Renames, renames)
		if strings.Contains(name, "grant") {
			opt.Renames["state"] = "grantstate"
			opt.Alternatives["state"] = texts(leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved,
				leaf.ApprovalGrantConsumed, leaf.ApprovalGrantRevoked, leaf.ApprovalGrantExpired)
		}
		subjects = append(subjects, sensitivitySubject{
			name: name, decode: adaptDecoder(DecodeFactoryEvent), sample: doc, opt: opt,
		})
	}
	return subjects
}

type realFileKind struct {
	name    string
	schema  string
	dir     string
	pattern string
	front   bool
	opt     sensitivity
	// supplement holds optional members that no real file authors, so the check can reach them.
	supplement map[string]any
}

func realFileKinds() []realFileKind {
	return []realFileKind{
		{name: "flow", schema: "flow.FlowSchema", dir: "flows", pattern: "*.flow.yaml", opt: flowSensitivity()},
		{
			name: "blueprint", schema: "blueprint.BlueprintFrontmatterSchema", dir: "blueprints",
			pattern: "*.md", front: true,
			opt: blueprintSensitivity(),
		},
		{
			name: "skill frontmatter", schema: "skill_folder.SkillFrontmatterSchema", dir: filepath.Join("skills", "*"),
			pattern: "SKILL.md", front: true,
			supplement: map[string]any{"allowed-tools": []any{string(leaf.ToolReadFile)}},
			opt: sensitivity{Alternatives: map[string][]any{
				"allowed-tools.*": texts(leaf.ToolWriteFile, leaf.ToolListDirectory, leaf.ToolSearchFiles),
			}},
		},
		{
			name: "skill sidecar", schema: "skill_folder.SkillSidecarSchema", dir: filepath.Join("skills", "*"),
			pattern: "exaix.yaml", opt: sidecarSensitivity(),
		},
		{
			name: "plan frontmatter", schema: "plan_schema.PlanFrontmatterSchema", dir: "plans", pattern: "*.md",
			front: true, opt: planSensitivity(),
		},
	}
}

func flowSensitivity() sensitivity {
	criterion := func(member string) string { return "steps.*.evaluate.criteria.*.criterion." + member }
	return sensitivity{
		Alternatives: map[string][]any{
			"steps.*.execution_mode": texts(leaf.FlowStepExecutionDeclared, leaf.FlowStepExecutionDynamic),
			"steps.*.delegateCycle.review.onFail": texts(leaf.FlowGateOnFailRetry, leaf.FlowGateOnFailHalt,
				leaf.FlowGateOnFailContinueWithWarning),
			"steps.*.voting.strategy": texts(leaf.VotingStrategyMajority, leaf.VotingStrategyWeighted,
				leaf.VotingStrategyLLMJudge),
			"steps.*.parallel.mergeMode": texts(ParallelMergeAll, ParallelMergeOrdered, ParallelMergeConcat,
				ParallelMergeManual),
			"steps.*.namespace.writes.*.mode": texts(NamespaceWriteReplace, NamespaceWriteAppend),
		},
		Dropped: map[string]string{"steps.*.tools.*": "the pinned schema strips the legacy tools key"},
		Fixed: map[string]string{
			"steps.*.id":   "other steps and the output name the step by its id",
			"steps.*.type": "the other step members depend on the type",
		},
		SegmentRenames: map[string]string{
			"steps.*.evaluate.criteria.*":             "steps.*.evaluate.criteria.*.text",
			"steps.*.delegateCycle.review.criteria.*": "steps.*.delegateCycle.review.criteria.*.text",
			"steps.*.evaluate.criteria.*.name":        criterion("name"),
			"steps.*.evaluate.criteria.*.description": criterion("description"),
			"steps.*.evaluate.criteria.*.required":    criterion("required"),
			"steps.*.evaluate.criteria.*.weight":      criterion("weight"),
		},
	}
}

func planSensitivity() sensitivity {
	return sensitivity{Alternatives: map[string][]any{"status": texts(leaf.PlanStatusReview, leaf.PlanStatusApproved,
		leaf.PlanStatusActive, leaf.PlanStatusCompleted, leaf.PlanStatusFailed, leaf.PlanStatusRejected)}}
}

func sidecarSensitivity() sensitivity {
	return sensitivity{Alternatives: map[string][]any{"effort": texts(EffortTierLow, EffortTierMedium, EffortTierHigh,
		EffortTierXHigh, EffortTierMax)}}
}

func blueprintSensitivity() sensitivity {
	return sensitivity{
		Transforms:     map[string]string{"model": "an empty model means absent"},
		SegmentRenames: map[string]string{"thinking": "thinking.enabled"},
	}
}

type realSample struct {
	path   string
	sample any
}

func loadRealSamples(t *testing.T, kind realFileKind) []realSample {
	t.Helper()
	var samples []realSample
	for _, path := range globFiles(t, kind.dir, kind.pattern) {
		if filepath.Base(path) == "README.md" {
			continue
		}
		text := readFile(t, path)
		if kind.front {
			text = frontmatterOf(t, path)
		}
		val, err := DecodeYAML([]byte(text), DefaultLimits())
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		samples = append(samples, realSample{path: path, sample: withSupplement(valueToAny(val), kind.supplement)})
	}
	return samples
}

// withSupplement adds the members that the file does not author.
func withSupplement(sample any, supplement map[string]any) any {
	doc, ok := sample.(map[string]any)
	if !ok {
		return sample
	}
	for key, value := range supplement {
		if _, authored := doc[key]; !authored {
			doc[key] = value
		}
	}
	return doc
}

// corpusAlternatives lists, for each leaf pattern, the other values that the real files hold at that position.
// A decoder that restricts a leaf to an enum accepts those values, so no value list is written by hand.
func corpusAlternatives(samples []realSample) map[string][]any {
	seen := map[string][]any{}
	for _, item := range samples {
		var leaves []sampleLeaf
		collectLeaves(item.sample, nil, &leaves)
		for _, target := range leaves {
			key := patternKey(target.path)
			if !slices.Contains(seen[key], target.value) {
				seen[key] = append(seen[key], target.value)
			}
		}
	}
	return seen
}

// withCorpus adds the values that the real files hold at each leaf position to the listed alternatives.
func withCorpus(opt sensitivity, samples []realSample) sensitivity {
	merged := map[string][]any{}
	for key, values := range opt.Alternatives {
		merged[key] = slices.Clone(values)
	}
	for key, values := range corpusAlternatives(samples) {
		merged[key] = append(merged[key], values...)
	}
	opt.Alternatives = merged
	return opt
}

// TestRealFileFieldSensitivity runs the check over every real flow, blueprint, skill and plan file. A leaf that
// no valid value can test must appear, with its reason, in testdata/sensitivity/untested_leaves.json.
func TestRealFileFieldSensitivity(t *testing.T) {
	t.Parallel()

	var baseline map[string]map[string]string
	raw := readFile(t, filepath.Join("testdata", "sensitivity", "untested_leaves.json"))
	if err := json.Unmarshal([]byte(raw), &baseline); err != nil {
		t.Fatal(err)
	}
	for _, kind := range realFileKinds() {
		t.Run(kind.name, func(t *testing.T) {
			t.Parallel()
			violations, untested := checkRealKind(t, kind)
			for _, violation := range violations {
				t.Error(violation)
			}
			reportUntested(t, baseline[kind.name], untested)
		})
	}
}

// reportUntested fails for a leaf that is untested and not listed. A listed leaf that is now tested is reported.
func reportUntested(t *testing.T, listed map[string]string, untested []string) {
	t.Helper()
	for _, leaf := range untested {
		if _, known := listed[leaf]; !known {
			t.Errorf("leaf %s has no valid alternative value and is not in the untested list", leaf)
		}
	}
	for leaf := range listed {
		if !slices.Contains(untested, leaf) {
			t.Logf("leaf %s is now tested: remove it from the untested list", leaf)
		}
	}
}

// checkRealKind runs the check over each file of a kind. It returns the distinct violations and the distinct
// leaf patterns that no valid value could test.
func checkRealKind(t *testing.T, kind realFileKind) (violations, untested []string) {
	t.Helper()
	decode := func(raw []byte) (any, error) { return Decoders()[kind.schema](raw, DefaultLimits()) }
	samples := loadRealSamples(t, kind)
	opt := withCorpus(kind.opt, samples)
	seenViolation := map[string]bool{}
	seenUntested := map[string]bool{}
	for _, item := range samples {
		report := fieldSensitivity(decode, item.sample, opt)
		for _, violation := range report.violations {
			seenViolation[item.path+": "+violation] = true
		}
		for _, leaf := range report.untested {
			seenUntested[leaf] = true
		}
	}
	return slices.Sorted(maps.Keys(seenViolation)), slices.Sorted(maps.Keys(seenUntested))
}
