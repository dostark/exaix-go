package broker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	commitIdentityName  = "Exaix"
	commitIdentityEmail = "exaix@localhost"
	commitStepSep       = ": step "
	commitTitleSep      = " — "
	commitRunTrailer    = "Exaix-Run: "
	commitRequestLine   = "Exaix-Request: "
	commitPlanLine      = "Exaix-Plan: "
	commitAssistedLine  = "Assisted-by: Exaix <exaix@localhost>"
	commitFactoryPrefix = "refs/heads/factory/"
	commitHeadsPrefix   = "refs/heads/"
	commitDefaultTitle  = "Exaix plan"
	commitDateSeconds   = "2006-01-02T15:04:05Z"
	commitPreconditionN = 7
)

// Commit refusal errors.
var (
	// ErrEffectPreconditionsMismatch reports a refused precondition, tree, or ref compare-and-swap.
	ErrEffectPreconditionsMismatch = errors.New("effect_preconditions_mismatch")
	// ErrReceiptVerifierMissing reports a commit request without an intent verifier.
	ErrReceiptVerifierMissing = errors.New("receipt_verifier_missing")
	// ErrCommitFailed reports a Git commit plumbing failure before the ref update.
	ErrCommitFailed = errors.New("commit_failed")
	// ErrCommitOutcomeUnknown reports a failed ref update whose ref state could not be verified.
	ErrCommitOutcomeUnknown = errors.New("commit_outcome_unknown")
	// ErrBaseMoved reports a local CAS merge whose target ref no longer matches the expected base.
	ErrBaseMoved = errors.New("base_moved")
)

// BaseMovedError carries the expected and observed target ref values of one refused merge.
type BaseMovedError struct {
	TargetRef   string
	ExpectedOld l0.GitOID
	Observed    l0.GitOID
}

// Error returns the stable refusal reason.
func (*BaseMovedError) Error() string { return ErrBaseMoved.Error() }

// Is makes errors.Is(err, ErrBaseMoved) true.
func (*BaseMovedError) Is(target error) bool { return target == ErrBaseMoved }

// LocalMergeRequest carries the verified effect intent and CAS merge inputs of one local merge.
type LocalMergeRequest struct {
	RunID         leaf.RunID
	Portal        PortalRef
	BaseRef       string
	ExpectedBase  l0.GitOID
	Candidate     l0.GitOID
	Step          int
	Round         int
	Intent        schemas.EffectIntent
	IntentDigest  leaf.Digest
	IntentReceipt l1.EffectIntentReceipt
}

// LocalMergeResult names the advanced target ref and its candidate commit.
type LocalMergeResult struct {
	TargetRef string
	Commit    l0.GitOID
}

// IntentVerifier verifies one committed effect-intent receipt before Git work.
type IntentVerifier interface {
	VerifyEffectIntent(ctx context.Context, receipt l1.EffectIntentReceipt) error
}

// GitCommitInput carries the exact commit message, identity and pinned dates.
type GitCommitInput struct {
	TreeOID        l0.GitOID
	Parent         l0.GitOID
	Message        string
	AuthorName     string
	AuthorEmail    string
	CommitterName  string
	CommitterEmail string
	AuthorDate     string
	CommitterDate  string
}

// CommitRequest carries the exact broker commit inputs and no caller message.
type CommitRequest struct {
	RunID             leaf.RunID
	RequestID         leaf.RequestID
	Step              int
	Subject           string
	StepTitle         string
	Portal            PortalRef
	Base              l0.BaseExport
	Candidate         l0.TreeManifest
	Changes           []l0.TreeChange
	Content           TreeContent
	PinnedCommitDate  string
	TargetRef         string
	ExpectedOldCommit l0.GitOID
	PlanDigest        leaf.Digest
	PolicyRevision    string
	DecisionRef       leaf.DecisionID
	Intent            schemas.EffectIntent
	IntentDigest      leaf.Digest
	IntentReceipt     l1.EffectIntentReceipt
}

// CommitResult is the created commit and its tree OID.
type CommitResult struct {
	Commit  l0.GitOID
	TreeOID l0.GitOID
}

// CommitMessage builds the single canonical commit message and normalizes both titles to one line.
func CommitMessage(
	subject string, step int, stepTitle string, runID leaf.RunID,
	requestID leaf.RequestID, planDigest leaf.Digest,
) string {
	subject = normalizeCommitTitle(subject)
	if subject == "" {
		subject = commitDefaultTitle
	}
	stepTitle = normalizeCommitTitle(stepTitle)
	if stepTitle == "" {
		stepTitle = fmt.Sprintf("step %d", step)
	}
	var builder strings.Builder
	builder.WriteString(subject)
	builder.WriteString(commitStepSep)
	builder.WriteString(strconv.Itoa(step))
	builder.WriteString(commitTitleSep)
	builder.WriteString(stepTitle)
	builder.WriteString("\n")
	builder.WriteString(commitRunTrailer)
	builder.WriteString(string(runID))
	builder.WriteString("/")
	builder.WriteString(strconv.Itoa(step))
	builder.WriteString("\n")
	builder.WriteString(commitRequestLine)
	builder.WriteString(string(requestID))
	builder.WriteString("\n")
	builder.WriteString(commitPlanLine)
	builder.WriteString(string(planDigest))
	builder.WriteString("\n")
	builder.WriteString(commitAssistedLine)
	builder.WriteString("\n")
	return builder.String()
}

func normalizeCommitTitle(raw string) string {
	var builder strings.Builder
	pendingSpace := false
	for _, r := range raw {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || unicode.IsSpace(r) {
			pendingSpace = builder.Len() > 0
			continue
		}
		if pendingSpace {
			builder.WriteByte(' ')
			pendingSpace = false
		}
		builder.WriteRune(r)
	}
	return strings.TrimSpace(builder.String())
}

// CommitStep verifies the intent receipt, validates every precondition, and creates the exact commit.
//
//nolint:gocognit,gocyclo // Commit path verifies receipt, preconditions and Git plumbing.
func (b *Broker) CommitStep(ctx context.Context, req CommitRequest) (CommitResult, error) {
	if b == nil || b.cfg.IntentVerifier == nil {
		return CommitResult{}, ErrReceiptVerifierMissing
	}
	if err := b.cfg.IntentVerifier.VerifyEffectIntent(ctx, req.IntentReceipt); err != nil {
		return CommitResult{}, ErrEffectPreconditionsMismatch
	}
	if err := validateCommitRequestFields(req); err != nil {
		return CommitResult{}, err
	}
	format := req.Base.ObjectFormat
	if l0.ZeroGitOID(format) == "" || req.Candidate.ObjectFormat != format {
		return CommitResult{}, ErrEffectPreconditionsMismatch
	}
	candidateTree, err := l0.TreeObjectOID(req.Candidate)
	if err != nil {
		return CommitResult{}, ErrEffectPreconditionsMismatch
	}
	if preconditionErr := validateCommitPreconditions(req, format, candidateTree); preconditionErr != nil {
		return CommitResult{}, preconditionErr
	}
	if bindingErr := validateIntentBinding(req); bindingErr != nil {
		return CommitResult{}, bindingErr
	}
	git, err := b.portalGit(req.Portal)
	if err != nil {
		return CommitResult{}, err
	}
	treeEntries, err := commitTreeEntries(ctx, git, req, format)
	if err != nil {
		return CommitResult{}, err
	}
	treeOID, err := git.WriteTree(ctx, req.Portal, treeEntries)
	if err != nil {
		return CommitResult{}, commitFailure(err, ErrCommitFailed)
	}
	if treeOID != candidateTree {
		return CommitResult{}, ErrEffectPreconditionsMismatch
	}
	parent, err := commitParent(req, format)
	if err != nil {
		return CommitResult{}, err
	}
	message := CommitMessage(req.Subject, req.Step, req.StepTitle, req.RunID, req.RequestID, req.PlanDigest)
	commit, err := git.CommitTree(ctx, req.Portal, GitCommitInput{
		TreeOID: treeOID, Parent: parent, Message: message,
		AuthorName: commitIdentityName, AuthorEmail: commitIdentityEmail,
		CommitterName: commitIdentityName, CommitterEmail: commitIdentityEmail,
		AuthorDate: req.PinnedCommitDate, CommitterDate: req.PinnedCommitDate,
	})
	if err != nil {
		return CommitResult{}, commitFailure(err, ErrCommitFailed)
	}
	if refErr := git.UpdateRef(ctx, req.Portal, req.TargetRef, commit, req.ExpectedOldCommit); refErr != nil {
		if classErr := classifyCommitRefError(ctx, git, req, commit, refErr); classErr != nil {
			return CommitResult{}, classErr
		}
	}
	return CommitResult{Commit: commit, TreeOID: treeOID}, nil
}

// MergeLocal advances the run base ref from the factory branch with compare-and-swap under the
// verified effect-intent receipt. A moved target base refuses with ErrBaseMoved and changes no ref.
func (b *Broker) MergeLocal(ctx context.Context, req LocalMergeRequest) (LocalMergeResult, error) {
	if b == nil || b.cfg.IntentVerifier == nil {
		return LocalMergeResult{}, ErrReceiptVerifierMissing
	}
	if err := b.cfg.IntentVerifier.VerifyEffectIntent(ctx, req.IntentReceipt); err != nil {
		return LocalMergeResult{}, ErrEffectPreconditionsMismatch
	}
	targetRef, err := localMergeTargetRef(req.BaseRef)
	if err != nil {
		return LocalMergeResult{}, err
	}
	if fieldErr := validateLocalMergeFields(req, targetRef); fieldErr != nil {
		return LocalMergeResult{}, fieldErr
	}
	git, err := b.portalGit(req.Portal)
	if err != nil {
		return LocalMergeResult{}, err
	}
	format, err := git.ObjectFormat(ctx, req.Portal)
	if err != nil {
		return LocalMergeResult{}, err
	}
	if oidErr := validateLocalMergeOIDs(format, req); oidErr != nil {
		return LocalMergeResult{}, oidErr
	}
	candidate, err := l0.ParseGitOID(format, string(req.Candidate))
	if err != nil {
		return LocalMergeResult{}, ErrEffectPreconditionsMismatch
	}
	if intentErr := validateLocalMergeIntent(ctx, git, req, format, candidate); intentErr != nil {
		return LocalMergeResult{}, intentErr
	}
	if err := requireFactoryCommit(ctx, git, req.Portal, req.RunID, candidate); err != nil {
		return LocalMergeResult{}, err
	}
	if refErr := git.UpdateRef(ctx, req.Portal, targetRef, candidate, req.ExpectedBase); refErr != nil {
		if classErr := classifyLocalMergeRefError(ctx, git, req, targetRef, candidate, refErr); classErr != nil {
			return LocalMergeResult{}, classErr
		}
	}
	return LocalMergeResult{TargetRef: targetRef, Commit: candidate}, nil
}

func localMergeTargetRef(raw string) (string, error) {
	if raw == "" || !utf8.ValidString(raw) || strings.HasPrefix(raw, "-") ||
		strings.Contains(raw, "..") || strings.Contains(raw, "\\") {
		return "", ErrEffectPreconditionsMismatch
	}
	for _, r := range raw {
		if r <= ' ' || unicode.IsControl(r) || unicode.In(r, unicode.Cf) ||
			r == '\u2028' || r == '\u2029' || strings.ContainsRune("^~{}:?*[]", r) {
			return "", ErrEffectPreconditionsMismatch
		}
	}
	if strings.HasPrefix(raw, "refs/") {
		return raw, nil
	}
	return commitHeadsPrefix + raw, nil
}

//nolint:gocyclo // Field validation checks every request identity and portal field.
func validateLocalMergeFields(req LocalMergeRequest, targetRef string) error {
	if _, err := leaf.ParseRunID(string(req.RunID)); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	if req.Step < 1 || req.Round < 1 {
		return ErrEffectPreconditionsMismatch
	}
	if req.Portal.Alias == "" || req.Portal.Generation == 0 || req.Portal.RepositoryID == "" {
		return ErrEffectPreconditionsMismatch
	}
	if alias, ok := l0.RepositoryAlias(req.Portal.RepositoryID); !ok || alias != req.Portal.Alias {
		return ErrEffectPreconditionsMismatch
	}
	if _, err := leaf.ParseDigest(string(req.IntentReceipt.IntentDigest)); err != nil ||
		req.IntentReceipt.RunID != req.RunID {
		return ErrEffectPreconditionsMismatch
	}
	if _, err := leaf.ParseDigest(string(req.IntentDigest)); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	parsedRun, step, round, err := l1.ParseEffectID(req.IntentReceipt.EffectID)
	if err != nil || parsedRun != req.RunID || step != req.Step || round != req.Round {
		return ErrEffectPreconditionsMismatch
	}
	if !strings.HasPrefix(targetRef, "refs/") {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

//nolint:gocognit,gocyclo // Local merge binding checks the intent digest, identity and all preconditions.
func validateLocalMergeIntent(
	ctx context.Context, git PortalGit, req LocalMergeRequest, format l0.GitObjectFormat, candidate l0.GitOID,
) error {
	raw, err := schemas.EncodeEffectIntent(req.Intent)
	if err != nil {
		return ErrEffectPreconditionsMismatch
	}
	digest := digestBytes(raw)
	if digest != req.IntentDigest || req.IntentReceipt.IntentDigest != digest ||
		req.IntentReceipt.RunID != req.RunID || req.IntentReceipt.EffectID != req.Intent.EffectID ||
		req.Intent.RunID != req.RunID {
		return ErrEffectPreconditionsMismatch
	}
	if req.Intent.Kind != leaf.EffectKindRefUpdate {
		return ErrEffectPreconditionsMismatch
	}
	parsedRun, step, round, err := l1.ParseEffectID(req.Intent.EffectID)
	if err != nil || parsedRun != req.RunID || step != req.Step || round != req.Round {
		return ErrEffectPreconditionsMismatch
	}
	expectedOperation, err := l1.OperationID(parsedRun, step, round)
	if err != nil || req.Intent.OperationID != expectedOperation ||
		req.IntentReceipt.OperationID != string(expectedOperation) {
		return ErrEffectPreconditionsMismatch
	}
	values, ok := localMergePreconditions(req.Intent)
	if !ok {
		return ErrEffectPreconditionsMismatch
	}
	baseCommit, err := l0.ParseGitOID(format, values["base_commit"])
	if err != nil || baseCommit == l0.ZeroGitOID(format) {
		return ErrEffectPreconditionsMismatch
	}
	treeOID, err := l0.ParseGitOID(format, values["candidate_tree_oid"])
	if err != nil || treeOID == l0.ZeroGitOID(format) {
		return ErrEffectPreconditionsMismatch
	}
	oldRef, err := l0.ParseGitOID(format, values["expected_old_ref"])
	if err != nil {
		return ErrEffectPreconditionsMismatch
	}
	expectedBase, err := l0.ParseGitOID(format, string(req.ExpectedBase))
	if err != nil || expectedBase == l0.ZeroGitOID(format) {
		return ErrEffectPreconditionsMismatch
	}
	if bindErr := validateLocalMergeBaseBinding(
		ctx, git, req, format, baseCommit, oldRef, expectedBase,
	); bindErr != nil {
		return bindErr
	}
	if _, err := leaf.ParseDigest(values["plan_digest"]); err != nil ||
		values["portal_generation"] != strconv.FormatUint(req.Portal.Generation, 10) ||
		values["repository_id"] != string(req.Portal.RepositoryID) ||
		values["target_ref"] != commitFactoryPrefix+string(req.RunID) {
		return ErrEffectPreconditionsMismatch
	}
	actualTree, treeErr := git.TreeOIDOfCommit(ctx, req.Portal, candidate)
	if treeErr != nil {
		if errors.Is(treeErr, context.Canceled) || errors.Is(treeErr, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, treeErr)
		}
		return fmt.Errorf("%w: %w", ErrEffectPreconditionsMismatch, treeErr)
	}
	if actualTree != treeOID {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

func validateLocalMergeBaseBinding(
	ctx context.Context, git PortalGit, req LocalMergeRequest, format l0.GitObjectFormat,
	baseCommit, oldRef, expectedBase l0.GitOID,
) error {
	if req.Step == 1 && req.Round == 1 {
		if baseCommit != expectedBase || oldRef != l0.ZeroGitOID(format) {
			return ErrEffectPreconditionsMismatch
		}
		return nil
	}
	if oldRef == l0.ZeroGitOID(format) || oldRef != baseCommit {
		return ErrEffectPreconditionsMismatch
	}
	if baseCommit == expectedBase {
		return nil
	}
	ancestor, ancestorErr := git.IsAncestor(ctx, req.Portal, expectedBase, req.Candidate)
	if ancestorErr != nil {
		if errors.Is(ancestorErr, context.Canceled) || errors.Is(ancestorErr, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, ancestorErr)
		}
		return fmt.Errorf("%w: %w", ErrEffectPreconditionsMismatch, ancestorErr)
	}
	if !ancestor {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

func localMergePreconditions(intent schemas.EffectIntent) (map[string]string, bool) {
	expected := []string{
		"base_commit", "candidate_tree_oid", "expected_old_ref", "plan_digest",
		"portal_generation", "repository_id", "target_ref",
	}
	if len(intent.Preconditions) != commitPreconditionN {
		return nil, false
	}
	values := make(map[string]string, commitPreconditionN)
	for index, name := range expected {
		if intent.Preconditions[index].Name != name {
			return nil, false
		}
		values[name] = intent.Preconditions[index].Value
	}
	return values, true
}

func validateLocalMergeOIDs(format l0.GitObjectFormat, req LocalMergeRequest) error {
	if l0.ZeroGitOID(format) == "" {
		return ErrEffectPreconditionsMismatch
	}
	expected, err := l0.ParseGitOID(format, string(req.ExpectedBase))
	if err != nil || expected == l0.ZeroGitOID(format) {
		return ErrEffectPreconditionsMismatch
	}
	candidate, err := l0.ParseGitOID(format, string(req.Candidate))
	if err != nil || candidate == l0.ZeroGitOID(format) {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

func requireFactoryCommit(
	ctx context.Context, git PortalGit, ref PortalRef, runID leaf.RunID, candidate l0.GitOID,
) error {
	head, found, err := git.ReadRef(ctx, ref, commitFactoryPrefix+string(runID))
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, err)
		}
		return err
	}
	if !found || head != candidate {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

func classifyLocalMergeRefError(
	ctx context.Context, git PortalGit, req LocalMergeRequest, targetRef string,
	candidate l0.GitOID, updateErr error,
) error {
	if errors.Is(updateErr, context.Canceled) || errors.Is(updateErr, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, updateErr)
	}
	if errors.Is(updateErr, l0.ErrPortalGitConfigUnsafe) || errors.Is(updateErr, ErrPortalGitNotActive) {
		return updateErr
	}
	current, found, readErr := git.ReadRef(ctx, req.Portal, targetRef)
	if readErr != nil {
		if !errors.Is(readErr, context.Canceled) && !errors.Is(readErr, context.DeadlineExceeded) {
			readErr = updateErr
		}
		return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, readErr)
	}
	if found && current == candidate {
		return nil
	}
	if found && current != req.ExpectedBase {
		return fmt.Errorf("%w: %w", ErrEffectPreconditionsMismatch, &BaseMovedError{
			TargetRef: targetRef, ExpectedOld: req.ExpectedBase, Observed: current,
		})
	}
	return fmt.Errorf("%w: %w", ErrCommitFailed, updateErr)
}

func commitFailure(err, fallback error) error {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", fallback, err)
	}
	return fallback
}

func classifyCommitRefError(
	ctx context.Context, git PortalGit, req CommitRequest, commit l0.GitOID, updateErr error,
) error {
	if errors.Is(updateErr, context.Canceled) || errors.Is(updateErr, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, updateErr)
	}
	if errors.Is(updateErr, l0.ErrPortalGitConfigUnsafe) || errors.Is(updateErr, ErrPortalGitNotActive) {
		return updateErr
	}
	current, found, readErr := git.ReadRef(ctx, req.Portal, req.TargetRef)
	if readErr != nil {
		if errors.Is(readErr, context.Canceled) || errors.Is(readErr, context.DeadlineExceeded) {
			return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, readErr)
		}
		return fmt.Errorf("%w: %w", ErrCommitOutcomeUnknown, updateErr)
	}
	if found && current == commit {
		return nil
	}
	format := req.Base.ObjectFormat
	expectedMatch := (req.ExpectedOldCommit == l0.ZeroGitOID(format) && !found) ||
		(found && current == req.ExpectedOldCommit)
	if expectedMatch {
		return fmt.Errorf("%w: %w", ErrCommitFailed, updateErr)
	}
	return ErrEffectPreconditionsMismatch
}

func validateCommitRequestFields(req CommitRequest) error {
	if _, err := leaf.ParseRunID(string(req.RunID)); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	if _, err := leaf.ParseRequestID(string(req.RequestID)); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	if req.Step < 1 || req.PinnedCommitDate == "" {
		return ErrEffectPreconditionsMismatch
	}
	if req.Portal.Alias == "" || req.Portal.Generation == 0 || req.Portal.RepositoryID == "" {
		return ErrEffectPreconditionsMismatch
	}
	if alias, ok := l0.RepositoryAlias(req.Portal.RepositoryID); !ok || alias != req.Portal.Alias {
		return ErrEffectPreconditionsMismatch
	}
	if req.TargetRef != commitFactoryPrefix+string(req.RunID) {
		return ErrEffectPreconditionsMismatch
	}
	if _, err := leaf.ParseDigest(string(req.PlanDigest)); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	if req.PolicyRevision == "" {
		return ErrEffectPreconditionsMismatch
	}
	if _, err := leaf.ParseDecisionID(string(req.DecisionRef)); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

//nolint:gocyclo // Precondition validation checks seven named values.
func validateCommitPreconditions(
	req CommitRequest, format l0.GitObjectFormat, candidateTree l0.GitOID,
) error {
	expected := []string{
		"base_commit", "candidate_tree_oid", "expected_old_ref", "plan_digest",
		"portal_generation", "repository_id", "target_ref",
	}
	if len(req.Intent.Preconditions) != commitPreconditionN {
		return ErrEffectPreconditionsMismatch
	}
	for index, name := range expected {
		if req.Intent.Preconditions[index].Name != name {
			return ErrEffectPreconditionsMismatch
		}
	}
	values := map[string]string{}
	for _, precondition := range req.Intent.Preconditions {
		values[precondition.Name] = precondition.Value
	}
	baseCommit, err := l0.ParseGitOID(format, values["base_commit"])
	if err != nil || baseCommit == l0.ZeroGitOID(format) || baseCommit != req.Base.Commit {
		return ErrEffectPreconditionsMismatch
	}
	treeOID, err := l0.ParseGitOID(format, values["candidate_tree_oid"])
	if err != nil || treeOID == l0.ZeroGitOID(format) || treeOID != candidateTree {
		return ErrEffectPreconditionsMismatch
	}
	oldRef, err := l0.ParseGitOID(format, values["expected_old_ref"])
	if err != nil || oldRef != req.ExpectedOldCommit {
		return ErrEffectPreconditionsMismatch
	}
	if values["plan_digest"] != string(req.PlanDigest) ||
		values["portal_generation"] != strconv.FormatUint(req.Portal.Generation, 10) ||
		values["repository_id"] != string(req.Portal.RepositoryID) ||
		values["target_ref"] != req.TargetRef {
		return ErrEffectPreconditionsMismatch
	}
	if _, err := leaf.ParseDigest(values["plan_digest"]); err != nil {
		return ErrEffectPreconditionsMismatch
	}
	return nil
}

//nolint:gocyclo // Intent binding checks every request field and digest.
func validateIntentBinding(req CommitRequest) error {
	raw, err := schemas.EncodeEffectIntent(req.Intent)
	if err != nil {
		return ErrEffectPreconditionsMismatch
	}
	digest := digestBytes(raw)
	if digest != req.IntentDigest || req.IntentReceipt.IntentDigest != digest ||
		req.IntentReceipt.RunID != req.RunID || req.IntentReceipt.EffectID != req.Intent.EffectID ||
		req.Intent.RunID != req.RunID {
		return ErrEffectPreconditionsMismatch
	}
	if req.Intent.Kind != leaf.EffectKindRefUpdate {
		return ErrEffectPreconditionsMismatch
	}
	parsedRun, step, round, err := l1.ParseEffectID(req.Intent.EffectID)
	if err != nil || parsedRun != req.RunID || step != req.Step {
		return ErrEffectPreconditionsMismatch
	}
	expectedOperation, err := l1.OperationID(parsedRun, step, round)
	if err != nil || req.Intent.OperationID != expectedOperation ||
		req.IntentReceipt.OperationID != string(expectedOperation) {
		return ErrEffectPreconditionsMismatch
	}
	if req.Intent.PinnedCommitDate.IsSet() && req.Intent.PinnedCommitDate.Value != req.PinnedCommitDate {
		return ErrEffectPreconditionsMismatch
	}
	if req.Intent.PinnedCommitDate.IsSet() {
		if _, err := time.Parse(commitDateSeconds, req.PinnedCommitDate); err != nil {
			return ErrEffectPreconditionsMismatch
		}
	}
	return nil
}

func commitParent(req CommitRequest, format l0.GitObjectFormat) (l0.GitOID, error) {
	zero := l0.ZeroGitOID(format)
	if req.Step == 1 && req.ExpectedOldCommit == zero {
		if req.Base.Commit == zero {
			return "", ErrEffectPreconditionsMismatch
		}
		return req.Base.Commit, nil
	}
	if req.ExpectedOldCommit == zero {
		return "", ErrEffectPreconditionsMismatch
	}
	return req.ExpectedOldCommit, nil
}

//nolint:gocognit // Tree entry build checks every change and content error.
func commitTreeEntries(
	ctx context.Context, git PortalGit, req CommitRequest, format l0.GitObjectFormat,
) ([]l0.GitTreeEntry, error) {
	changeOps := make(map[string]l0.TreeChangeOp, len(req.Changes))
	for _, change := range req.Changes {
		changeOps[change.Path] = change.Op
	}
	entries := make([]l0.GitTreeEntry, 0, len(req.Candidate.Entries))
	for _, entry := range req.Candidate.Entries {
		if entry.Kind == l0.TreeEntryKindDir {
			continue
		}
		oid := entry.GitOID
		op, changed := changeOps[entry.Path]
		if changed && op != l0.TreeChangeDelete {
			if req.Content == nil {
				return nil, ErrCommitFailed
			}
			hashed, err := hashCandidateEntry(ctx, git, req, entry)
			if err != nil {
				return nil, err
			}
			if hashed != entry.GitOID {
				return nil, ErrEffectPreconditionsMismatch
			}
			oid = hashed
		}
		parsed, err := l0.ParseGitOID(format, string(oid))
		if err != nil || parsed == l0.ZeroGitOID(format) {
			return nil, ErrEffectPreconditionsMismatch
		}
		entries = append(entries, l0.GitTreeEntry{
			Path: entry.Path, Mode: entry.Mode, Kind: entry.Kind, GitOID: parsed,
		})
	}
	return entries, nil
}

func hashCandidateEntry(
	ctx context.Context, git PortalGit, req CommitRequest, entry l0.TreeEntry,
) (l0.GitOID, error) {
	reader, err := req.Content.Open(ctx, entry)
	if err != nil {
		return "", commitFailure(err, ErrCommitFailed)
	}
	hashed, hashErr := git.HashBlob(ctx, req.Portal, entry.Size, reader)
	closeErr := reader.Close()
	if hashErr != nil {
		return "", commitFailure(hashErr, ErrCommitFailed)
	}
	if closeErr != nil {
		return "", commitFailure(closeErr, ErrCommitFailed)
	}
	return hashed, nil
}
