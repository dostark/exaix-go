package l1

import (
	"bytes"
	"context"
	"strconv"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	handoverFilePrefix = "handover-v"
	handoverFileSuffix = ".json"
)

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
	if err != nil || pkt.HandoverSeq != seq {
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
	if err != nil {
		return schemas.HandoverPacket{}, &RunDirectoryError{Category: RunErrorCorrupt}
	}
	return pkt, nil
}

func (d *RunDirectory) handoverFileName(seq int) string {
	return d.prefix() + runPathSeparator + handoverFilePrefix + strconv.Itoa(seq) + handoverFileSuffix
}
