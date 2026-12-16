package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"

	"github.com/goccy/go-yaml"

	"github.com/dostark/exaix-go/internal/schemas"
)

// MaxScenarioYAMLBytes bounds one scenario YAML file.
const MaxScenarioYAMLBytes = 1 << 20

// MaxWorkspaceConfigKeys bounds the dotted-key overrides of one scenario.
const MaxWorkspaceConfigKeys = 50

// MaxStepTimeoutSec bounds the timeout_sec of one step, one hour.
const MaxStepTimeoutSec = 3600

const maxWorkspaceConfigItems = 100

// Decode error categories. The reference records the same names for its rejected cases.
const (
	CategoryTooLarge               = "too_large"
	CategoryInvalidYAML            = "invalid_yaml"
	CategoryUnknownField           = "unknown_field"
	CategoryMissingField           = "missing_field"
	CategoryInvalidValue           = "invalid_value"
	CategoryUnknownStepType        = "unknown_step_type"
	CategoryUnknownCriterionKind   = "unknown_criterion_kind"
	CategoryDuplicateStepID        = "duplicate_step_id"
	CategoryDuplicatePortalAlias   = "duplicate_portal_alias"
	CategoryExactlWithoutCommand   = "exactl_without_command"
	CategoryPathlessFileCriterion  = "pathless_file_criterion"
	CategoryWorkspaceConfigKey     = "workspace_config_key"
	CategoryWorkspaceConfigLimit   = "workspace_config_limit"
	CategoryMatrixShape            = "matrix_shape"
	CategoryEmbeddedRequestContent = "embedded_request_content"
	CategoryJudgeWithoutRubric     = "judge_without_rubric"
	CategoryStepRule               = "step_rule"
)

// DecodeError reports why a scenario YAML file was rejected.
type DecodeError struct {
	Category string
	Path     string
	Message  string
}

// Error returns the category, the field path and the message.
func (e *DecodeError) Error() string {
	return fmt.Sprintf("scenario %s at %s: %s", e.Category, e.Path, e.Message)
}

func rejectf(category, path, format string, args ...any) error {
	return &DecodeError{Category: category, Path: path, Message: fmt.Sprintf(format, args...)}
}

// PortalMount is one portal that a scenario declares.
type PortalMount struct {
	Alias      string `json:"alias"`
	SourcePath string `json:"source_path"`
	TargetPath string `json:"target_path"`
	GitInit    bool   `json:"git_init"`
}

// MatrixCell is one tool and provider cell of a scenario matrix.
type MatrixCell struct {
	Tool          string `json:"tool"`
	Provider      string `json:"provider"`
	Config        string `json:"config"`
	RequiresBin   string `json:"requires_bin"`
	RequiresKey   string `json:"requires_key"`
	RequiresOptIn string `json:"requires_optin"`
	Harness       string `json:"harness"`
	Ablate        string `json:"ablate"`
}

// MatrixSpec is the matrix block of a scenario.
type MatrixSpec struct {
	Cells       []MatrixCell `json:"cells"`
	FromCatalog []string     `json:"from_catalog"`
}

// Criterion is one input or output criterion. Kind-specific values stay raw until a step evaluates them.
type Criterion struct {
	ID          string          `json:"id"`
	Kind        string          `json:"kind"`
	Message     string          `json:"message"`
	ScoreWeight *float64        `json:"score_weight"`
	Class       string          `json:"class"`
	Path        string          `json:"path"`
	PathPattern string          `json:"path_pattern"`
	TargetFile  string          `json:"target_file"`
	Field       string          `json:"field"`
	Contains    json.RawMessage `json:"contains"`
	NotContains json.RawMessage `json:"not_contains"`
	Equals      json.RawMessage `json:"equals"`
	Matches     []string        `json:"matches"`
	Flags       string          `json:"flags"`
	Query       string          `json:"query"`
	NotEmpty    *bool           `json:"not_empty"`
	Min         *float64        `json:"min"`
	Max         *float64        `json:"max"`
	EventType   string          `json:"event_type"`
	JournalFile string          `json:"journal_file"`
	TraceScope  string          `json:"trace_scope"`
	Preset      string          `json:"preset"`
	Rubric      string          `json:"rubric"`
	Raw         map[string]any  `json:"-"`
}

// ScenarioStep is one step. Unknown step keys are dropped, as in the reference schema.
type ScenarioStep struct {
	ID                string            `json:"id"`
	Type              string            `json:"type"`
	Name              string            `json:"name"`
	Command           string            `json:"command"`
	Args              []string          `json:"args"`
	Env               map[string]string `json:"env"`
	Cells             []string          `json:"cells"`
	TimeoutSec        int               `json:"timeout_sec"`
	FilePattern       string            `json:"file_pattern"`
	Path              string            `json:"path"`
	Content           *string           `json:"content"`
	Append            bool              `json:"append"`
	ActionType        string            `json:"action_type"`
	ActionTypes       []string          `json:"action_types"`
	TraceScoped       bool              `json:"trace_scoped"`
	LatestOnly        bool              `json:"latest_only"`
	Project           map[string]string `json:"project"`
	ContinueOnFailure bool              `json:"continue_on_failure"`
	ExpectFailure     bool              `json:"expect_failure"`
	StepWeight        *float64          `json:"step_weight"`
	StepPassThreshold *float64          `json:"step_pass_threshold"`
	InputCriteria     []Criterion       `json:"-"`
	OutputCriteria    []Criterion       `json:"-"`
	Raw               map[string]any    `json:"-"`
}

// ScenarioFile is one decoded scenario.
type ScenarioFile struct {
	SchemaVersion   string         `json:"schema_version"`
	ID              string         `json:"id"`
	Title           string         `json:"title"`
	Pack            string         `json:"pack"`
	Tags            []string       `json:"tags"`
	RequestFixture  string         `json:"request_fixture"`
	FlowFixture     string         `json:"flow_fixture"`
	RequiresDriver  string         `json:"requires_driver"`
	ModeSupport     []string       `json:"mode_support"`
	Portals         []PortalMount  `json:"portals"`
	Matrix          *MatrixSpec    `json:"matrix"`
	Scoring         string         `json:"scoring"`
	Edition         string         `json:"edition"`
	WorkspaceConfig map[string]any `json:"workspace_config"`
	Steps           []ScenarioStep `json:"-"`
}

const configKeyPart = `(?:[A-Za-z0-9_-]+|"[A-Za-z0-9_.:/-]+")`

var (
	versionPattern   = regexp.MustCompile(`^\d+\.\d+\.\d+$`)
	configKeyPattern = regexp.MustCompile(`^` + configKeyPart + `(?:\.` + configKeyPart + `)*$`)
)

// DecodeScenario decodes one scenario YAML file strictly under MaxScenarioYAMLBytes.
func DecodeScenario(raw []byte) (ScenarioFile, error) {
	tree, treeErr := decodeTree(raw)
	if treeErr != nil {
		return ScenarioFile{}, treeErr
	}
	var scenario ScenarioFile
	if err := remarshal(tree, &scenario, ""); err != nil {
		return ScenarioFile{}, err
	}
	steps, stepsErr := decodeSteps(tree[fieldSteps])
	if stepsErr != nil {
		return ScenarioFile{}, stepsErr
	}
	scenario.Steps = steps
	if err := validateScenario(scenario, tree); err != nil {
		return ScenarioFile{}, err
	}
	return scenario, nil
}

func decodeTree(raw []byte) (map[string]any, error) {
	if len(raw) > MaxScenarioYAMLBytes {
		return nil, rejectf(CategoryTooLarge, "", "%d bytes exceed %d", len(raw), MaxScenarioYAMLBytes)
	}
	if _, err := schemas.DecodeYAML(raw, schemas.Limits{MaxDocumentBytes: MaxScenarioYAMLBytes}); err != nil {
		return nil, rejectf(CategoryInvalidYAML, "", "%v", err)
	}
	var tree map[string]any
	if err := yaml.Unmarshal(raw, &tree); err != nil || tree == nil {
		return nil, rejectf(CategoryInvalidYAML, "", "a scenario must be one YAML mapping")
	}
	if path := embeddedRequestKey(tree, ""); path != "" {
		return nil, rejectf(CategoryEmbeddedRequestContent, path, "request content belongs in the request fixture")
	}
	return tree, checkScenarioKeys(tree)
}

func embeddedRequestKey(node any, path string) string {
	switch value := node.(type) {
	case map[string]any:
		for _, key := range slices.Sorted(maps.Keys(value)) {
			if slices.Contains(embeddedRequestKeys(), key) {
				return joinPath(path, key)
			}
			if found := embeddedRequestKey(value[key], joinPath(path, key)); found != "" {
				return found
			}
		}
	case []any:
		for index, item := range value {
			if found := embeddedRequestKey(item, fmt.Sprintf("%s[%d]", path, index)); found != "" {
				return found
			}
		}
	}
	return ""
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// remarshal moves a generic YAML value into a typed value. A type mismatch is an invalid value.
func remarshal(value, target any, path string) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return rejectf(CategoryInvalidValue, path, "%v", err)
	}
	if err := json.Unmarshal(encoded, target); err != nil {
		return rejectf(CategoryInvalidValue, path, "%v", err)
	}
	return nil
}

func checkScenarioKeys(tree map[string]any) error {
	if err := checkKeys(tree, scenarioKeys(), ""); err != nil {
		return err
	}
	for _, field := range requiredScenarioFields() {
		if _, ok := tree[field]; !ok {
			return rejectf(CategoryMissingField, field, "the field is required")
		}
	}
	return nil
}

func checkKeys(object map[string]any, allowed []string, path string) error {
	for _, key := range slices.Sorted(maps.Keys(object)) {
		if !slices.Contains(allowed, key) {
			return rejectf(CategoryUnknownField, joinPath(path, key), "unknown field")
		}
	}
	return nil
}

func validateScenario(scenario ScenarioFile, tree map[string]any) error {
	checks := []func() error{
		func() error { return validateHeader(scenario) },
		func() error { return validateEnums(scenario) },
		func() error { return validatePortals(tree["portals"]) },
		func() error { return validateMatrix(tree[fieldMatrix]) },
		func() error { return validateWorkspaceConfig(scenario.WorkspaceConfig) },
		func() error { return validateStepIDs(scenario.Steps) },
		func() error { return validateStepTimeouts(scenario.Steps) },
	}
	for _, check := range checks {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func validateHeader(scenario ScenarioFile) error {
	if !versionPattern.MatchString(scenario.SchemaVersion) {
		return rejectf(CategoryInvalidValue, "schema_version", "want MAJOR.MINOR.PATCH")
	}
	for path, value := range map[string]string{
		"id": scenario.ID, "title": scenario.Title, "pack": scenario.Pack, "request_fixture": scenario.RequestFixture,
	} {
		if value == "" {
			return rejectf(CategoryInvalidValue, path, "must not be empty")
		}
	}
	if slices.Contains(scenario.Tags, "") {
		return rejectf(CategoryInvalidValue, "tags", "a tag must not be empty")
	}
	if len(scenario.Steps) == 0 {
		return rejectf(CategoryInvalidValue, "steps", "at least one step is required")
	}
	return nil
}

func validateEnums(scenario ScenarioFile) error {
	if len(scenario.ModeSupport) == 0 {
		return rejectf(CategoryInvalidValue, "mode_support", "at least one mode is required")
	}
	for _, mode := range scenario.ModeSupport {
		if !slices.Contains(modeValues(), mode) {
			return rejectf(CategoryInvalidValue, "mode_support", "unknown mode %q", mode)
		}
	}
	if scenario.Scoring != "" && !slices.Contains(scoringValues(), scenario.Scoring) {
		return rejectf(CategoryInvalidValue, "scoring", "unknown scoring %q", scenario.Scoring)
	}
	if scenario.Edition != "" && !slices.Contains(editionValues(), scenario.Edition) {
		return rejectf(CategoryInvalidValue, "edition", "unknown edition %q", scenario.Edition)
	}
	return nil
}

func validatePortals(node any) error {
	items, ok := node.([]any)
	if !ok {
		return rejectf(CategoryInvalidValue, "portals", "must be a list")
	}
	seen := map[string]bool{}
	for index, item := range items {
		path := fmt.Sprintf("portals[%d]", index)
		portal, isMap := item.(map[string]any)
		if !isMap {
			return rejectf(CategoryInvalidValue, path, "must be a mapping")
		}
		if err := checkKeys(portal, portalKeys(), path); err != nil {
			return err
		}
		alias, _ := portal["alias"].(string)
		source, _ := portal["source_path"].(string)
		if alias == "" || source == "" {
			return rejectf(CategoryMissingField, path, "alias and source_path are required")
		}
		if seen[alias] {
			return rejectf(CategoryDuplicatePortalAlias, path+".alias", "duplicate portal alias %q", alias)
		}
		seen[alias] = true
	}
	return nil
}

func validateMatrix(node any) error {
	if node == nil {
		return nil
	}
	matrix, ok := node.(map[string]any)
	if !ok {
		return rejectf(CategoryInvalidValue, fieldMatrix, "must be a mapping")
	}
	if err := checkKeys(matrix, []string{fieldCells, "from_catalog"}, fieldMatrix); err != nil {
		return err
	}
	_, hasCells := matrix[fieldCells]
	_, hasCatalog := matrix["from_catalog"]
	if hasCells == hasCatalog {
		return rejectf(CategoryMatrixShape, fieldMatrix, "declare exactly one of cells or from_catalog")
	}
	cells, _ := matrix[fieldCells].([]any)
	if hasCells && len(cells) == 0 {
		return rejectf(CategoryMatrixShape, "matrix.cells", "at least one cell is required")
	}
	for index, item := range cells {
		if err := validateCell(item, fmt.Sprintf("matrix.cells[%d]", index)); err != nil {
			return err
		}
	}
	return nil
}

func validateCell(item any, path string) error {
	cell, ok := item.(map[string]any)
	if !ok {
		return rejectf(CategoryInvalidValue, path, "must be a mapping")
	}
	if err := checkKeys(cell, cellKeys(), path); err != nil {
		return err
	}
	for _, field := range []string{fieldTool, fieldProvider, fieldConfig, fieldRequiresBin} {
		if value, _ := cell[field].(string); value == "" {
			return rejectf(CategoryMissingField, joinPath(path, field), "the field is required")
		}
	}
	return nil
}

func validateWorkspaceConfig(overrides map[string]any) error {
	if len(overrides) > MaxWorkspaceConfigKeys {
		return rejectf(CategoryWorkspaceConfigLimit, fieldWorkspaceConfig, "at most %d keys", MaxWorkspaceConfigKeys)
	}
	for _, key := range slices.Sorted(maps.Keys(overrides)) {
		if !configKeyPattern.MatchString(key) {
			return rejectf(CategoryWorkspaceConfigKey, joinPath(fieldWorkspaceConfig, key), "not a dotted TOML key")
		}
		if !isOverrideValue(overrides[key]) {
			return rejectf(CategoryInvalidValue, joinPath(fieldWorkspaceConfig, key), "want a scalar or a scalar list")
		}
	}
	return nil
}

func isOverrideValue(value any) bool {
	if isScalar(value) {
		return true
	}
	items, ok := value.([]any)
	if !ok || len(items) > maxWorkspaceConfigItems {
		return false
	}
	for _, item := range items {
		if !isScalar(item) {
			return false
		}
	}
	return true
}

func isScalar(value any) bool {
	switch value.(type) {
	case string, bool, float64:
		return true
	}
	return false
}

func validateStepIDs(steps []ScenarioStep) error {
	seen := map[string]bool{}
	for index, step := range steps {
		if seen[step.ID] {
			return rejectf(CategoryDuplicateStepID, fmt.Sprintf("steps[%d].id", index), "duplicate step id %q", step.ID)
		}
		seen[step.ID] = true
	}
	return nil
}

// validateStepTimeouts refuses a timeout_sec above MaxStepTimeoutSec.
func validateStepTimeouts(steps []ScenarioStep) error {
	for index, step := range steps {
		if step.TimeoutSec > MaxStepTimeoutSec {
			return rejectf(CategoryInvalidValue, fmt.Sprintf("steps[%d].timeout_sec", index), "at most %d seconds",
				MaxStepTimeoutSec)
		}
	}
	return nil
}

// errNotMapping marks a step or criterion that is not a YAML mapping.
var errNotMapping = errors.New("must be a mapping")
