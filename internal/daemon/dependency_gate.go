package daemon

import (
	"context"
	"encoding/json"
	"strconv"
	"sync"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// DependencyGateConfig carries the trusted dependencies of the dependency approval gate.
type DependencyGateConfig struct {
	ExecutionRuntime
	Parks      *ParkWriter
	Events     l1.RunStateReader
	Config     func() PlanningConfigSnapshot
	OwnerUID   uint32
	Prefetcher DependencyPrefetcher
	Manifests  DependencyManifestReader
}

// DependencyGate parks needs_dependency runs and resumes them after one approved host prefetch.
type DependencyGate struct {
	cfg       DependencyGateConfig
	mu        sync.Mutex
	approveMu sync.Mutex
	pending   map[leaf.RunID]*dependencyPending
}

type dependencyPending struct {
	step           int
	toolchain      l0.Toolchain
	workDir        string
	depsDir        string
	classification leaf.DataClassification
	taint          DependencyTaint
	decision       chan bool
}

// NewDependencyGate validates the gate dependencies.
func NewDependencyGate(cfg DependencyGateConfig) (*DependencyGate, error) {
	if !cfg.valid(true) || cfg.Parks == nil || cfg.Events == nil || cfg.Config == nil ||
		cfg.Prefetcher == nil || cfg.Manifests == nil {
		return nil, ErrInvalidStartup
	}
	cfg.ExecutionRuntime = cfg.withDefaultLogger()
	return &DependencyGate{cfg: cfg, pending: map[leaf.RunID]*dependencyPending{}}, nil
}

// Handle authorizes the owner peer and dispatches one dependency approval request.
func (g *DependencyGate) Handle(ctx context.Context, req ControlRequest) ControlResponse {
	if g == nil || req.Peer.UID != g.cfg.OwnerUID {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonUnauthorized}
	}
	if req.Op != ControlOpDependencyApprove {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonBadRequest}
	}
	runID, err := leaf.ParseRunID(string(req.RunID))
	if err != nil {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonBadRequest}
	}
	toolchain, ok := parseDependencyToolchain(req.Toolchain)
	if !ok {
		return ControlResponse{Version: ControlProtocolVersion, Reason: ControlReasonBadRequest}
	}
	if err := g.approve(ctx, runID, toolchain, req.Peer.UID); err != nil {
		return ControlResponse{Version: ControlProtocolVersion, Reason: dependencyReason(err)}
	}
	return ControlResponse{Version: ControlProtocolVersion, OK: true, TraceID: string(runID)}
}

// AwaitApproval parks one run for needs_dependency and waits for its single-use approval.
func (g *DependencyGate) AwaitApproval(ctx context.Context, req DependencyRequest) (bool, error) {
	decision, err := g.startApproval(ctx, req)
	if err != nil {
		return false, err
	}
	return g.waitApproval(ctx, req.RunID, decision)
}

// startApproval registers one pending dependency request and parks the run for owner approval.
func (g *DependencyGate) startApproval(ctx context.Context, req DependencyRequest) (chan bool, error) {
	if g == nil || !validDependencyRequest(req) {
		return nil, errDependencyNotPending
	}
	decision := make(chan bool, 1)
	g.mu.Lock()
	if _, exists := g.pending[req.RunID]; exists {
		g.mu.Unlock()
		return nil, errDependencyNotPending
	}
	g.pending[req.RunID] = &dependencyPending{
		step: req.Step, toolchain: req.Toolchain, workDir: req.WorkDir, depsDir: req.DepsDir,
		classification: req.Classification, taint: req.Taint, decision: decision,
	}
	g.mu.Unlock()
	if err := g.parkForApproval(ctx, req); err != nil {
		g.removePending(req.RunID, decision)
		return nil, err
	}
	return decision, nil
}

func (g *DependencyGate) parkForApproval(ctx context.Context, req DependencyRequest) error {
	if err := g.cfg.Parks.ParkStepRun(
		ctx, req.RunID, parkReasonNeedsDependency, schemas.ApprovalGrant{}, nil,
	); err != nil {
		return err
	}
	payload := needsDependencyParkedPayload{
		RunID: req.RunID, TraceID: req.TraceID,
		Reason: parkReasonNeedsDependency, Toolchain: string(req.Toolchain),
	}
	if err := appendRunCommandRow(
		ctx, g.cfg.ExecutionRuntime, req.TraceID, EventNeedsDependencyParked, payload,
	); err != nil {
		return err
	}
	g.cfg.Logger.Warn(EventNeedsDependencyParked,
		fieldRunID, string(req.RunID), fieldTraceIDValue, req.TraceID,
		fieldReasonCode, parkReasonNeedsDependency, fieldToolchain, string(req.Toolchain))
	return nil
}

func (g *DependencyGate) waitApproval(ctx context.Context, runID leaf.RunID, decision chan bool) (bool, error) {
	defer g.removePending(runID, decision)
	select {
	case approved := <-decision:
		return approved, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func (g *DependencyGate) removePending(runID leaf.RunID, decision chan bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	pending, ok := g.pending[runID]
	if ok && pending.decision == decision {
		delete(g.pending, runID)
	}
}

func (g *DependencyGate) pendingFor(runID leaf.RunID) (*dependencyPending, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	pending, ok := g.pending[runID]
	return pending, ok
}

func (g *DependencyGate) approve(
	ctx context.Context, runID leaf.RunID, toolchain l0.Toolchain, uid uint32,
) error {
	g.approveMu.Lock()
	defer g.approveMu.Unlock()
	pending, ok := g.pendingFor(runID)
	if !ok || pending.toolchain != toolchain {
		return errDependencyNotPending
	}
	if pending.taint == DependencyTaintLocalOnly {
		return errDependencyLocalOnly
	}
	if err := g.checkParked(ctx, runID); err != nil {
		return err
	}
	if err := g.checkManifests(ctx, pending.workDir); err != nil {
		return err
	}
	registry, err := g.authorizeEgress(ctx, runID, toolchain, pending.classification)
	if err != nil {
		return err
	}
	if err := g.commitApproval(ctx, runID, pending.step, toolchain, uid); err != nil {
		return err
	}
	if _, prefetchErr := g.cfg.Prefetcher.Prefetch(ctx, DependencyPrefetchRequest{
		Toolchain: toolchain, WorkDir: pending.workDir, DepsDir: pending.depsDir, Registry: registry,
	}); prefetchErr != nil {
		signalPendingDecision(pending.decision, false)
		return errDependencyPrefetchFailed
	}
	signalPendingDecision(pending.decision, true)
	return nil
}

func signalPendingDecision(decision chan bool, approved bool) {
	select {
	case decision <- approved:
	default:
	}
}

func (g *DependencyGate) checkParked(ctx context.Context, runID leaf.RunID) error {
	events, err := g.cfg.Events.RunEvents(ctx, runID)
	if err != nil {
		return err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil || state != leaf.RunStateParked {
		return errDependencyNotPending
	}
	expectedEscalation := deterministicEscalationID(runID, parkReasonNeedsDependency)
	if latestParkEscalationID(events, runID) != expectedEscalation {
		return errDependencyNotPending
	}
	directory, err := g.cfg.Runs(runID)
	if err != nil {
		return errDependencyNotPending
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEscalation, expectedEscalation)
	if err != nil {
		return errDependencyNotPending
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return errDependencyNotPending
	}
	escalation, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
	if err != nil || escalation.RunID != runID || escalation.Context != parkReasonNeedsDependency ||
		escalation.Kind != leaf.EscalationKindBlocked {
		return errDependencyNotPending
	}
	return nil
}

func (g *DependencyGate) checkManifests(ctx context.Context, workDir string) error {
	manifests, err := g.cfg.Manifests.ReadDependencyManifests(ctx, workDir)
	if err != nil {
		return errDependencyManifestRefuse
	}
	for _, manifest := range manifests {
		if manifest.Name == "" || len(manifest.Content) > MaxDependencyManifestBytes {
			return errDependencyManifestRefuse
		}
		if err := l0.CheckManifestEscape(manifest.Name, string(manifest.Content)); err != nil {
			return err
		}
	}
	return nil
}

func (g *DependencyGate) authorizeEgress(
	ctx context.Context, runID leaf.RunID, toolchain l0.Toolchain,
	classification leaf.DataClassification,
) (broker.EgressDestinationBinding, error) {
	if err := ctx.Err(); err != nil {
		return broker.EgressDestinationBinding{}, err
	}
	origin, ok := l0.DependencyRegistryOrigin(toolchain)
	if !ok {
		return broker.EgressDestinationBinding{}, errDependencyEgressDenied
	}
	snapshot := g.cfg.Config()
	var allowNet []string
	if snapshot.Config.System.HasAllowNet {
		allowNet = snapshot.Config.System.AllowNet
	}
	binding, decision := broker.AuthorizeDestinationEgress(
		snapshot.Config.Security.Egress, allowNet, broker.EgressDestinationRequest{
			AttemptID: "dependency-" + string(runID), TraceID: string(runID),
			ConfigGeneration: snapshot.Generation, Origin: origin,
			Purpose: leaf.EgressPurposeGeneration, Classification: classification,
			Ordinal: 1, Body: []byte("dependency-prefetch:" + string(toolchain)),
		},
	)
	if !decision.Allowed || !binding.Valid() {
		return broker.EgressDestinationBinding{}, errDependencyEgressDenied
	}
	return binding, nil
}

func (g *DependencyGate) commitApproval(
	ctx context.Context, runID leaf.RunID, step int, toolchain l0.Toolchain, uid uint32,
) error {
	runDigest, err := g.runDefinitionDigest(ctx, runID)
	if err != nil {
		return err
	}
	_, err = g.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		return g.applyApprovalTx(tx, runID, step, runDigest, toolchain, uid)
	})
	if err != nil {
		return err
	}
	g.cfg.Logger.Info(EventDependencyApproved,
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldToolchain, string(toolchain))
	return nil
}

func (g *DependencyGate) runDefinitionDigest(ctx context.Context, runID leaf.RunID) (leaf.Digest, error) {
	directory, err := g.cfg.Runs(runID)
	if err != nil {
		return "", errDependencyNotPending
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return "", errDependencyNotPending
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return "", errDependencyNotPending
	}
	return PlanReplyDigest(raw), nil
}

func (g *DependencyGate) applyApprovalTx(
	tx l1.JournalTx, runID leaf.RunID, step int, runDigest leaf.Digest,
	toolchain l0.Toolchain, uid uint32,
) error {
	events, err := tx.RunEvents(runID)
	if err != nil {
		return err
	}
	if reason := verifyParkedForDependency(runID, events); reason != nil {
		return reason
	}
	occurrence := dependencyParkOccurrence(events, runID)
	if occurrence < 1 {
		return errDependencyNotPending
	}
	grantID := dependencyGrantID(runID, step, toolchain, occurrence)
	if dependencyGrantRecorded(events, grantID) {
		return errDependencyAlreadyGranted
	}
	runEvent, err := l0.TransitionRunState(runID, runDigest, events, leaf.RunStateExecuting)
	if err != nil {
		return err
	}
	entries, err := g.approvalEntries(runID, approvalGrantEvents(grantID, runDigest, runEvent)...)
	if err != nil {
		return err
	}
	if appendErr := tx.AppendFactoryEvents(runID, entries); appendErr != nil {
		return appendErr
	}
	input, err := g.approvalRow(runID, grantID, toolchain, uid)
	if err != nil {
		return err
	}
	return tx.AppendInputs([]l1.JournalInput{input})
}

func verifyParkedForDependency(runID leaf.RunID, events []schemas.FactoryEvent) error {
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return err
	}
	if state != leaf.RunStateParked ||
		latestParkEscalationID(events, runID) != deterministicEscalationID(runID, parkReasonNeedsDependency) {
		return errDependencyNotPending
	}
	return nil
}

func approvalGrantEvents(
	grantID string, runDigest leaf.Digest, runEvent schemas.FactoryEvent,
) []schemas.FactoryEvent {
	approved := schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged, RecordID: grantID,
		ContentDigest: runDigest, GrantState: schemas.Set(leaf.ApprovalGrantApproved),
	}
	consumed := approved
	consumed.GrantState = schemas.Set(leaf.ApprovalGrantConsumed)
	return []schemas.FactoryEvent{approved, consumed, runEvent}
}

func (g *DependencyGate) approvalEntries(
	runID leaf.RunID, events ...schemas.FactoryEvent,
) ([]l1.FactoryJournalEntry, error) {
	entries := make([]l1.FactoryJournalEntry, 0, len(events))
	for _, event := range events {
		id, err := g.cfg.NewID()
		if err != nil {
			return nil, err
		}
		entries = append(entries, l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: daemonActor, Timestamp: g.cfg.Clock(),
			},
			Event: event,
		})
	}
	return entries, nil
}

func (g *DependencyGate) approvalRow(
	runID leaf.RunID, grantID string, toolchain l0.Toolchain, uid uint32,
) (l1.JournalInput, error) {
	id, err := g.cfg.NewID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	raw, err := json.Marshal(dependencyApprovedPayload{
		RunID: runID, TraceID: string(runID), GrantID: grantID, Toolchain: string(toolchain),
		ApprovedBy: "uid:" + strconv.FormatUint(uint64(uid), 10), Outcome: "approved",
	})
	if err != nil {
		return l1.JournalInput{}, err
	}
	return l1.JournalInput{
		ID: id, TraceID: string(runID), Actor: daemonActor,
		ActionType: EventDependencyApproved, Payload: raw, Timestamp: g.cfg.Clock(),
	}, nil
}
