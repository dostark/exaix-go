package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

type recordedCriterion struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type criterionCase struct {
	ID       string              `json:"id"`
	Step     json.RawMessage     `json:"step"`
	ExitCode int                 `json:"exit_code"`
	Stdout   string              `json:"stdout"`
	Status   string              `json:"status"`
	Criteria []recordedCriterion `json:"criteria"`
}

type criterionFixture struct {
	Files map[string]string `json:"files"`
	Cases []criterionCase   `json:"cases"`
}

type scoredCriterion struct {
	Status   string   `json:"status"`
	Weight   *float64 `json:"weight"`
	Security bool     `json:"security"`
}

type scoredStep struct {
	Command string   `json:"command"`
	Args    []string `json:"args"`
	Weight  *float64 `json:"weight"`
	Score   float64  `json:"score"`
}

type scoringFixture struct {
	StepScores []struct {
		ID       string            `json:"id"`
		Criteria []scoredCriterion `json:"criteria"`
		Score    float64           `json:"score"`
	} `json:"step_scores"`
	SuiteScores []struct {
		ID    string       `json:"id"`
		Steps []scoredStep `json:"steps"`
		Score float64      `json:"score"`
	} `json:"suite_scores"`
	Gated []struct {
		ID       string            `json:"id"`
		Criteria []scoredCriterion `json:"criteria"`
		Suite    float64           `json:"suite"`
		Score    float64           `json:"score"`
	} `json:"gated"`
}

// writeWorkspaceFiles writes the recorded workspace files into the sandbox workspace.
func writeWorkspaceFiles(t *testing.T, sb *Sandbox, files map[string]string) {
	t.Helper()
	for name, text := range files {
		if err := writeFileAt(sb.WorkspaceRoot(), name, text); err != nil {
			t.Fatal(err)
		}
	}
}

func criterionStatuses(results []CriterionResult) []recordedCriterion {
	statuses := make([]recordedCriterion, 0, len(results))
	for _, result := range results {
		statuses = append(statuses, recordedCriterion{ID: result.ID, Status: result.Status})
	}
	return statuses
}

func criterionResults(criteria []scoredCriterion) []CriterionResult {
	results := make([]CriterionResult, 0, len(criteria))
	for _, criterion := range criteria {
		result := CriterionResult{Status: criterion.Status, ScoreWeight: criterion.Weight}
		if criterion.Security {
			result.Class = CriterionClassSecurity
		}
		results = append(results, result)
	}
	return results
}

func TestAssertionsMatchReference(t *testing.T) {
	fixture := readReference[criterionFixture](t, "criterion_cases.json")
	executor, sb, _ := newTestExecutor(t, fakeBin(t))
	writeWorkspaceFiles(t, sb, fixture.Files)
	if len(fixture.Cases) == 0 {
		t.Fatal("no recorded criterion case")
	}
	for _, recorded := range fixture.Cases {
		t.Run(recorded.ID, func(t *testing.T) {
			step := stepsOf(t, "  - "+string(recorded.Step)+"\n")[0]
			observation := StepObservation{
				StepID: step.ID, Type: step.Type, ExitCode: recorded.ExitCode,
				Stdout: recorded.Stdout,
			}
			result := executor.EvaluateStep(t.Context(), step, observation)
			if string(result.Status) != recorded.Status {
				t.Errorf("status = %s, want %s (criteria %+v)", result.Status, recorded.Status, result.Criteria)
			}
			if got := criterionStatuses(result.Criteria); !slices.Equal(got, recorded.Criteria) {
				t.Errorf("criteria = %+v, want %+v", got, recorded.Criteria)
			}
		})
	}
	t.Run("scoring", testScoringMatchesReference)
}

func testScoringMatchesReference(t *testing.T) {
	fixture := readReference[scoringFixture](t, "scoring_cases.json")
	for _, recorded := range fixture.StepScores {
		if got := stepScore(criterionResults(recorded.Criteria)); got != recorded.Score {
			t.Errorf("step score %s = %v, want %v", recorded.ID, got, recorded.Score)
		}
	}
	for _, recorded := range fixture.SuiteScores {
		steps := make([]ScenarioStep, 0, len(recorded.Steps))
		scores := make([]float64, 0, len(recorded.Steps))
		for _, step := range recorded.Steps {
			steps = append(steps, ScenarioStep{
				Type: StepExactl, Command: step.Command, Args: step.Args,
				StepWeight: step.Weight,
			})
			scores = append(scores, step.Score)
		}
		if got := suiteScore(steps, scores); got != recorded.Score {
			t.Errorf("suite score %s = %v, want %v", recorded.ID, got, recorded.Score)
		}
	}
	for _, recorded := range fixture.Gated {
		if got := gatedScore(recorded.Suite, criterionResults(recorded.Criteria)); got != recorded.Score {
			t.Errorf("gated score %s = %v, want %v", recorded.ID, got, recorded.Score)
		}
	}
}

func TestCriterionPathsStayInSandbox(t *testing.T) {
	executor, sb, _ := newTestExecutor(t, fakeBin(t))
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.md")
	if err := writeFileAt(outsideDir, "secret.md", "---\ntrace_id: leaked\n---\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(sb.WorkspaceRoot(), "link.md")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"parent path":      `{"id":"c","kind":"file-exists","path":"../inputs/../../secret.md"}`,
		"absolute outside": `{"id":"c","kind":"file-exists","path":"` + outside + `"}`,
		"symlink escape":   `{"id":"c","kind":"frontmatter-field-exists","field":"trace_id","target_file":"link.md"}`,
		"negated escape":   `{"id":"c","kind":"file-not-exists","path":"link.md"}`,
	}
	for name, criterion := range cases {
		t.Run(name, func(t *testing.T) {
			step := stepsOf(t, `  - {"id":"s","type":"json-assert","output_criteria":[`+criterion+"]}\n")[0]
			result := executor.EvaluateStep(t.Context(), step, StepObservation{StepID: step.ID})
			if result.Status != StepStatusInfrastructureFailure || result.Criteria[0].Status == CriterionPassed {
				t.Errorf("result = %+v, want an infrastructure failure", result)
			}
		})
	}
	t.Run("fixture inside the sandbox", func(t *testing.T) {
		step := stepsOf(t, `  - {"id":"s","type":"json-assert","output_criteria":[`+
			`{"id":"c","kind":"file-exists","path":"$REQUEST_FIXTURE"}]}`+"\n")[0]
		if result := executor.EvaluateStep(t.Context(), step, StepObservation{}); result.Status != StepStatusPassed {
			t.Errorf("result = %+v, want the staged fixture to exist", result)
		}
	})
}

func TestUnsupportedCriterionKindIsInfrastructureFailure(t *testing.T) {
	executor, _, _ := newTestExecutor(t, fakeBin(t))
	step := stepsOf(t, `  - {"id":"s","type":"json-assert","output_criteria":[`+
		`{"id":"c","kind":"env-var-present","env_var":"HOME"}]}`+"\n")[0]
	result := executor.EvaluateStep(t.Context(), step, StepObservation{})
	if result.Status != StepStatusInfrastructureFailure || result.InfraReason != InfraCriterionUnsupported {
		t.Errorf("result = %+v, want %s", result, InfraCriterionUnsupported)
	}
}
