package l1

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"sync"
)

const (
	// RunSlotPlan holds the plan of one run.
	RunSlotPlan = "plan"
	// RunSlotSummary holds the summary of one run.
	RunSlotSummary = "summary"
	// RunSlotEvidence holds one evidence item of one run.
	RunSlotEvidence = "evidence"
	// RunSlotEscalation holds the immutable cause and required decision of a parked run.
	RunSlotEscalation = "escalation"
	// RunSlotSpecification holds one immutable Specification revision.
	RunSlotSpecification = "specification"
	// RunSlotRequest holds the admitted request of one run.
	RunSlotRequest = "request"
	// RunSlotRun holds the admitted run definition.
	RunSlotRun = "run"
	// RunSlotGrant holds one approval grant slot of one run.
	RunSlotGrant = "grant"
	// RunSlotHeldChange holds one held-change descriptor of a quarantined attempt.
	RunSlotHeldChange = "held-change"
	// RunSlotEffect holds one round-scoped effect intent of one run.
	RunSlotEffect = "effect"
	// RunSlotSkills holds the skills that planning used in one run.
	RunSlotSkills = "skills"

	// MaxRunContentBytes is the largest content that one slot accepts.
	MaxRunContentBytes = 4 << 20

	runObjectPrefix     = "objects/"
	runSlotPrefix       = "slots/"
	runRootPrefix       = "runs/"
	runDescriptorSchema = 1
	runPathSeparator    = "/"
	runIdentityMax      = 128
	runGrantPrefix      = "grant-"
	runGrantUUIDLength  = 36
	runGrantHyphen1     = 8
	runGrantHyphen2     = 13
	runGrantHyphen3     = 18
	runGrantHyphen4     = 23

	// RunPublishCreated reports a new immutable slot.
	RunPublishCreated = "created"
	// RunPublishUnchanged reports an equal repeat with no rewrite.
	RunPublishUnchanged = "unchanged"

	// RunErrorInvalidRun reports an invalid run identity.
	RunErrorInvalidRun = "invalid_run"
	// RunErrorInvalidSlot reports an invalid slot kind or item.
	RunErrorInvalidSlot = "invalid_slot"
	// RunErrorTooLarge reports content over MaxRunContentBytes.
	RunErrorTooLarge = "too_large"
	// RunErrorConflict reports different bytes for an occupied slot.
	RunErrorConflict = "conflict"
	// RunErrorMissing reports an absent descriptor or object.
	RunErrorMissing = "missing"
	// RunErrorCorrupt reports a descriptor or object that does not verify.
	RunErrorCorrupt = "corrupt"
	// RunErrorStore reports a failed store operation.
	RunErrorStore = "store_failed"
	// RunErrorInvalidName reports a store name outside the documented runs prefix.
	RunErrorInvalidName = "invalid_name"
)

// RunStorePrefix is the documented logical prefix of every run store name.
const RunStorePrefix = "runs/"

var runIdentityPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// MapRunStoreName strips one runs prefix so a grant confined to the runs subtree sees the logical name.
func MapRunStoreName(name string) (string, error) {
	if !strings.HasPrefix(name, RunStorePrefix) {
		return "", &RunDirectoryError{Category: RunErrorInvalidName}
	}
	rest := strings.TrimPrefix(name, RunStorePrefix)
	if !validRunStoreName(rest) {
		return "", &RunDirectoryError{Category: RunErrorInvalidName}
	}
	return rest, nil
}

func validRunStoreName(rest string) bool {
	if rest == "" || strings.HasPrefix(rest, "/") || strings.HasSuffix(rest, "/") ||
		strings.Contains(rest, "//") {
		return false
	}
	for part := range strings.SplitSeq(rest, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

// RunSlot names one immutable content item of a run.
type RunSlot struct {
	Kind string
	Item string
}

// NewRunSlot validates a slot kind and item identifier.
func NewRunSlot(kind, item string) (RunSlot, error) {
	if kind == RunSlotGrant {
		if !validGrantSlotItem(item) {
			return RunSlot{}, &RunDirectoryError{Category: RunErrorInvalidSlot}
		}
		return RunSlot{Kind: kind, Item: item}, nil
	}
	if kind == RunSlotHeldChange {
		if !validUUIDHex(item) {
			return RunSlot{}, &RunDirectoryError{Category: RunErrorInvalidSlot}
		}
		return RunSlot{Kind: kind, Item: item}, nil
	}
	if kind == RunSlotPlan {
		if !validPlanSlotItem(item) {
			return RunSlot{}, &RunDirectoryError{Category: RunErrorInvalidSlot}
		}
		return RunSlot{Kind: kind, Item: item}, nil
	}
	switch kind {
	case RunSlotSummary, RunSlotEvidence, RunSlotEscalation, RunSlotSpecification,
		RunSlotRequest, RunSlotRun, RunSlotEffect, RunSlotSkills:
	default:
		return RunSlot{}, &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	if item == "" || len(item) > runIdentityMax || !runIdentityPattern.MatchString(item) {
		return RunSlot{}, &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	return RunSlot{Kind: kind, Item: item}, nil
}

func validGrantSlotItem(item string) bool {
	if !strings.HasPrefix(item, runGrantPrefix) {
		return false
	}
	return validUUIDHex(item[len(runGrantPrefix):])
}

func validUUIDHex(uuid string) bool {
	if len(uuid) != runGrantUUIDLength {
		return false
	}
	for index := range len(uuid) {
		switch index {
		case runGrantHyphen1, runGrantHyphen2, runGrantHyphen3, runGrantHyphen4:
			if uuid[index] != '-' {
				return false
			}
		default:
			char := uuid[index]
			if (char < '0' || char > '9') && (char < 'a' || char > 'f') {
				return false
			}
		}
	}
	return true
}

func isListableSlotKind(kind string) bool {
	return kind == RunSlotPlan || kind == RunSlotGrant || kind == RunSlotHeldChange || kind == RunSlotEffect
}

func isRemovableSlotKind(kind string) bool {
	return kind == RunSlotGrant || kind == RunSlotHeldChange || kind == RunSlotEffect
}

// RunStore reads, lists and writes one managed run root. The platform implements it.
type RunStore interface {
	ReadRunFile(ctx context.Context, name string) ([]byte, error)
	ListRunFiles(ctx context.Context, dir string) ([]string, error)
	WriteRunFile(ctx context.Context, name string, data []byte) error
	EnsureRunDir(ctx context.Context, dir string) error
	RemoveRunFile(ctx context.Context, name string) error
}

// RunDirectory publishes and reads immutable run content.
type RunDirectory struct {
	runID string
	store RunStore
	mu    sync.Mutex
}

// RunPublishResult is the typed outcome of one publication.
type RunPublishResult struct {
	RunID   string
	Kind    string
	Item    string
	Digest  string
	Outcome string
}

// RunDirectoryError reports a refused run operation with a bounded category.
type RunDirectoryError struct {
	Category string
}

// Error returns the category and no content or host path.
func (e *RunDirectoryError) Error() string { return "run directory: " + e.Category }

// NewRunDirectory binds one run identity to its store.
func NewRunDirectory(runID string, store RunStore) (*RunDirectory, error) {
	if runID == "" || len(runID) > runIdentityMax || !runIdentityPattern.MatchString(runID) {
		return nil, &RunDirectoryError{Category: RunErrorInvalidRun}
	}
	if store == nil {
		return nil, &RunDirectoryError{Category: RunErrorStore}
	}
	return &RunDirectory{runID: runID, store: store}, nil
}

// PublishRunContent stores complete bytes under a content digest and exposes the slot last.
// An equal repeat keeps the first bytes. Different bytes for an occupied slot are refused.
func (d *RunDirectory) PublishRunContent(
	ctx context.Context, slot RunSlot, data []byte,
) (RunPublishResult, error) {
	if _, err := NewRunSlot(slot.Kind, slot.Item); err != nil {
		return RunPublishResult{}, err
	}
	if len(data) > MaxRunContentBytes {
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorTooLarge}
	}
	digest := contentDigest(data)
	d.mu.Lock()
	defer d.mu.Unlock()
	descriptorName := d.slotName(slot)
	existing, err := d.store.ReadRunFile(ctx, descriptorName)
	if err == nil {
		descriptor, decodeErr := decodeSlotDescriptor(existing, d.runID, slot)
		if decodeErr != nil {
			return RunPublishResult{}, decodeErr
		}
		if descriptor.Digest == digest {
			return d.result(slot, digest, RunPublishUnchanged), nil
		}
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorConflict}
	}
	if !isMissingRunFile(err) {
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorStore}
	}
	objectDir := d.prefix() + runPathSeparator + strings.TrimSuffix(runObjectPrefix, runPathSeparator)
	if dirErr := d.store.EnsureRunDir(ctx, objectDir); dirErr != nil {
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorStore}
	}
	slotDir := d.prefix() + runPathSeparator + runSlotPrefix + slot.Kind
	if dirErr := d.store.EnsureRunDir(ctx, slotDir); dirErr != nil {
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorStore}
	}
	if objectErr := d.ensureObject(ctx, digest, data); objectErr != nil {
		return RunPublishResult{}, objectErr
	}
	descriptor := runSlotDescriptor{
		Version: runDescriptorSchema, RunID: d.runID, Kind: slot.Kind, Item: slot.Item,
		Digest: digest, Size: len(data),
	}
	encoded, err := json.Marshal(descriptor)
	if err != nil {
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	if writeErr := d.store.WriteRunFile(ctx, descriptorName, encoded); writeErr != nil {
		return RunPublishResult{}, &RunDirectoryError{Category: RunErrorStore}
	}
	return d.result(slot, digest, RunPublishCreated), nil
}

// ReadRunContent resolves one slot and returns its verified bytes.
func (d *RunDirectory) ReadRunContent(ctx context.Context, slot RunSlot) ([]byte, error) {
	if _, err := NewRunSlot(slot.Kind, slot.Item); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	descriptorBytes, err := d.store.ReadRunFile(ctx, d.slotName(slot))
	if err != nil {
		if isMissingRunFile(err) {
			return nil, &RunDirectoryError{Category: RunErrorMissing}
		}
		return nil, &RunDirectoryError{Category: RunErrorStore}
	}
	descriptor, err := decodeSlotDescriptor(descriptorBytes, d.runID, slot)
	if err != nil {
		return nil, err
	}
	data, err := d.store.ReadRunFile(ctx, d.objectName(descriptor.Digest))
	if err != nil {
		return nil, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	if contentDigest(data) != descriptor.Digest {
		return nil, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	return slices.Clone(data), nil
}

// ListRunContent lists valid plan, grant, held-change or effect descriptors of one run in ascending item order.
func (d *RunDirectory) ListRunContent(ctx context.Context, kind string) ([]RunSlot, error) {
	if !isListableSlotKind(kind) {
		return nil, &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	dir := d.prefix() + runPathSeparator + runSlotPrefix + kind
	names, err := d.store.ListRunFiles(ctx, dir)
	if err != nil {
		if isMissingRunFile(err) {
			return []RunSlot{}, nil
		}
		return nil, &RunDirectoryError{Category: RunErrorStore}
	}
	slots := make([]RunSlot, 0, len(names))
	for _, name := range names {
		slot, slotErr := NewRunSlot(kind, name)
		if slotErr != nil {
			continue
		}
		slots = append(slots, slot)
	}
	slices.SortFunc(slots, func(left, right RunSlot) int {
		return strings.Compare(left.Item, right.Item)
	})
	return slots, nil
}

// RemoveRunContent removes one grant, held-change or effect descriptor without removing its object bytes.
func (d *RunDirectory) RemoveRunContent(ctx context.Context, slot RunSlot) error {
	if !isRemovableSlotKind(slot.Kind) {
		return &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	if _, err := NewRunSlot(slot.Kind, slot.Item); err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.store.RemoveRunFile(ctx, d.slotName(slot))
	if err != nil && !isMissingRunFile(err) {
		return err
	}
	return nil
}

func (d *RunDirectory) ensureObject(ctx context.Context, digest string, data []byte) error {
	name := d.objectName(digest)
	existing, err := d.store.ReadRunFile(ctx, name)
	if err == nil {
		if contentDigest(existing) != digest {
			return &RunDirectoryError{Category: RunErrorCorrupt}
		}
		return nil
	}
	if !isMissingRunFile(err) {
		return &RunDirectoryError{Category: RunErrorStore}
	}
	if writeErr := d.store.WriteRunFile(ctx, name, data); writeErr != nil {
		return &RunDirectoryError{Category: RunErrorStore}
	}
	return nil
}

func (d *RunDirectory) result(slot RunSlot, digest, outcome string) RunPublishResult {
	return RunPublishResult{
		RunID: d.runID, Kind: slot.Kind, Item: slot.Item, Digest: digest, Outcome: outcome,
	}
}

func (d *RunDirectory) objectName(digest string) string {
	return d.prefix() + runPathSeparator + runObjectPrefix + digest
}

func (d *RunDirectory) slotName(slot RunSlot) string {
	return d.prefix() + runPathSeparator + runSlotPrefix + slot.Kind + runPathSeparator + slot.Item
}

func (d *RunDirectory) prefix() string { return runRootPrefix + d.runID }

type runSlotDescriptor struct {
	Version int    `json:"version"`
	RunID   string `json:"run_id"`
	Kind    string `json:"kind"`
	Item    string `json:"item"`
	Digest  string `json:"digest"`
	Size    int    `json:"size"`
}

func decodeSlotDescriptor(raw []byte, runID string, slot RunSlot) (runSlotDescriptor, error) {
	var descriptor runSlotDescriptor
	if err := json.Unmarshal(raw, &descriptor); err != nil {
		return runSlotDescriptor{}, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	if descriptor.Version != runDescriptorSchema || descriptor.RunID != runID ||
		descriptor.Kind != slot.Kind || descriptor.Item != slot.Item ||
		descriptor.Digest == "" || descriptor.Size < 0 {
		return runSlotDescriptor{}, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	return descriptor, nil
}

func contentDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func isMissingRunFile(err error) bool {
	var kinded interface{ ReadKind() string }
	return errors.As(err, &kinded) && kinded.ReadKind() == "missing"
}
