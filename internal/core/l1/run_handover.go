package l1

import (
	"bytes"
	"context"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	handoverFilePrefix = "handover-v"
	handoverFileSuffix = ".json"
)

// NextHandoverSeq scans existing handover-vN.json files in the run directory and returns the next
// unused 1-based sequence number.
func (d *RunDirectory) NextHandoverSeq(ctx context.Context) (int, error) {
	if d == nil {
		return 0, &RunDirectoryError{Category: RunErrorInvalidRun}
	}
	d.mu.Lock()
	defer d.mu.Unlock()

	names, err := d.store.ListRunFiles(ctx, d.prefix())
	if err != nil {
		if isMissingRunFile(err) {
			return 1, nil
		}
		return 0, &RunDirectoryError{Category: RunErrorStore}
	}
	maxSeq := 0
	for _, name := range names {
		seq, ok := parseHandoverFileSeq(name)
		if ok && seq > maxSeq {
			maxSeq = seq
		}
	}
	return maxSeq + 1, nil
}

func parseHandoverFileSeq(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, handoverFilePrefix)
	if !ok {
		return 0, false
	}
	numStr, ok := strings.CutSuffix(rest, handoverFileSuffix)
	if !ok || numStr == "" {
		return 0, false
	}
	seq, err := strconv.Atoi(numStr)
	if err != nil || seq < 1 {
		return 0, false
	}
	return seq, true
}

// WriteHandoverPacket validates raw as a canonical HandoverPacket (<= 32 KiB) and atomically
// persists it at runs/<run-id>/handover-vN.json via the confined RunStore.
func (d *RunDirectory) WriteHandoverPacket(ctx context.Context, seq int, raw []byte) (leaf.Digest, error) {
	if d == nil || seq < 1 {
		return "", &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	if len(raw) > schemas.MaxHandoverPacketBytes {
		return "", &RunDirectoryError{Category: RunErrorTooLarge}
	}
	pkt, err := schemas.DecodeHandoverPacket(raw, schemas.DefaultLimits())
	if err != nil || pkt.RunID != d.runID || pkt.HandoverSeq != seq {
		return "", &RunDirectoryError{Category: RunErrorCorrupt}
	}
	digest := leaf.Digest(contentDigest(raw))
	name := d.handoverFileName(seq)

	d.mu.Lock()
	defer d.mu.Unlock()

	existing, readErr := d.store.ReadRunFile(ctx, name)
	if readErr == nil {
		if bytes.Equal(existing, raw) {
			return digest, nil
		}
		return "", &RunDirectoryError{Category: RunErrorConflict}
	}
	if !isMissingRunFile(readErr) {
		return "", &RunDirectoryError{Category: RunErrorStore}
	}
	if dirErr := d.store.EnsureRunDir(ctx, d.prefix()); dirErr != nil {
		return "", &RunDirectoryError{Category: RunErrorStore}
	}
	if writeErr := d.store.WriteRunFile(ctx, name, raw); writeErr != nil {
		return "", &RunDirectoryError{Category: RunErrorStore}
	}
	return digest, nil
}

// ReadHandoverPacket reads and validates runs/<run-id>/handover-vN.json from the confined RunStore.
func (d *RunDirectory) ReadHandoverPacket(ctx context.Context, seq int) (schemas.HandoverPacket, error) {
	if d == nil || seq < 1 {
		return schemas.HandoverPacket{}, &RunDirectoryError{Category: RunErrorInvalidSlot}
	}
	name := d.handoverFileName(seq)
	d.mu.Lock()
	defer d.mu.Unlock()

	raw, err := d.store.ReadRunFile(ctx, name)
	if err != nil {
		if isMissingRunFile(err) {
			return schemas.HandoverPacket{}, &RunDirectoryError{Category: RunErrorMissing}
		}
		return schemas.HandoverPacket{}, &RunDirectoryError{Category: RunErrorStore}
	}
	pkt, err := schemas.DecodeHandoverPacket(raw, schemas.DefaultLimits())
	if err != nil || pkt.RunID != d.runID || pkt.HandoverSeq != seq {
		return schemas.HandoverPacket{}, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	return pkt, nil
}

func (d *RunDirectory) handoverFileName(seq int) string {
	return d.prefix() + runPathSeparator + handoverFilePrefix + strconv.Itoa(seq) + handoverFileSuffix
}
