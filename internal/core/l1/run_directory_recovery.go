package l1

import (
	"context"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/platform"
)

const runDigestHexLength = 64

// RunRecoveryStore holds the writer lock and the active generation lease for a recovery pass.
type RunRecoveryStore interface {
	WithWriterLock(ctx context.Context, fn func(context.Context, platform.RunRecoveryFiles) error) error
}

// RunRecoveryReference binds a journal release to its slot and content digest.
type RunRecoveryReference struct {
	Slot   RunSlot
	Digest string
}

// RunRecoveryJournal reads the durable release references for one run.
type RunRecoveryJournal interface {
	RunReferences(ctx context.Context, runID string) ([]RunRecoveryReference, error)
}

// RunRecoveryResult reports what a recovery pass observed.
type RunRecoveryResult struct {
	RemovedTemps      []string
	Orphans           []string
	Incomplete        []string
	IncompleteJournal []RunSlot
}

// RecoverRunContent removes only writer-owned unpublished temporaries and reports orphan objects
// and incomplete slot bindings. A journal checks slot releases when supplied.
func (d *RunDirectory) RecoverRunContent(ctx context.Context, journal RunRecoveryJournal) (RunRecoveryResult, error) {
	store, ok := d.store.(RunRecoveryStore)
	if !ok {
		return RunRecoveryResult{}, &RunDirectoryError{Category: RunErrorStore}
	}
	result := RunRecoveryResult{}
	err := store.WithWriterLock(ctx, func(recoveryCtx context.Context, files platform.RunRecoveryFiles) error {
		if err := d.recoverLocked(recoveryCtx, files, &result, journal); err != nil {
			return err
		}
		return recoveryCtx.Err()
	})
	return result, err
}

func (d *RunDirectory) recoverLocked(
	ctx context.Context, store platform.RunRecoveryFiles, result *RunRecoveryResult, journal RunRecoveryJournal,
) error {
	referenced, err := d.recoverObjects(ctx, store, result)
	if err != nil {
		return err
	}
	slots, err := d.recoverSlots(ctx, store, result)
	if err != nil {
		return err
	}
	for _, digest := range slots {
		referenced[digest] = true
	}
	d.checkObjectBytes(ctx, store, referenced, result)
	if journal != nil {
		if err := d.checkJournalReferences(ctx, journal, slots, result); err != nil {
			return err
		}
	}
	for name, used := range referenced {
		if !used {
			result.Orphans = append(result.Orphans, name)
		}
	}
	sortRecoveryResult(result)
	return nil
}

func (d *RunDirectory) recoverObjects(
	ctx context.Context, store platform.RunRecoveryFiles, result *RunRecoveryResult,
) (map[string]bool, error) {
	objects, err := d.listRunDir(ctx, store, runObjectPrefix)
	if err != nil {
		return nil, err
	}
	referenced := map[string]bool{}
	for _, name := range objects {
		if platform.IsPublishTemp(name) {
			if removeErr := store.RemoveRunTemp(ctx, d.objectName(name)); removeErr != nil {
				return nil, runRecoveryError(ctx)
			}
			result.RemovedTemps = append(result.RemovedTemps, name)
			continue
		}
		if !validRunDigest(name) {
			continue
		}
		referenced[name] = false
	}
	return referenced, nil
}

func (d *RunDirectory) recoverSlots(
	ctx context.Context, store platform.RunRecoveryFiles, result *RunRecoveryResult,
) (map[RunSlot]string, error) {
	slots := map[RunSlot]string{}
	for _, kind := range []string{
		RunSlotPlan, RunSlotSummary, RunSlotEvidence, RunSlotEscalation, RunSlotSpecification,
		RunSlotRequest, RunSlotRun, RunSlotGrant, RunSlotHeldChange, RunSlotEffect,
	} {
		names, err := d.listRunDir(ctx, store, runSlotPrefix+kind)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			full := d.prefix() + runPathSeparator + runSlotPrefix + kind + runPathSeparator + name
			if platform.IsPublishTemp(name) {
				if err := store.RemoveRunTemp(ctx, full); err != nil {
					return nil, runRecoveryError(ctx)
				}
				result.RemovedTemps = append(result.RemovedTemps, runSlotPrefix+kind+runPathSeparator+name)
				continue
			}
			d.checkSlotBinding(ctx, store, RunSlot{Kind: kind, Item: name}, slots, result)
		}
	}
	return slots, nil
}

func (d *RunDirectory) checkSlotBinding(
	ctx context.Context, store platform.RunRecoveryFiles, slot RunSlot,
	slots map[RunSlot]string, result *RunRecoveryResult,
) {
	digest, err := d.readRecoverySlot(ctx, store, slot)
	if err != nil {
		result.Incomplete = append(result.Incomplete, runSlotPrefix+slot.Kind+runPathSeparator+slot.Item)
		return
	}
	slots[slot] = digest
}

func (d *RunDirectory) readRecoverySlot(
	ctx context.Context, store platform.RunRecoveryFiles, slot RunSlot,
) (string, error) {
	if _, err := NewRunSlot(slot.Kind, slot.Item); err != nil {
		return "", err
	}
	raw, err := store.ReadRunFile(ctx, d.slotName(slot))
	if err != nil {
		return "", err
	}
	descriptor, err := decodeSlotDescriptor(raw, d.runID, slot)
	if err != nil || !validRunDigest(descriptor.Digest) {
		return "", &RunDirectoryError{Category: RunErrorCorrupt}
	}
	return descriptor.Digest, nil
}

func (d *RunDirectory) checkJournalReferences(
	ctx context.Context, journal RunRecoveryJournal, slots map[RunSlot]string, result *RunRecoveryResult,
) error {
	references, err := journal.RunReferences(ctx, d.runID)
	if err != nil {
		return fmt.Errorf("read run journal references: %w", err)
	}
	complete := map[RunSlot]bool{}
	incomplete := map[RunSlot]bool{}
	for _, ref := range references {
		recordJournalReference(ref, slots, complete, incomplete)
	}
	for slot := range slots {
		markUnreferencedSlot(slot, complete, incomplete)
	}
	for slot := range incomplete {
		result.IncompleteJournal = append(result.IncompleteJournal, slot)
	}
	slices.SortFunc(result.IncompleteJournal, func(a, b RunSlot) int {
		if a.Kind == b.Kind {
			return strings.Compare(a.Item, b.Item)
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	return nil
}

func recordJournalReference(
	ref RunRecoveryReference, slots map[RunSlot]string,
	complete, incomplete map[RunSlot]bool,
) {
	if isJournalExcludedSlotKind(ref.Slot.Kind) {
		return
	}
	if digest, found := slots[ref.Slot]; found && digest == ref.Digest {
		complete[ref.Slot] = true
		return
	}
	incomplete[ref.Slot] = true
}

func markUnreferencedSlot(slot RunSlot, complete, incomplete map[RunSlot]bool) {
	if isJournalExcludedSlotKind(slot.Kind) {
		return
	}
	if !complete[slot] {
		incomplete[slot] = true
	}
}

func isJournalExcludedSlotKind(kind string) bool {
	return kind == RunSlotGrant || kind == RunSlotHeldChange || kind == RunSlotEffect
}

func (d *RunDirectory) checkObjectBytes(
	ctx context.Context, store platform.RunRecoveryFiles, referenced map[string]bool, result *RunRecoveryResult,
) {
	for digest, used := range referenced {
		if !used {
			continue
		}
		data, err := store.ReadRunFile(ctx, d.objectName(digest))
		if err != nil || contentDigest(data) != digest {
			result.Incomplete = append(result.Incomplete, runObjectPrefix+digest)
		}
	}
}

func (d *RunDirectory) listRunDir(ctx context.Context, store platform.RunRecoveryFiles, dir string) ([]string, error) {
	names, err := store.ListRunFiles(ctx, d.prefix()+runPathSeparator+strings.TrimSuffix(dir, runPathSeparator))
	if err != nil {
		if isMissingRunFile(err) {
			return nil, nil
		}
		return nil, runRecoveryError(ctx)
	}
	return names, nil
}

func runRecoveryError(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return &RunDirectoryError{Category: RunErrorStore}
}

func validRunDigest(name string) bool {
	if len(name) != runDigestHexLength {
		return false
	}
	_, err := hex.DecodeString(name)
	return err == nil
}

func sortRecoveryResult(result *RunRecoveryResult) {
	result.RemovedTemps = sortedUnique(result.RemovedTemps)
	result.Orphans = sortedUnique(result.Orphans)
	result.Incomplete = sortedUnique(result.Incomplete)
}

func sortedUnique(items []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		if !seen[item] {
			seen[item] = true
			out = append(out, item)
		}
	}
	slices.Sort(out)
	return out
}
