package daemon

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// recoveredAdmission is the verified run content of one recovered run.
type recoveredAdmission struct {
	admitted  AdmittedIngress
	directory *l1.RunDirectory
	request   schemas.FactoryRequest
	run       schemas.Run
}

type recoveredSource struct {
	directory *l1.RunDirectory
	raw       []byte
	parsed    l0.ParsedRequestFile
}

type recoveredRequestRun struct {
	request    schemas.FactoryRequest
	run        schemas.Run
	requestRaw []byte
	runRaw     []byte
}

type recoveryJournalFacts struct {
	admission l1.IngressAdmissionState
	found     bool
	events    []schemas.FactoryEvent
}

// loadRecoveredAdmission rebuilds one admission from the persisted request and run slots.
func loadRecoveredAdmission(
	ctx context.Context, journal RunJournal, runs RunDirectoryFactory, runID leaf.RunID,
) (recoveredAdmission, error) {
	source, err := readRecoveredRequestSource(ctx, runs, runID)
	if err != nil {
		return recoveredAdmission{}, err
	}
	content, err := readRecoveredRequestAndRun(ctx, source.directory, runID)
	if err != nil {
		return recoveredAdmission{}, err
	}
	facts, err := readRecoveryAdmissionJournal(ctx, journal, runID)
	if err != nil {
		return recoveredAdmission{}, err
	}
	if !recoveredAdmissionBound(source, content, facts) {
		return recoveredAdmission{}, corruptRunContent()
	}
	admitted := AdmittedIngress{
		RunID: runID, RequestID: content.request.RequestID, TraceID: string(runID),
		RequestSHA256: facts.admission.FileSHA256, IngressKey: string(facts.admission.IngressKey),
		RequestJSON: content.requestRaw, RunJSON: content.runRaw, Parsed: source.parsed,
	}
	return recoveredAdmission{
		admitted: admitted, directory: source.directory, request: content.request, run: content.run,
	}, nil
}

func readRecoveredRequestSource(
	ctx context.Context, runs RunDirectoryFactory, runID leaf.RunID,
) (recoveredSource, error) {
	directory, err := runs(runID)
	if err != nil {
		return recoveredSource{}, err
	}
	raw, err := readRevisionSlot(ctx, directory, l1.RunSlotRequest, slotRequestSource)
	if err != nil {
		return recoveredSource{}, err
	}
	if len(raw) == 0 {
		return recoveredSource{}, corruptRunContent()
	}
	if len(raw) > schemas.MaxDocumentBytes {
		return recoveredSource{}, &l1.RunDirectoryError{Category: l1.RunErrorTooLarge}
	}
	parsed, err := l0.ParseRequestFile(string(raw))
	if err != nil || parsed.Frontmatter.TraceID != string(runID) {
		return recoveredSource{}, corruptRunContent()
	}
	return recoveredSource{directory: directory, raw: raw, parsed: parsed}, nil
}

func readRecoveredRequestAndRun(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
) (recoveredRequestRun, error) {
	requestRaw, err := readRevisionSlot(ctx, directory, l1.RunSlotRequest, "ingress")
	if err != nil {
		return recoveredRequestRun{}, err
	}
	runRaw, err := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return recoveredRequestRun{}, err
	}
	request, err := schemas.DecodeFactoryRequest(requestRaw, schemas.DefaultLimits())
	if err != nil {
		return recoveredRequestRun{}, corruptRunContent()
	}
	run, err := schemas.DecodeRun(runRaw, schemas.DefaultLimits())
	if err != nil || run.RunID != runID || run.RequestID != request.RequestID {
		return recoveredRequestRun{}, corruptRunContent()
	}
	return recoveredRequestRun{
		request: request, run: run, requestRaw: requestRaw, runRaw: runRaw,
	}, nil
}

func readRecoveryAdmissionJournal(
	ctx context.Context, journal RunJournal, runID leaf.RunID,
) (recoveryJournalFacts, error) {
	admission, found, err := journal.IngressAdmissionByRun(ctx, runID)
	if err != nil {
		return recoveryJournalFacts{}, err
	}
	var events []schemas.FactoryEvent
	_, err = journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		read, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		events = read
		return nil
	})
	if err != nil {
		return recoveryJournalFacts{}, err
	}
	return recoveryJournalFacts{admission: admission, found: found, events: events}, nil
}

func recoveredAdmissionBound(
	source recoveredSource, content recoveredRequestRun, facts recoveryJournalFacts,
) bool {
	if !facts.found || facts.admission.RunID != content.run.RunID ||
		facts.admission.RequestID != content.request.RequestID ||
		facts.admission.FileSHA256 != PlanReplyDigest(source.raw) {
		return false
	}
	return verifyRunDefinitionDigest(facts.events, content.run.RunID, content.runRaw) &&
		verifyRecoveredRequest(source.parsed, content.request, content.run, facts.admission)
}

func verifyRunDefinitionDigest(
	events []schemas.FactoryEvent, runID leaf.RunID, runRaw []byte,
) bool {
	expected := PlanReplyDigest(runRaw)
	for _, event := range events {
		if event.Type != schemas.FactoryEventRunStateChanged || event.RecordID != string(runID) ||
			!event.RunState.IsSet() {
			continue
		}
		return event.RunState.Value == leaf.RunStatePlanning && event.ContentDigest == expected
	}
	return false
}

func verifyRecoveredRequest(
	parsed l0.ParsedRequestFile, request schemas.FactoryRequest,
	run schemas.Run, admission l1.IngressAdmissionState,
) bool {
	return verifyRequestIdentity(request, run, admission) &&
		verifyRequestContent(parsed, request, run) &&
		verifyRequestIngress(request, run, admission)
}

func verifyRequestIdentity(
	request schemas.FactoryRequest, run schemas.Run, admission l1.IngressAdmissionState,
) bool {
	if request.Ingress.Source == leaf.IngressCommunication {
		if admission.RequestFile == "" || admission.RequestFile != request.Ingress.SourceRef {
			return false
		}
	} else {
		filename := admission.RequestFile
		if filename == "" || !strings.HasSuffix(filename, ".md") ||
			strings.TrimSuffix(filename, ".md") != string(request.RequestID) {
			return false
		}
	}
	if request.RequestID != admission.RequestID || request.RequestID != run.RequestID {
		return false
	}
	if request.SpecificationID.IsSet() || request.PhaseID.IsSet() ||
		request.ParentRequestID.IsSet() || len(request.DependsOn) != 0 {
		return false
	}
	return request.Trust == leaf.ContentTrustUntrusted
}

func verifyRequestContent(
	parsed l0.ParsedRequestFile, request schemas.FactoryRequest, run schemas.Run,
) bool {
	if request.Deliverable != run.Deliverable || request.Objective != strings.TrimSpace(parsed.Body) {
		return false
	}
	if request.Requester.Subject != run.Requester.Subject ||
		request.Requester.Tenant.IsSet() != run.Requester.Tenant.IsSet() {
		return false
	}
	if request.Requester.Tenant.IsSet() &&
		request.Requester.Tenant.Value != run.Requester.Tenant.Value {
		return false
	}
	var includes, excludes []string
	if parsed.Frontmatter.Scope != nil {
		includes, excludes = parsed.Frontmatter.Scope.Include, parsed.Frontmatter.Scope.Exclude
	}
	return slices.Equal(request.Scope.Includes, includes) &&
		slices.Equal(request.Scope.Excludes, excludes)
}

func verifyRequestIngress(
	request schemas.FactoryRequest, run schemas.Run, admission l1.IngressAdmissionState,
) bool {
	switch request.Ingress.Source {
	case leaf.IngressLocal:
		filename := admission.RequestFile
		return request.Ingress.SourceRef == filename &&
			request.Ingress.ExternalEventID == filename &&
			request.Ingress.SenderClaim == string(run.Requester.Subject) &&
			request.Ingress.SignatureRef.IsAbsent() &&
			len(request.Ingress.ParentTraceIDs) == 0
	case leaf.IngressCommunication:
		return verifyCommunicationIngress(request, run, admission)
	default:
		return false
	}
}

func verifyCommunicationIngress(
	request schemas.FactoryRequest, run schemas.Run, admission l1.IngressAdmissionState,
) bool {
	if admission.RequestFile == "" || request.Ingress.SourceRef != admission.RequestFile ||
		request.Ingress.SignatureRef.IsSet() || len(request.Ingress.ParentTraceIDs) != 0 {
		return false
	}
	if !run.Requester.Tenant.IsSet() {
		return false
	}
	key, err := l0.DeriveIngressKey(l0.IngressIdentity{
		TenantID: run.Requester.Tenant.Value, Source: leaf.IngressCommunication,
		AdapterID: request.Ingress.SourceRef, EventID: request.Ingress.ExternalEventID,
	})
	return err == nil && key == string(admission.IngressKey)
}

// loadVerifiedRunDefinition reads the run definition slot and verifies its admission digest.
func loadVerifiedRunDefinition(
	ctx context.Context, journal RunJournal, directory *l1.RunDirectory, runID leaf.RunID,
) ([]byte, schemas.Run, error) {
	var raw []byte
	var run schemas.Run
	_, err := journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		loadedRaw, loadedRun, loadErr := loadVerifiedRunDefinitionTx(ctx, tx, directory, runID)
		if loadErr != nil {
			return loadErr
		}
		raw, run = loadedRaw, loadedRun
		return nil
	})
	if err != nil {
		return nil, schemas.Run{}, err
	}
	return raw, run, nil
}

// loadVerifiedRunDefinitionTx reads the run definition slot and verifies its admission digest inside tx.
func loadVerifiedRunDefinitionTx(
	ctx context.Context, tx l1.JournalTx, directory *l1.RunDirectory, runID leaf.RunID,
) ([]byte, schemas.Run, error) {
	raw, err := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return nil, schemas.Run{}, err
	}
	run, err := schemas.DecodeRun(raw, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return nil, schemas.Run{}, corruptRunContent()
	}
	valid, err := verifyRunDefinitionDigestTx(tx, runID, raw)
	if err != nil {
		return nil, schemas.Run{}, err
	}
	if !valid {
		return nil, schemas.Run{}, corruptRunContent()
	}
	return raw, run, nil
}

// verifyRunDefinitionDigestTx reads the run events inside tx and verifies the admission content digest.
func verifyRunDefinitionDigestTx(tx l1.JournalTx, runID leaf.RunID, runRaw []byte) (bool, error) {
	events, err := tx.RunEvents(runID)
	if err != nil {
		return false, err
	}
	return verifyRunDefinitionDigest(events, runID, runRaw), nil
}

// verifyRunDefinitionDigestJournal verifies the admission content digest through a read-only transaction.
func verifyRunDefinitionDigestJournal(
	ctx context.Context, journal RunJournal, runID leaf.RunID, runRaw []byte,
) (bool, error) {
	var valid bool
	_, err := journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		verified, verifyErr := verifyRunDefinitionDigestTx(tx, runID, runRaw)
		if verifyErr != nil {
			return verifyErr
		}
		valid = verified
		return nil
	})
	if err != nil {
		return false, err
	}
	return valid, nil
}

// RecoverPlanning resumes an interrupted planning run or pending plan revision.
func (c *PlanContinuation) RecoverPlanning(ctx context.Context, runID leaf.RunID) error {
	if c.cfg.Revisions == nil || c.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	lock := c.runLock(runID)
	lock.Lock()
	defer lock.Unlock()
	states, err := c.cfg.Revisions.PlanRevisions(ctx, runID)
	if err != nil {
		return err
	}
	highest, err := highestPlanRevision(runID, states)
	if err != nil {
		return err
	}
	events, err := c.runEvents(ctx, runID)
	if err != nil {
		return err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return err
	}
	if state != leaf.RunStatePlanning {
		return nil
	}
	pending := highest + 1
	if !planRevisionValid(pending) {
		return corruptRunContent()
	}
	feedback := ""
	if highest > 0 {
		revised, found, readErr := c.cfg.Recovery.PlanRevisedByRun(ctx, runID)
		if readErr != nil {
			return readErr
		}
		if !found || revised.PlanRevision != highest {
			return corruptRunContent()
		}
		feedback = revised.Feedback
	}
	return c.continueRevision(ctx, runID, pending, feedback)
}

// RenderPlanView re-renders the derived plan view of one admitted run deterministically and atomically.
func (c *PlanContinuation) RenderPlanView(ctx context.Context, runID leaf.RunID) error {
	if c.cfg.Revisions == nil || c.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	loaded, err := loadRecoveredAdmission(ctx, c.cfg.Journal, c.cfg.Runs, runID)
	if err != nil {
		return err
	}
	active, err := resolveActivePlan(ctx, c.cfg.Revisions, loaded.directory, runID)
	if err != nil {
		return recoveryPlanContentError(err)
	}
	plan, err := schemas.DecodePlan(active.raw, schemas.DefaultLimits())
	if err != nil {
		return corruptRunContent()
	}
	createdAt, err := c.cfg.Recovery.PlanRevisionCommittedAt(ctx, runID)
	if err != nil {
		return recoveryPlanContentError(err)
	}
	state := planViewState{
		run: loaded.run, request: loaded.request, parsed: loaded.admitted.Parsed,
		plan: plan, digest: string(active.digest),
	}
	filename, markdown, err := c.renderPlanView(ctx, loaded.admitted, state, createdAt)
	if err == nil {
		err = c.storePlanView(ctx, filename, []byte(markdown))
	}
	if err != nil {
		c.logPlanViewWriteFailed(runID, loaded.admitted.RequestID, err)
		return nil
	}
	c.cfg.Logger.Info(RecordPlanViewWritten, fieldRunID, string(runID),
		fieldRequestID, string(loaded.request.RequestID), fieldPlanDigest, string(active.digest))
	return nil
}

func recoveryPlanContentError(err error) error {
	if _, ok := runContentRefusal(err); ok {
		return err
	}
	if errors.Is(err, errPlanRevisionMissing) || errors.Is(err, errPlanRevisionCorrupt) ||
		planSlotError(err, l1.RunErrorInvalidSlot) {
		return corruptRunContent()
	}
	return err
}

func corruptRunContent() error {
	return &l1.RunDirectoryError{Category: l1.RunErrorCorrupt}
}
