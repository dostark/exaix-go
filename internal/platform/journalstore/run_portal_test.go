package journalstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	portalRunID     = "11111111-2222-4333-8444-555555555555"
	portalInstanceA = "aaaaaaaa-0000-4000-8000-000000000001"
	portalInstanceB = "bbbbbbbb-0000-4000-8000-000000000002"
	portalInstanceC = "cccccccc-0000-4000-8000-000000000003"
	portalTargetA   = testApprovalDigestA
	portalTargetB   = testApprovalDigestB
	portalPolicy    = "a5c4fbad5fd04bd70de36f3ac9d801ded8a5882f9087e2726179391d14e6c5b9"
)

type fields = map[string]any

// portalRows appends rows with the field names that the broker and the daemon write.
type portalRows struct {
	t     *testing.T
	store *Store
	count int
}

func newPortalRows(t *testing.T) *portalRows {
	t.Helper()
	return &portalRows{t: t, store: createdJournal(t)}
}

func (r *portalRows) raw(trace, action, target, payload string) {
	r.t.Helper()
	r.count++
	var column any
	if target != "" {
		column = target
	}
	if _, err := r.store.db.ExecContext(r.t.Context(),
		"INSERT INTO activity (id, trace_id, actor, action_type, target, payload) VALUES (?, ?, 'x', ?, ?, ?)",
		fmt.Sprintf("row-%d", r.count), trace, action, column, payload); err != nil {
		r.t.Fatal(err)
	}
}

func (r *portalRows) row(trace, action, target string, payload, edits fields) {
	r.t.Helper()
	maps.Copy(payload, edits)
	raw, err := json.Marshal(payload)
	if err != nil {
		r.t.Fatal(err)
	}
	r.raw(trace, action, target, string(raw))
}

func (r *portalRows) broker(action, instance, alias string, edits fields) {
	r.t.Helper()
	r.row("audit-trace", action, "portal/"+alias, fields{
		"instance_id": instance, "principal_id": "uid:1000", "reason": "", "outcome": "ok",
		"portal": alias, "policy_revision": portalPolicy,
	}, edits)
}

func (r *portalRows) activate(instance, alias string, generation int, target string) {
	r.t.Helper()
	r.broker(broker.EventPortalActivated, instance, alias, fields{
		"op": "portal.activate", "portal_generation": generation, "target_digest": target,
	})
}

func (r *portalRows) deactivate(instance, alias, outcome string) {
	r.t.Helper()
	r.broker(broker.EventPortalDeactivated, instance, alias, fields{"op": "portal.deactivate", "outcome": outcome})
}

func (r *portalRows) denyActivation(instance, alias, reason string) {
	r.t.Helper()
	r.broker(broker.EventRequestDenied, instance, alias, fields{
		"op": "portal.activate", "outcome": "denied", "reason": reason,
	})
}

func (r *portalRows) bind() {
	r.t.Helper()
	raw, err := json.Marshal(portalSubmissionStateForTest(2, portalRunID))
	if err != nil {
		r.t.Fatal(err)
	}
	r.raw(portalRunID, daemon.EventRequestPortalBound, "", string(raw))
}

func (r *portalRows) approve(generation uint64) {
	r.t.Helper()
	state := planApprovalStateForTest(portalRunID, "approve-1", "request-1", "grant-2")
	state.PortalGeneration = generation
	raw, err := json.Marshal(state)
	if err != nil {
		r.t.Fatal(err)
	}
	r.raw(portalRunID, daemon.EventPlanApproved, "", string(raw))
}

func (r *portalRows) rebound(instance string, generation int, edits fields) {
	r.t.Helper()
	r.row(portalRunID, daemon.EventExecutionPortalRebound, "", fields{
		"run_id": portalRunID, "portal": "docs", "repository_id": "portal/docs",
		"previous_generation": 2, "previous_instance_id": portalInstanceA,
		"portal_generation": generation, "instance_id": instance,
		"target_digest": portalTargetA, "policy_revision": portalPolicy,
	}, edits)
}

func (r *portalRows) intend(round int) leaf.EffectID {
	r.t.Helper()
	effectID, err := l1.EffectID(portalRunID, 1, round)
	if err != nil {
		r.t.Fatal(err)
	}
	record, err := l1.EncodeFactoryJournalEvent(schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventEffectIntended, RecordID: string(effectID),
		ContentDigest: factoryDigest(),
	}, l1.JournalEnvelope{ID: "intended", TraceID: portalRunID, Actor: "system", Timestamp: time.Now()}, "")
	if err != nil {
		r.t.Fatal(err)
	}
	r.raw(portalRunID, record.ActionType, "", record.Payload)
	return effectID
}

// approved writes the rows of a run that was approved in instance A under generation 2.
func (r *portalRows) approved() {
	r.t.Helper()
	r.activate(portalInstanceA, "docs", 2, portalTargetA)
	r.bind()
	r.approve(2)
}

func docsBinding(instance string, generation uint64) l1.RunPortalBinding {
	return l1.RunPortalBinding{
		Alias: "docs", RepositoryID: "portal/docs", Generation: generation, InstanceID: instance,
		TargetDigest: portalTargetA, PolicyRevision: portalPolicy,
	}
}

func assertBinding(t *testing.T, rows *portalRows, want l1.RunPortalBinding, wantFound bool) {
	t.Helper()
	got, found, err := rows.store.RunPortalBinding(t.Context(), portalRunID)
	if err != nil || found != wantFound || got != want {
		t.Fatalf("binding = %+v, found %t, err %v; want %+v, found %t", got, found, err, want, wantFound)
	}
}

func TestRunPortalBindingReadsDurableFacts(t *testing.T) {
	first := docsBinding(portalInstanceA, 2)
	for name, tc := range map[string]struct {
		write func(*portalRows)
		want  l1.RunPortalBinding
	}{
		"first binding": {func(r *portalRows) { r.approved() }, first},
		"same number in an earlier instance": {func(r *portalRows) {
			r.activate(portalInstanceC, "docs", 2, portalTargetB)
			r.approved()
		}, first},
		"same number in a later instance": {func(r *portalRows) {
			r.approved()
			r.activate(portalInstanceB, "docs", 2, portalTargetB)
		}, first},
		"other alias or generation before the submission": {func(r *portalRows) {
			r.activate(portalInstanceA, "docs", 2, portalTargetA)
			r.activate(portalInstanceB, "app", 2, portalTargetB)
			r.activate(portalInstanceB, "docs", 3, portalTargetB)
			r.bind()
			r.approve(2)
		}, first},
		"submission after the approval": {func(r *portalRows) {
			r.approved()
			r.activate(portalInstanceB, "docs", 2, portalTargetB)
			r.bind()
		}, first},
		"latest rebound row": {func(r *portalRows) {
			r.approved()
			r.activate(portalInstanceB, "docs", 5, portalTargetA)
			r.rebound(portalInstanceB, 5, nil)
			r.activate(portalInstanceC, "docs", 1, portalTargetA)
			r.rebound(portalInstanceC, 1, nil)
		}, docsBinding(portalInstanceC, 1)},
		"rebound row of another run": {func(r *portalRows) {
			r.approved()
			r.activate(portalInstanceB, "docs", 5, portalTargetA)
			r.row("99999999-2222-4333-8444-555555555555", daemon.EventExecutionPortalRebound, "", fields{}, nil)
		}, first},
	} {
		t.Run(name, func(t *testing.T) {
			rows := newPortalRows(t)
			tc.write(rows)
			assertBinding(t, rows, tc.want, true)
		})
	}
}

func TestRunPortalBindingRetires(t *testing.T) {
	for name, tc := range map[string]struct {
		write func(r *portalRows, instance string)
		want  bool
	}{
		"deactivation":      {func(r *portalRows, i string) { r.deactivate(i, "docs", "ok") }, true},
		"second activation": {func(r *portalRows, i string) { r.activate(i, "docs", 9, portalTargetA) }, true},
		"failed activation": {func(r *portalRows, i string) { r.denyActivation(i, "docs", "activation_failed") }, true},
		"deactivation behind other rows": {func(r *portalRows, i string) {
			r.deactivate(i, "docs", "unchanged")
			r.activate(portalInstanceC, "docs", 2, portalTargetA)
			r.deactivate(i, "docs", "ok")
		}, true},
		"no later row":           {func(*portalRows, string) {}, false},
		"unchanged deactivation": {func(r *portalRows, i string) { r.deactivate(i, "docs", "unchanged") }, false},
		"activation refused before it changed the root": {func(r *portalRows, i string) {
			r.denyActivation(i, "docs", "limit_reached")
		}, false},
		"failed grant": {func(r *portalRows, i string) {
			r.broker(broker.EventRequestDenied, i, "docs", fields{
				"op": "portal.grant.issue", "outcome": "denied", "reason": "activation_failed",
			})
		}, false},
		"rejected line without a portal": {func(r *portalRows, i string) {
			r.row("audit", broker.EventRequestDenied, "", fields{
				"instance_id": i, "principal_id": "uid:1", "reason": "bad_request", "outcome": "denied",
				"op": "portal.activate",
			}, nil)
		}, false},
		"other alias": {func(r *portalRows, i string) {
			r.deactivate(i, "app", "ok")
			r.activate(i, "app", 9, portalTargetA)
			r.denyActivation(i, "app", "activation_failed")
		}, false},
		"other instance": {func(r *portalRows, _ string) {
			r.activate(portalInstanceC, "docs", 1, portalTargetA)
			r.deactivate(portalInstanceC, "docs", "ok")
			r.denyActivation(portalInstanceC, "docs", "activation_failed")
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			rows := newPortalRows(t)
			rows.approved()
			tc.write(rows, portalInstanceA)
			want := docsBinding(portalInstanceA, 2)
			want.Retired = tc.want
			assertBinding(t, rows, want, true)
		})
	}
}

// An activation can end before the row that uses it is committed.
func TestRunPortalBindingRetiresBeforeBindingRow(t *testing.T) {
	for name, end := range map[string]func(*portalRows, string){
		"deactivation":      func(r *portalRows, i string) { r.deactivate(i, "docs", "ok") },
		"second activation": func(r *portalRows, i string) { r.activate(i, "docs", 9, portalTargetA) },
		"failed activation": func(r *portalRows, i string) { r.denyActivation(i, "docs", "activation_failed") },
	} {
		t.Run(name, func(t *testing.T) {
			submitted := newPortalRows(t)
			submitted.activate(portalInstanceA, "docs", 2, portalTargetA)
			end(submitted, portalInstanceA)
			submitted.bind()
			submitted.approve(2)
			want := docsBinding(portalInstanceA, 2)
			want.Retired = true
			assertBinding(t, submitted, want, true)

			rebound := newPortalRows(t)
			rebound.approved()
			rebound.activate(portalInstanceB, "docs", 1, portalTargetA)
			end(rebound, portalInstanceB)
			rebound.rebound(portalInstanceB, 1, nil)
			want = docsBinding(portalInstanceB, 1)
			want.Retired = true
			assertBinding(t, rebound, want, true)
		})
	}
}

func TestRunPortalBindingRefusesInvalidRows(t *testing.T) {
	activation := func(edits fields) func(*portalRows) {
		return func(r *portalRows) {
			payload := fields{"op": "portal.activate", "portal_generation": 2, "target_digest": portalTargetA}
			maps.Copy(payload, edits)
			r.broker(broker.EventPortalActivated, portalInstanceA, "docs", payload)
			r.bind()
			r.approve(2)
		}
	}
	rebound := func(edits fields) func(*portalRows) {
		return func(r *portalRows) {
			r.approved()
			r.activate(portalInstanceB, "docs", 1, portalTargetA)
			r.rebound(portalInstanceB, 1, edits)
		}
	}
	later := func(action, target, payload string) func(*portalRows) {
		return func(r *portalRows) {
			r.approved()
			r.raw("audit", action, target, payload)
		}
	}
	for name, write := range map[string]func(*portalRows){
		"no rows":       func(*portalRows) {},
		"no activation": func(r *portalRows) { r.bind(); r.approve(2) },
		"activation after the submission": func(r *portalRows) {
			r.bind()
			r.activate(portalInstanceA, "docs", 2, portalTargetA)
			r.approve(2)
		},
		"no submission": func(r *portalRows) { r.activate(portalInstanceA, "docs", 2, portalTargetA); r.approve(2) },
		"no approval":   func(r *portalRows) { r.activate(portalInstanceA, "docs", 2, portalTargetA); r.bind() },
		"approval of another generation": func(r *portalRows) {
			r.activate(portalInstanceA, "docs", 2, portalTargetA)
			r.bind()
			r.approve(3)
		},
		"activation without an instance":   activation(fields{"instance_id": ""}),
		"activation without a digest":      activation(fields{"target_digest": ""}),
		"activation without a policy":      activation(fields{"policy_revision": "revision"}),
		"activation with a refusal":        activation(fields{"outcome": "denied"}),
		"activation with another op":       activation(fields{"op": "portal.deactivate"}),
		"activation with an unknown field": activation(fields{"extra": 1}),
		"activation with another target": func(r *portalRows) {
			r.row("audit", broker.EventPortalActivated, "portal/app", fields{
				"instance_id": portalInstanceA, "principal_id": "uid:1", "reason": "", "outcome": "ok",
				"portal": "docs", "policy_revision": portalPolicy, "op": "portal.activate",
				"portal_generation": 2, "target_digest": portalTargetA,
			}, nil)
			r.bind()
			r.approve(2)
		},
		"malformed activation nearer than the match": func(r *portalRows) {
			r.activate(portalInstanceA, "docs", 2, portalTargetA)
			r.raw("audit", broker.EventPortalActivated, "portal/docs", "{")
			r.bind()
			r.approve(2)
		},
		"malformed submission": func(r *portalRows) {
			r.activate(portalInstanceA, "docs", 2, portalTargetA)
			r.raw(portalRunID, daemon.EventRequestPortalBound, "", "{")
			r.approve(2)
		},
		"later row is not JSON": later(broker.EventPortalDeactivated, "portal/docs", "{"),
		"later row has no instance": later(broker.EventPortalDeactivated, "portal/docs",
			`{"outcome":"ok","portal":"docs"}`),
		"later deactivation no portal": later(broker.EventPortalDeactivated, "", `{"instance_id":"x","outcome":"ok"}`),
		"later deactivation no outcome": later(broker.EventPortalDeactivated, "portal/docs",
			`{"instance_id":"x","portal":"docs"}`),
		"rebound of another run":                rebound(fields{"run_id": "99999999-2222-4333-8444-555555555555"}),
		"rebound with an unknown field":         rebound(fields{"extra": 1}),
		"rebound without a generation":          rebound(fields{"portal_generation": 0}),
		"rebound without a previous generation": rebound(fields{"previous_generation": 0}),
		"rebound inside one instance":           rebound(fields{"previous_instance_id": portalInstanceB}),
		"rebound of another instance":           rebound(fields{"instance_id": portalInstanceC}),
		"rebound of another target":             rebound(fields{"target_digest": portalTargetB}),
		"rebound of another policy":             rebound(fields{"policy_revision": portalTargetB}),
		"rebound of another repository":         rebound(fields{"repository_id": "portal/app"}),
		"rebound without an activation":         rebound(fields{"portal_generation": 7}),
		"rebound that is not JSON": func(r *portalRows) {
			r.approved()
			r.raw(portalRunID, daemon.EventExecutionPortalRebound, "", "{")
		},
	} {
		t.Run(name, func(t *testing.T) {
			rows := newPortalRows(t)
			write(rows)
			assertBinding(t, rows, l1.RunPortalBinding{}, false)
		})
	}
}

func TestRunPortalReadFailureIsAnError(t *testing.T) {
	rows := newPortalRows(t)
	rows.approved()
	effectID := rows.intend(1)
	reads := map[string]func(context.Context) (bool, error){
		"binding": func(ctx context.Context) (bool, error) {
			_, found, err := rows.store.RunPortalBinding(ctx, portalRunID)
			return found, err
		},
		"effect generation": func(ctx context.Context) (bool, error) {
			_, found, err := rows.store.EffectPortalGeneration(ctx, portalRunID, effectID)
			return found, err
		},
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, read := range reads {
		if found, err := read(canceled); found || !errors.Is(err, context.Canceled) {
			t.Errorf("%s canceled = %t, %v, want context.Canceled", name, found, err)
		}
	}
	if err := rows.store.Close(); err != nil {
		t.Fatal(err)
	}
	for name, read := range reads {
		if found, err := read(t.Context()); found || KindOf(err) != StoreNotJournal {
			t.Errorf("%s closed store = %t, %v, want a store error", name, found, err)
		}
	}
	if _, _, err := rows.store.RunPortalBinding(t.Context(), ""); !errors.Is(err, l1.ErrInvalidJournalInput) {
		t.Errorf("empty run error = %v, want ErrInvalidJournalInput", err)
	}
	if _, _, err := rows.store.EffectPortalGeneration(t.Context(), "other-run", effectID); !errors.Is(
		err, l1.ErrInvalidJournalInput) {
		t.Errorf("foreign effect error = %v, want ErrInvalidJournalInput", err)
	}
}

func TestEffectPortalGenerationReadsIntendedRowOrder(t *testing.T) {
	rows := newPortalRows(t)
	rows.approved()
	want := map[leaf.EffectID]uint64{rows.intend(1): 2}
	rows.activate(portalInstanceB, "docs", 3, portalTargetA)
	want[rows.intend(2)] = 2
	rows.rebound(portalInstanceB, 3, nil)
	want[rows.intend(3)] = 3
	rows.activate(portalInstanceC, "docs", 1, portalTargetA)
	rows.rebound(portalInstanceC, 1, nil)
	want[rows.intend(4)] = 1
	for effectID, generation := range want {
		got, found, err := rows.store.EffectPortalGeneration(t.Context(), portalRunID, effectID)
		if err != nil || !found || got != generation {
			t.Errorf("%s generation = %d, found %t, err %v; want %d", effectID, got, found, err, generation)
		}
	}
	missing, err := l1.EffectID(portalRunID, 1, 9)
	if err != nil {
		t.Fatal(err)
	}
	for name, effectID := range map[string]leaf.EffectID{"missing": missing, "repeated": rows.intend(1)} {
		if got, found, readErr := rows.store.EffectPortalGeneration(
			t.Context(), portalRunID, effectID); readErr != nil || found || got != 0 {
			t.Errorf("%s intent = %d, found %t, err %v; want no generation", name, got, found, readErr)
		}
	}
}

// The journal schema has no index on the action. Each query must use the trace index or a row ID range.
func TestRunPortalQueriesAvoidFullScans(t *testing.T) {
	store := createdJournal(t)
	for query, want := range map[string]string{
		runRowBeforeQuery:      "idx_activity_trace",
		activationsBeforeQuery: "INTEGER PRIMARY KEY (rowid<?)",
		activationEndsQuery:    "INTEGER PRIMARY KEY (rowid>?)",
	} {
		args := make([]any, strings.Count(query, "?"))
		for index := range args {
			args[index] = 1
		}
		var id, parent, unused int
		var detail string
		if err := store.db.QueryRowContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...).Scan(
			&id, &parent, &unused, &detail); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(detail, "SEARCH") || !strings.Contains(detail, want) {
			t.Errorf("plan of %q = %q, want a search with %q", query, detail, want)
		}
	}
}

func TestRunStepProgressReadsExportedBase(t *testing.T) {
	payload := func(commit string, edits fields) fields {
		row := fields{
			"run_id": portalRunID, "step": 1, "round": 1, "commit": commit,
			"object_format": "sha1", "entries": 1, "bytes": 5,
		}
		maps.Copy(row, edits)
		return row
	}
	older, newer := strings.Repeat("1", 40), strings.Repeat("2", 40)
	rows := newPortalRows(t)
	rows.store.SetRunSlotReader(emptyRunSlots{})
	read := func() (runBase, exported string, err error) {
		progress, err := rows.store.RunStepProgress(t.Context(), portalRunID)
		return progress.RunBase, progress.ExportedBase, err
	}
	if runBase, exported, err := read(); runBase != "" || exported != "" || err != nil {
		t.Fatalf("base without a row = %q/%q, %v", runBase, exported, err)
	}
	rows.row(portalRunID, executionExportedAction, "", payload(older, nil), nil)
	rows.row(portalRunID, executionExportedAction, "", payload(newer, nil), nil)
	if runBase, exported, err := read(); runBase != older || exported != newer || err != nil {
		t.Fatalf("base = %q/%q, %v, want earliest %s and latest %s", runBase, exported, err, older, newer)
	}
	for name, edits := range map[string]fields{
		"other run": {"run_id": "other"}, "no step": {"step": 0}, "no round": {"round": 0},
		"format": {"object_format": "sha256"}, "unknown field": {"extra": 1},
	} {
		rows.row(portalRunID, executionExportedAction, "", payload(newer, edits), nil)
		if runBase, exported, err := read(); runBase != "" || exported != "" ||
			KindOf(err) != StoreNotJournal {
			t.Errorf("%s base = %q/%q, %v, want a refusal", name, runBase, exported, err)
		}
	}
}

type emptyRunSlots struct{}

func (emptyRunSlots) EffectSlot(context.Context, leaf.RunID, int, int) (raw []byte, found bool, err error) {
	return nil, false, nil
}
