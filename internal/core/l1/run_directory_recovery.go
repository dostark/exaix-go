package l1

import (
	"context"
	"encoding/hex"
	"slices"
	"strings"
)

const (
	runPublishTempPrefix = ".publish-"
	runDigestHexLength   = 64
)

// RunRecoveryStore is a run store that can remove one file and hold the writer lock.
type RunRecoveryStore interface {
	RunStore
	// RemoveRunFile removes one file below the run root. A missing file satisfies fs.ErrNotExist.
	RemoveRunFile(ctx context.Context, name string) error
	// WithWriterLock runs fn while it holds the run writer lock and the active generation lease.
	WithWriterLock(ctx context.Context, fn func() error) error
}

// RunRecoveryResult reports what a recovery pass observed.
type RunRecoveryResult struct {
	RemovedTemps []string
	Orphans      []string
	Incomplete   []string
}

// RecoverRunContent removes only writer-owned unpublished temporaries and reports orphan objects
// and incomplete slot bindings. It never removes a completed descriptor or object.
func (d *RunDirectory) RecoverRunContent(ctx context.Context) (RunRecoveryResult, error) {
	store, ok := d.store.(RunRecoveryStore)
	if !ok {
		return RunRecoveryResult{}, &RunDirectoryError{Category: RunErrorStore}
	}
	result := RunRecoveryResult{}
	err := store.WithWriterLock(ctx, func() error {
		return d.recoverLocked(ctx, store, &result)
	})
	return result, err
}

func (d *RunDirectory) recoverLocked(
	ctx context.Context, store RunRecoveryStore, result *RunRecoveryResult,
) error {
	objects, err := d.listRunDir(ctx, store, runObjectPrefix)
	if err != nil {
		return err
	}
	referenced := map[string]bool{}
	for _, name := range objects {
		if strings.HasPrefix(name, runPublishTempPrefix) {
			if err := d.removeRecoveryFile(ctx, store, d.objectName(name)); err != nil {
				return &RunDirectoryError{Category: RunErrorStore}
			}
			result.RemovedTemps = append(result.RemovedTemps, name)
			continue
		}
		if !validRunDigest(name) {
			continue
		}
		referenced[name] = false
	}
	if err := d.recoverSlots(ctx, store, result, referenced); err != nil {
		return err
	}
	d.checkObjectBytes(ctx, store, referenced, result)
	for name, used := range referenced {
		if !used {
			result.Orphans = append(result.Orphans, name)
		}
	}
	sortRecoveryResult(result)
	return nil
}

type lockedRunRemover interface {
	RemoveRunFileLocked(ctx context.Context, name string) error
}

func (d *RunDirectory) removeRecoveryFile(ctx context.Context, store RunRecoveryStore, name string) error {
	if locked, ok := store.(lockedRunRemover); ok {
		return locked.RemoveRunFileLocked(ctx, name)
	}
	return store.RemoveRunFile(ctx, name)
}

func (d *RunDirectory) recoverSlots(
	ctx context.Context, store RunRecoveryStore, result *RunRecoveryResult, referenced map[string]bool,
) error {
	for _, kind := range []string{RunSlotPlan, RunSlotSummary, RunSlotEvidence} {
		names, err := d.listRunDir(ctx, store, runSlotPrefix+kind)
		if err != nil {
			return err
		}
		for _, name := range names {
			full := d.prefix() + runPathSeparator + runSlotPrefix + kind + runPathSeparator + name
			if strings.HasPrefix(name, runPublishTempPrefix) {
				if err := d.removeRecoveryFile(ctx, store, full); err != nil {
					return &RunDirectoryError{Category: RunErrorStore}
				}
				result.RemovedTemps = append(result.RemovedTemps, runSlotPrefix+kind+runPathSeparator+name)
				continue
			}
			d.checkSlotBinding(ctx, store, kind, name, referenced, result)
		}
	}
	return nil
}

func (d *RunDirectory) checkSlotBinding(
	ctx context.Context, store RunStore, kind, item string, referenced map[string]bool, result *RunRecoveryResult,
) {
	slot := RunSlot{Kind: kind, Item: item}
	if _, err := NewRunSlot(kind, item); err != nil {
		result.Incomplete = append(result.Incomplete, runSlotPrefix+kind+runPathSeparator+item)
		return
	}
	raw, err := store.ReadRunFile(ctx, d.slotName(slot))
	if err != nil {
		result.Incomplete = append(result.Incomplete, runSlotPrefix+kind+runPathSeparator+item)
		return
	}
	descriptor, err := decodeSlotDescriptor(raw, d.runID, slot)
	if err != nil {
		result.Incomplete = append(result.Incomplete, runSlotPrefix+kind+runPathSeparator+item)
		return
	}
	referenced[descriptor.Digest] = true
}

func (d *RunDirectory) checkObjectBytes(
	ctx context.Context, store RunStore, referenced map[string]bool, result *RunRecoveryResult,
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

func (d *RunDirectory) listRunDir(ctx context.Context, store RunStore, dir string) ([]string, error) {
	names, err := store.ListRunFiles(ctx, d.prefix()+runPathSeparator+strings.TrimSuffix(dir, runPathSeparator))
	if err != nil {
		if isMissingRunFile(err) {
			return nil, nil
		}
		return nil, &RunDirectoryError{Category: RunErrorStore}
	}
	return names, nil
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
