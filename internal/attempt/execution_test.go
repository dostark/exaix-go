package attempt

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strings"
	"testing"
)

const (
	testRunID         = "run-phase287"
	testRequestID     = "request-phase287"
	testDigest        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testStepTitle     = "Write file"
	testExecutionPath = "src/a.txt"
)

func validExecutionTask() ExecutionTask {
	return ExecutionTask{
		SchemaVersion: 1,
		RunID:         testRunID,
		RequestID:     testRequestID,
		Step:          1,
		Title:         testStepTitle,
		Prompt: ExecutionPrompt{
			SystemPrompt: "system",
			Role:         "coder",
			Capabilities: []string{"write_file"},
			Request:      "write a file",
			Plan:         "write src/a.txt",
			Portal:       "portal",
			TraceID:      "trace-1",
		},
		Actions: []ExecutionAction{{
			Tool:   "write_file",
			Params: json.RawMessage(`{"path":"src/a.txt","content":"hello"}`),
		}},
		AllowedTools: []string{
			"read_file", "write_file", "list_directory", "create_directory", "delete_file",
		},
		MaxIterations:             10,
		MaxToolCalls:              DefaultExecutionMaxToolCalls,
		MaxFileBytes:              DefaultExecutionMaxFileBytes,
		GrepMaxResults:            50,
		GrepExcludeDirs:           []string{".git", "node_modules"},
		ToolResultHistoryMaxChars: 4000,
		Temperature:               0.1,
		MaxTokens:                 8192,
	}
}

func validTaskRaw(t *testing.T, task ExecutionTask) []byte {
	t.Helper()
	raw, err := json.Marshal(task)
	if err != nil {
		t.Fatalf("marshal task: %v", err)
	}
	return raw
}

func TestExecutionTaskStrictDecode(t *testing.T) {
	task := validExecutionTask()
	encoded, err := EncodeExecutionTask(task)
	if err != nil {
		t.Fatalf("EncodeExecutionTask: %v", err)
	}
	decoded, err := DecodeExecutionTask(encoded)
	if err != nil || !reflect.DeepEqual(decoded, task) {
		t.Fatalf("round trip = %+v, %v, want %+v", decoded, err, task)
	}
	raw := validTaskRaw(t, task)
	assertExecutionTaskRawRefusals(t, raw)
	assertExecutionTaskMutationRefusals(t)
	assertExecutionTaskSpecialRefusals(t)
	assertExecutionPromptMembers(t, encoded)
	assertExecutionTaskSizeLimit(t)
}

// TestExecutionTaskApprovedActionsRequired gives a task without the member, with null and with the wrong type.
func TestExecutionTaskApprovedActionsRequired(t *testing.T) {
	task := validExecutionTask()
	task.Prompt.ApprovedActions = "1. tool"
	raw, err := EncodeExecutionTask(task)
	if err != nil {
		t.Fatal(err)
	}
	const member = `"approved_actions":"1. tool",`
	if decoded, decodeErr := DecodeExecutionTask(raw); decodeErr != nil || !reflect.DeepEqual(decoded, task) {
		t.Fatalf("round trip = %+v, %v, want %+v", decoded, decodeErr, task)
	}
	for name, text := range map[string]string{
		"missing": "", "null": `"approved_actions":null,`, "wrong type": `"approved_actions":[],`,
	} {
		changed := bytes.Replace(raw, []byte(member), []byte(text), 1)
		if bytes.Equal(changed, raw) {
			t.Fatalf("the encoded task has no %s", member)
		}
		if _, err := DecodeExecutionTask(changed); !errors.Is(err, ErrInvalidExecutionTask) {
			t.Errorf("%s member = %v, want %v", name, err, ErrInvalidExecutionTask)
		}
	}
	task.Prompt.ApprovedActions = "\xff"
	if _, err := EncodeExecutionTask(task); !errors.Is(err, ErrInvalidExecutionTask) {
		t.Errorf("invalid UTF-8 = %v, want %v", err, ErrInvalidExecutionTask)
	}
}

func TestExecutionTaskBounds(t *testing.T) {
	for chars, valid := range map[int]bool{199: false, 200: true, 4000: true, 100000: true, 100001: false} {
		task := validExecutionTask()
		task.ToolResultHistoryMaxChars = chars
		if _, err := EncodeExecutionTask(task); (err == nil) != valid {
			t.Errorf("EncodeExecutionTask with %d result characters = %v, want valid %t", chars, err, valid)
		}
		decoded, err := DecodeExecutionTask(validTaskRaw(t, task))
		if (err == nil) != valid || (valid && decoded.ToolResultHistoryMaxChars != chars) {
			t.Errorf("DecodeExecutionTask with %d result characters = %d, %v, want valid %t",
				chars, decoded.ToolResultHistoryMaxChars, err, valid)
		}
	}
}

func TestExecutionTaskNativeFields(t *testing.T) {
	for _, tt := range []struct {
		replay string
		calls  int
		valid  bool
	}{
		{replay: "", valid: true},
		{replay: "", calls: 1},
		{replay: "grouped_round"},
		{replay: "grouped_round", calls: 1, valid: true},
		{replay: "grouped_round", calls: 20, valid: true},
		{replay: "grouped_round", calls: 21},
		{replay: "native_conversation"},
		{replay: "native_conversation", calls: 1, valid: true},
		{replay: "native_conversation", calls: 20, valid: true},
		{replay: "native_conversation", calls: 21},
		{replay: "native_conversation", calls: -1},
		{replay: "other", calls: 4},
		{replay: "Grouped_round", calls: 4},
	} {
		task := validExecutionTask()
		task.NativeReplay, task.MaxCallsPerTurn = tt.replay, tt.calls
		if _, err := EncodeExecutionTask(task); (err == nil) != tt.valid {
			t.Errorf("EncodeExecutionTask %q with %d calls = %v, want valid %t", tt.replay, tt.calls, err, tt.valid)
		}
		got, err := DecodeExecutionTask(validTaskRaw(t, task))
		if (err == nil) != tt.valid || (tt.valid && !reflect.DeepEqual(got, task)) {
			t.Errorf("DecodeExecutionTask %q with %d calls = %+v, %v, want valid %t",
				tt.replay, tt.calls, got, err, tt.valid)
		}
	}
}

func assertExecutionPromptMembers(t *testing.T, raw []byte) {
	t.Helper()
	members := map[string]string{
		"approved_actions": `""`, "portal_context": `""`, "skills": `""`, "tool_guidance": `""`,
		"history_max_runes": "0",
		"native_replay":     `""`, "max_calls_per_turn": "0",
	}
	for name, zero := range members {
		member := `"` + name + `":` + zero
		if !bytes.Contains(raw, []byte(member)) {
			t.Fatalf("encoded task lacks %s", member)
		}
		for kind, text := range map[string]string{
			"missing": `"unknown_member":` + zero, "duplicate": member + "," + member,
			"null": `"` + name + `":null`, "unknown": member + `,"unknown_member":` + zero,
		} {
			if _, err := DecodeExecutionTask(bytes.Replace(raw, []byte(member), []byte(text), 1)); err == nil {
				t.Errorf("DecodeExecutionTask accepted a task with a %s member for %s", kind, name)
			}
		}
		withoutMember := bytes.Replace(raw, []byte(member+","), nil, 1)
		if bytes.Equal(withoutMember, raw) {
			withoutMember = bytes.Replace(raw, []byte(","+member), nil, 1)
		}
		if _, err := DecodeExecutionTask(withoutMember); err == nil || bytes.Equal(withoutMember, raw) {
			t.Errorf("DecodeExecutionTask accepted a task without %s", name)
		}
	}
}

func assertExecutionTaskSizeLimit(t *testing.T) {
	t.Helper()
	const limit = 2 << 20
	task := validExecutionTask()
	base, err := EncodeExecutionTask(task)
	if err != nil {
		t.Fatal(err)
	}
	params := func(size int) json.RawMessage {
		return json.RawMessage(`{"path":"src/a.txt","content":"hello` + strings.Repeat("x", size) + `"}`)
	}
	task.Actions[0].Params = params(limit - len(base))
	encoded, err := EncodeExecutionTask(task)
	if err != nil || len(encoded) != limit {
		t.Fatalf("task of 2 MiB = %d bytes, %v", len(encoded), err)
	}
	if _, err := DecodeExecutionTask(encoded); err != nil {
		t.Errorf("DecodeExecutionTask of 2 MiB: %v", err)
	}
	if _, err := DecodeExecutionTask(append(encoded, ' ')); err == nil {
		t.Error("DecodeExecutionTask accepted 2 MiB and one byte")
	}
	task.Actions[0].Params = params(limit - len(base) + 1)
	if _, err := EncodeExecutionTask(task); !errors.Is(err, ErrExecutionTaskTooLarge) ||
		!errors.Is(err, ErrInvalidExecutionTask) {
		t.Errorf("task of 2 MiB and one byte = %v", err)
	}
	task.Title = ""
	if _, err := EncodeExecutionTask(task); err == nil || errors.Is(err, ErrExecutionTaskTooLarge) {
		t.Errorf("invalid task = %v, want no size refusal", err)
	}
}

func assertExecutionTaskRawRefusals(t *testing.T, raw []byte) {
	t.Helper()
	missing := map[string]json.RawMessage{}
	if unmarshalErr := json.Unmarshal(raw, &missing); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	without := func(member string) []byte {
		t.Helper()
		rest := maps.Clone(missing)
		delete(rest, member)
		restRaw, err := json.Marshal(rest)
		if err != nil || len(rest) != len(missing)-1 {
			t.Fatalf("remove %s: %d members, %v", member, len(rest), err)
		}
		return restRaw
	}
	cases := map[string][]byte{
		"missing grep max results":  without("grep_max_results"),
		"missing grep exclude dirs": without("grep_exclude_dirs"),
		"duplicate member": bytes.Replace(raw, []byte(`"title":"Write file"`),
			[]byte(`"title":"Write file","title":"Other"`), 1),
		"unknown member": bytes.Replace(raw, []byte(`"schema_version":1`),
			[]byte(`"schema_version":1,"extra":true`), 1),
		"missing field": without("allowed_tools"),
		"invalid utf8":  bytes.Replace(raw, []byte(`"Write file"`), []byte("\"bad\xff\""), 1),
		"invalid prompt utf8": bytes.Replace(raw, []byte(`"request":"write a file"`),
			[]byte("\"request\":\"bad\xff\""), 1),
		"malformed params": bytes.Replace(raw,
			[]byte(`"params":{"path":"src/a.txt","content":"hello"}`), []byte(`"params":{`), 1),
		"oversized": append(append([]byte(nil), raw...), bytes.Repeat([]byte{' '}, int(MaxStepTaskBytes))...),
	}
	for name, data := range cases {
		t.Run("raw "+name, func(t *testing.T) {
			if _, err := DecodeExecutionTask(data); err == nil {
				t.Fatalf("DecodeExecutionTask accepted %s", name)
			}
		})
	}
}

func executionTaskMutations() map[string]func(*ExecutionTask) {
	return map[string]func(*ExecutionTask){
		"bad version":             func(task *ExecutionTask) { task.SchemaVersion = 2 },
		"bad run id":              func(task *ExecutionTask) { task.RunID = "" },
		"bad request id":          func(task *ExecutionTask) { task.RequestID = "bad\nid" },
		"zero step":               func(task *ExecutionTask) { task.Step = 0 },
		"empty title":             func(task *ExecutionTask) { task.Title = "" },
		"invalid title utf8":      func(task *ExecutionTask) { task.Title = "bad\xff" },
		"nil actions":             func(task *ExecutionTask) { task.Actions = nil },
		"nil allowed tools":       func(task *ExecutionTask) { task.AllowedTools = nil },
		"empty allowed tools":     func(task *ExecutionTask) { task.AllowedTools = []string{} },
		"duplicate tools":         func(task *ExecutionTask) { task.AllowedTools = []string{"read_file", "read_file"} },
		"empty action tool":       func(task *ExecutionTask) { task.Actions[0].Tool = "" },
		"null action params":      func(task *ExecutionTask) { task.Actions[0].Params = json.RawMessage("null") },
		"array action params":     func(task *ExecutionTask) { task.Actions[0].Params = json.RawMessage("[]") },
		"nil prompt capabilities": func(task *ExecutionTask) { task.Prompt.Capabilities = nil },
		"invalid prompt utf8":     func(task *ExecutionTask) { task.Prompt.Request = "bad\xff" },
		"max iterations zero":     func(task *ExecutionTask) { task.MaxIterations = 0 },
		"max iterations over":     func(task *ExecutionTask) { task.MaxIterations = 101 },
		"tool calls below fixed":  func(task *ExecutionTask) { task.MaxToolCalls = 99 },
		"tool calls above fixed":  func(task *ExecutionTask) { task.MaxToolCalls = 101 },
		"file bytes below minimum": func(task *ExecutionTask) {
			task.MaxFileBytes = MinExecutionMaxFileBytes - 1
		},
		"file bytes above maximum": func(task *ExecutionTask) {
			task.MaxFileBytes = MaxExecutionMaxFileBytes + 1
		},
		"grep results zero": func(task *ExecutionTask) { task.GrepMaxResults = 0 },
		"grep results over": func(task *ExecutionTask) {
			task.GrepMaxResults = MaxExecutionGrepResults + 1
		},
		"nil grep exclude dirs":         func(task *ExecutionTask) { task.GrepExcludeDirs = nil },
		"empty grep exclude dir":        func(task *ExecutionTask) { task.GrepExcludeDirs = []string{"lib", ""} },
		"invalid grep exclude dir utf8": func(task *ExecutionTask) { task.GrepExcludeDirs = []string{"bad\xff"} },
		"result chars below minimum":    func(task *ExecutionTask) { task.ToolResultHistoryMaxChars = 199 },
		"result chars above maximum":    func(task *ExecutionTask) { task.ToolResultHistoryMaxChars = 100001 },
		"history runes negative":        func(task *ExecutionTask) { task.HistoryMaxRunes = -1 },
		"history runes over":            func(task *ExecutionTask) { task.HistoryMaxRunes = 4000001 },
		"invalid portal utf8":           func(task *ExecutionTask) { task.Prompt.PortalContext = "bad\xff" },
		"invalid skills utf8":           func(task *ExecutionTask) { task.Prompt.Skills = "bad\xff" },
		"invalid guidance utf8":         func(task *ExecutionTask) { task.Prompt.ToolGuidance = "bad\xff" },
		"temperature negative":          func(task *ExecutionTask) { task.Temperature = -0.1 },
		"temperature over":              func(task *ExecutionTask) { task.Temperature = 2.1 },
		"max tokens below":              func(task *ExecutionTask) { task.MaxTokens = 99 },
		"max tokens above":              func(task *ExecutionTask) { task.MaxTokens = 100001 },
		"duplicate capabilities": func(task *ExecutionTask) {
			task.Prompt.Capabilities = []string{"coder", "coder"}
		},
	}
}

func assertExecutionTaskMutationRefusals(t *testing.T) {
	t.Helper()
	for name, mutate := range executionTaskMutations() {
		t.Run(name, func(t *testing.T) {
			bad := validExecutionTask()
			mutate(&bad)
			if _, err := EncodeExecutionTask(bad); err == nil {
				t.Fatalf("EncodeExecutionTask accepted %s", name)
			}
			if strings.Contains(name, "utf8") {
				return
			}
			if _, err := DecodeExecutionTask(validTaskRaw(t, bad)); err == nil {
				t.Fatalf("DecodeExecutionTask accepted %s", name)
			}
		})
	}
}

func assertExecutionTaskSpecialRefusals(t *testing.T) {
	t.Helper()
	nan := validExecutionTask()
	nan.Temperature = 0
	nanRaw := bytes.Replace(validTaskRaw(t, nan), []byte(`"temperature":0`),
		[]byte(`"temperature":1e999`), 1)
	if _, err := DecodeExecutionTask(nanRaw); err == nil {
		t.Fatal("DecodeExecutionTask accepted an infinite temperature")
	}
	oversized := validExecutionTask()
	oversized.Prompt.Request = strings.Repeat("x", int(MaxStepTaskBytes))
	if _, err := EncodeExecutionTask(oversized); err == nil {
		t.Fatal("EncodeExecutionTask accepted an oversized task")
	}
}

func validStepResult() StepResult {
	return StepResult{
		SchemaVersion: 1,
		Answer:        "done",
		Iterations:    2,
		ToolCalls:     3,
		Files:         []string{"src/a.txt"},
		Outcome:       "completed",
	}
}

func validResultRaw(t *testing.T, result StepResult) []byte {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	return raw
}

func TestStepResultStrictDecode(t *testing.T) {
	result := validStepResult()
	encoded, err := EncodeStepResult(result)
	if err != nil {
		t.Fatalf("EncodeStepResult: %v", err)
	}
	decoded, err := DecodeStepResult(encoded)
	if err != nil || !reflect.DeepEqual(decoded, result) {
		t.Fatalf("round trip = %+v, %v, want %+v", decoded, err, result)
	}
	for _, outcome := range []string{"completed", "max_iterations_reached", "failed"} {
		valid := result
		valid.Outcome = outcome
		if _, encodeErr := EncodeStepResult(valid); encodeErr != nil {
			t.Fatalf("outcome %q refused: %v", outcome, encodeErr)
		}
	}
	assertStepResultRawRefusals(t, result)
	assertStepResultMutationRefusals(t)
	oversized := validStepResult()
	oversized.Answer = strings.Repeat("x", int(MaxStepResultBytes))
	if _, err := EncodeStepResult(oversized); err == nil {
		t.Fatal("EncodeStepResult accepted an oversized result")
	}
}

func assertStepResultRawRefusals(t *testing.T, result StepResult) {
	t.Helper()
	raw := validResultRaw(t, result)
	missingMap := map[string]json.RawMessage{}
	if unmarshalErr := json.Unmarshal(raw, &missingMap); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	delete(missingMap, "files")
	missing, err := json.Marshal(missingMap)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string][]byte{
		"duplicate member": bytes.Replace(raw, []byte(`"answer":"done"`),
			[]byte(`"answer":"done","answer":"other"`), 1),
		"unknown member": bytes.Replace(raw, []byte(`"schema_version":1`),
			[]byte(`"schema_version":1,"extra":1`), 1),
		"missing field": missing,
		"invalid utf8":  bytes.Replace(raw, []byte(`"done"`), []byte("\"bad\xff\""), 1),
		"wrong type":    bytes.Replace(raw, []byte(`"iterations":2`), []byte(`"iterations":"2"`), 1),
		"oversized":     append(append([]byte(nil), raw...), bytes.Repeat([]byte{' '}, int(MaxStepResultBytes))...),
	}
	for name, data := range cases {
		t.Run("raw "+name, func(t *testing.T) {
			if _, err := DecodeStepResult(data); err == nil {
				t.Fatalf("DecodeStepResult accepted %s", name)
			}
		})
	}
}

func assertStepResultMutationRefusals(t *testing.T) {
	t.Helper()
	mutations := map[string]func(*StepResult){
		"bad version":         func(result *StepResult) { result.SchemaVersion = 2 },
		"invalid utf8 answer": func(result *StepResult) { result.Answer = "bad\xff" },
		"negative iter":       func(result *StepResult) { result.Iterations = -1 },
		"negative calls":      func(result *StepResult) { result.ToolCalls = -1 },
		"unknown outcome":     func(result *StepResult) { result.Outcome = "unknown" },
		"empty outcome":       func(result *StepResult) { result.Outcome = "" },
		"nil files":           func(result *StepResult) { result.Files = nil },
		"unsorted files":      func(result *StepResult) { result.Files = []string{"b", "a"} },
		"duplicate files":     func(result *StepResult) { result.Files = []string{"a", "a"} },
		"hostile file":        func(result *StepResult) { result.Files = []string{"../escape"} },
	}
	for name, mutate := range mutations {
		t.Run(name, func(t *testing.T) {
			bad := validStepResult()
			mutate(&bad)
			if _, err := EncodeStepResult(bad); err == nil {
				t.Fatalf("EncodeStepResult accepted %s", name)
			}
			if strings.Contains(name, "utf8") {
				return
			}
			if _, err := DecodeStepResult(validResultRaw(t, bad)); err == nil {
				t.Fatalf("DecodeStepResult accepted %s", name)
			}
		})
	}
}

func validWorkerReport() WorkerReport {
	valid := WorkerReport{StepResultSHA256: testDigest}
	for i := range MaxRefusedCalls {
		valid.RefusedCalls = append(valid.RefusedCalls, RefusedCall{
			Tool: "write_file", Path: "file-" + string(rune('a'+i)) + ".txt",
		})
	}
	for i := range MaxReportedParseErrors {
		valid.ParseErrors = append(valid.ParseErrors, ParseErrorEntry{
			Iteration: 1, Error: "parse error " + string(rune('a'+i)),
		})
	}
	return valid
}

func TestWorkerReportBounds(t *testing.T) {
	valid := validWorkerReport()
	if err := ValidateWorkerReport(valid, 10); err != nil {
		t.Fatalf("ValidateWorkerReport(valid) = %v", err)
	}
	if err := ValidateWorkerReport(WorkerReport{}, 10); err != nil {
		t.Fatalf("ValidateWorkerReport(empty) = %v", err)
	}
	assertWorkerReportCountRefusals(t, valid)
	assertWorkerReportHostilePaths(t)
	assertWorkerReportBadErrors(t)
	badDigest := WorkerReport{StepResultSHA256: "not-a-digest"}
	if err := ValidateWorkerReport(badDigest, 10); !errors.Is(err, ErrInvalidWorkerReport) {
		t.Fatalf("bad digest error = %v, want ErrInvalidWorkerReport", err)
	}
}

func assertWorkerReportCountRefusals(t *testing.T, valid WorkerReport) {
	t.Helper()
	overCalls := valid
	overCalls.RefusedCalls = append(append([]RefusedCall(nil), valid.RefusedCalls...),
		RefusedCall{Tool: "write_file", Path: "extra.txt"})
	overErrors := valid
	overErrors.ParseErrors = append(append([]ParseErrorEntry(nil), valid.ParseErrors...),
		ParseErrorEntry{Iteration: 1, Error: "extra"})
	duplicateCall := WorkerReport{RefusedCalls: []RefusedCall{
		{Tool: "write_file", Path: "a.txt"}, {Tool: "write_file", Path: "a.txt"},
	}}
	duplicateError := WorkerReport{ParseErrors: []ParseErrorEntry{
		{Iteration: 1, Error: "bad"}, {Iteration: 1, Error: "bad"},
	}}
	for name, report := range map[string]WorkerReport{
		"over calls": overCalls, "over errors": overErrors,
		"duplicate call": duplicateCall, "duplicate error": duplicateError,
	} {
		if err := ValidateWorkerReport(report, 10); !errors.Is(err, ErrInvalidWorkerReport) {
			t.Fatalf("%s error = %v, want ErrInvalidWorkerReport", name, err)
		}
	}
}

func assertWorkerReportHostilePaths(t *testing.T) {
	t.Helper()
	hostilePaths := []string{
		"/etc/passwd", "../escape", "a/../b", `a\b`, "a\x00b", "a\x1fb", ".git/config",
		".GIT/config", ".git./config", "git~1/config", strings.Repeat("a", MaxRefusedPathBytes+1),
		strings.Repeat("a/", 65) + "f",
	}
	for _, path := range hostilePaths {
		t.Run("hostile path "+path, func(t *testing.T) {
			report := WorkerReport{RefusedCalls: []RefusedCall{{Tool: "write_file", Path: path}}}
			if err := ValidateWorkerReport(report, 10); !errors.Is(err, ErrInvalidWorkerReport) {
				t.Fatalf("path %q error = %v, want ErrInvalidWorkerReport", path, err)
			}
		})
	}
}

func assertWorkerReportBadErrors(t *testing.T) {
	t.Helper()
	badErrors := []ParseErrorEntry{
		{Iteration: 0, Error: "bad"},
		{Iteration: 11, Error: "bad"},
		{Iteration: 1, Error: ""},
		{Iteration: 1, Error: strings.Repeat("x", MaxParseErrorBytes+1)},
		{Iteration: 1, Error: "bad\x00text"},
		{Iteration: 1, Error: "bad\xff"},
	}
	for index, entry := range badErrors {
		report := WorkerReport{ParseErrors: []ParseErrorEntry{entry}}
		if err := ValidateWorkerReport(report, 10); !errors.Is(err, ErrInvalidWorkerReport) {
			t.Fatalf("parse error case %d = %v, want ErrInvalidWorkerReport", index, err)
		}
	}
}
