//go:build linux

package main

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	mockReferenceFile  = "../../internal/core/l0/testdata/reference/mock_provider.json"
	mockPatternPrompt  = "Implement the login page with tests."
	remoteOnlyAIConfig = "[system]\nroot = \".\"\n[ai]\nprovider = \"anthropic\"\n"
)

type mockTracedRow struct {
	Action  string          `json:"action"`
	Target  string          `json:"target"`
	Payload json.RawMessage `json:"payload"`
}

func loadTracedMockUsage(t *testing.T) mockTracedRow {
	t.Helper()
	data, err := os.ReadFile(mockReferenceFile)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Traced map[string][]mockTracedRow `json:"traced"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, row := range fixture.Traced["pattern"] {
		if row.Action == l0.CompatibleUsageRecorded {
			return row
		}
	}
	t.Fatal("mock reference lacks the traced pattern usage row")
	return mockTracedRow{}
}

func TestPatternCompletionWithoutRemoteConfig(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startCompletionDaemonWithConfig(t, remoteOnlyAIConfig)
	defer d.stop()
	got := d.run(t, append(completionArgs(t, mockPatternPrompt), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	mock, err := l0.NewMockProvider(l0.MockSettings{Strategy: leaf.MockStrategyPattern}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := mock.Reply(l0.MockRequest{Prompt: mockPatternPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if got.code != exitOK || out.Category != daemon.AttemptCategoryCompleted || out.Completion == nil ||
		out.Completion.Content != reply.Content || out.Completion.Model != leaf.DefaultMockModel {
		t.Fatalf("mock completion = %+v", got)
	}
	usage := loadTracedMockUsage(t)
	var actions []string
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID != out.TraceID {
			continue
		}
		actions = append(actions, row.ActionType)
		if row.ActionType == l0.CompatibleUsageRecorded {
			assertMockUsageRow(t, row, usage)
		}
	}
	want := []string{
		daemon.EventAttemptQualified, daemon.EventAttemptStarted,
		l0.CompatibleCallStarted, l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded, daemon.EventAttemptFinished,
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("mock completion trace = %v, want %v", actions, want)
	}
}

func assertMockUsageRow(t *testing.T, row daemonActivityRow, want mockTracedRow) {
	t.Helper()
	var got, expected any
	if err := json.Unmarshal([]byte(row.Payload), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want.Payload, &expected); err != nil {
		t.Fatal(err)
	}
	if row.Target == nil || *row.Target != want.Target || !reflect.DeepEqual(got, expected) {
		t.Fatalf("usage row = %v %s, want %s %s", row.Target, row.Payload, want.Target, want.Payload)
	}
}

func TestDaemonStartRefusesUnroutedProviderSelection(t *testing.T) {
	binary := buildFakeOCIBinary(t)
	for name, tc := range map[string]struct {
		provider, config, reason string
	}{
		"unported config provider": {config: remoteOnlyAIConfig, reason: l0.ErrProviderUnsupported.Error()},
		"unrouted mock strategy": {
			provider: string(leaf.ProviderMock),
			config:   "[system]\nroot = \".\"\n[ai.mock]\nstrategy = \"scripted\"\n",
			reason:   daemon.ErrMockStrategyUnrouted.Error(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(l0.EnvLLMProvider, tc.provider)
			cfg := writeDaemonConfig(t, shortTempDir(t), tc.config)
			got := runExaix(t, binary, "daemon", "--config", cfg)
			if got.code != exitFailure || !strings.Contains(got.stderr, daemonErrorPrefix+tc.reason) {
				t.Fatalf("daemon start = %+v, want refusal %s", got, tc.reason)
			}
		})
	}
}
