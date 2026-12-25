package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

type toolBrokerJournal struct {
	mu       sync.Mutex
	inputs   []l1.JournalInput
	permits  []l1.JournalActivity
	sequence int64
	fail     string
}

func (j *toolBrokerJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if err := ctx.Err(); err != nil {
		return l1.JournalAck{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if len(inputs) > 0 && inputs[0].ActionType == j.fail {
		return l1.JournalAck{}, errors.New("journal append failed")
	}
	j.inputs = append(j.inputs, inputs...)
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (j *toolBrokerJournal) Append(
	_ context.Context, record l1.JournalActivity, op string,
) (l1.AuditReceipt, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.sequence++
	j.permits = append(j.permits, record)
	return l1.AuditReceipt{
		RecordID: record.ID, PrevHash: "", Digest: l1.HashJournalRecord("", record),
		OperationRef: op, Sequence: j.sequence,
	}, nil
}

func (j *toolBrokerJournal) ChainRows(context.Context) ([]l1.JournalChainRow, error) {
	return nil, nil
}

func (j *toolBrokerJournal) VerifyEffectIntent(context.Context, l1.EffectIntentReceipt) error {
	return nil
}

func (j *toolBrokerJournal) lastPayload(t *testing.T, action string) map[string]any {
	t.Helper()
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, input := range slices.Backward(j.inputs) {
		if input.ActionType != action {
			continue
		}
		var payload map[string]any
		if err := json.Unmarshal(input.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		return payload
	}
	t.Fatalf("no journal row with action %s in %v", action, j.inputs)
	return nil
}

func (j *toolBrokerJournal) permitCount() int {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.permits)
}

type toolBrokerFixture struct {
	broker      *broker.Broker
	roots       *platform.ScopedRoots
	portalRoots *daemonPortalRoots
	journal     *toolBrokerJournal
	target      string
	grantID     leaf.GrantID
	generation  uint64
}

func newToolBrokerFixture(
	t *testing.T,
	target string,
	wrap func(broker.PortalRoots) broker.PortalRoots,
) *toolBrokerFixture {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	policy, err := l1.LoadTrustedPolicy(
		broker.SoloPortalPolicy(), "instance-tools", logger,
	)
	if err != nil {
		t.Fatal(err)
	}
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	journal := &toolBrokerJournal{}
	portalRoots := &daemonPortalRoots{
		roots: roots, tenant: string(policy.Tenant()), active: map[portalGitKey]string{},
	}
	var rootsAdapter broker.PortalRoots = portalRoots
	if wrap != nil {
		rootsAdapter = wrap(rootsAdapter)
	}
	var seqMu sync.Mutex
	sequence := 0
	b, err := broker.New(broker.Config{
		InstanceID:     "instance-tools",
		Portals:        []schemas.PortalPermissions{{Alias: "docs", TargetPath: target}},
		Policy:         policy,
		Roots:          rootsAdapter,
		Git:            portalRoots,
		IntentVerifier: journal,
		Journal:        journal,
		Clock:          func() time.Time { return time.Unix(100, 0).UTC() },
		NewID: func() (string, error) {
			seqMu.Lock()
			defer seqMu.Unlock()
			sequence++
			return fmt.Sprintf("row-%d", sequence), nil
		},
		Logger: logger,
	})
	if err != nil {
		t.Fatal(err)
	}
	active := b.Activate(t.Context(), 42, "docs")
	if active.Reason != "" {
		t.Fatalf("activate portal: %+v", active)
	}
	grant := b.IssueGrant(t.Context(), 42, "docs", nil)
	if grant.Reason != "" {
		t.Fatalf("issue grant: %+v", grant)
	}
	return &toolBrokerFixture{
		broker: b, roots: roots, portalRoots: portalRoots, journal: journal, target: target,
		grantID: grant.GrantID, generation: active.Generation,
	}
}

func brokerToolCall(t *testing.T, id, name, path string) l0.ProviderToolCall {
	t.Helper()
	raw, err := json.Marshal(path)
	if err != nil {
		t.Fatal(err)
	}
	return l0.ProviderToolCall{ID: id, Name: name, Input: l0.ToolParams{{Key: "path", Value: raw}}}
}

func (f *toolBrokerFixture) execute(
	ctx context.Context, limits readtools.Limits, calls ...l0.ProviderToolCall,
) ([]l0.ToolCallResult, error) {
	return f.broker.ExecuteReadTools(ctx, 42, broker.ReadToolsRequest{
		TraceID: "trace-tools", Alias: "docs", GrantID: f.grantID, Generation: f.generation,
		Limits: limits, Calls: calls,
	})
}

func decodeReadContent(t *testing.T, result l0.ToolCallResult) string {
	t.Helper()
	if !result.Success || result.Error != nil {
		t.Fatalf("read result = %+v, want success", result)
	}
	var data struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(result.Data, &data); err != nil {
		t.Fatal(err)
	}
	return data.Content
}
