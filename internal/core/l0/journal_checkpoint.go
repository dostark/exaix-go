package l0

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// CheckpointMessagePrefix starts every signed checkpoint message.
	CheckpointMessagePrefix = "exaix-journal-checkpoint-v1\n"
	// CheckpointKeyIDBytes is the number of SHA-256 bytes encoded in a key ID.
	CheckpointKeyIDBytes = 16
)

// ErrCheckpointInvalid reports a checkpoint whose signature or key identity does not verify.
var ErrCheckpointInvalid = errors.New("checkpoint_signature_invalid")

// Checkpoint is the journal.checkpoint payload.
type Checkpoint struct {
	Seq          int64       `json:"seq"`
	CoveredRowID string      `json:"covered_row_id"`
	CoveredHead  leaf.Digest `json:"covered_head"`
	KeyID        string      `json:"key_id"`
	PublicKey    []byte      `json:"public_key"`
	Signature    []byte      `json:"signature"`
}

// CheckpointPin is the exported JSON checkpoint pin.
type CheckpointPin struct {
	RowID     string      `json:"row_id"`
	Head      leaf.Digest `json:"head"`
	KeyID     string      `json:"key_id"`
	PublicKey []byte      `json:"public_key"`
	Seq       int64       `json:"seq"`
}

// CheckpointMessage returns the canonical bytes signed for a covered row.
func CheckpointMessage(coveredRowID string, coveredHead leaf.Digest) []byte {
	return []byte(CheckpointMessagePrefix + coveredRowID + "\n" + string(coveredHead))
}

// CheckpointKeyID returns the lowercase hex SHA-256 prefix of a public key.
func CheckpointKeyID(publicKey []byte) string {
	sum := sha256.Sum256(publicKey)
	return hex.EncodeToString(sum[:CheckpointKeyIDBytes])
}

// VerifyCheckpoint checks the key identity, key sizes and Ed25519 signature of one checkpoint.
func VerifyCheckpoint(c Checkpoint) error {
	if len(c.PublicKey) != ed25519.PublicKeySize || len(c.Signature) != ed25519.SignatureSize {
		return ErrCheckpointInvalid
	}
	if c.KeyID != CheckpointKeyID(c.PublicKey) {
		return ErrCheckpointInvalid
	}
	if c.CoveredRowID == "" || c.CoveredHead == "" {
		return ErrCheckpointInvalid
	}
	if _, err := leaf.ParseDigest(string(c.CoveredHead)); err != nil {
		return ErrCheckpointInvalid
	}
	if !ed25519.Verify(ed25519.PublicKey(c.PublicKey), CheckpointMessage(c.CoveredRowID, c.CoveredHead), c.Signature) {
		return ErrCheckpointInvalid
	}
	return nil
}
