package l0

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func checkpointTestSigner(seed byte) (ed25519.PublicKey, ed25519.PrivateKey) {
	raw := bytes.Repeat([]byte{seed}, ed25519.SeedSize)
	private := ed25519.NewKeyFromSeed(raw)
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		panic("ed25519 private key returned another public type")
	}
	return public, private
}

func checkpointTestValue(seed byte, rowID string, head leaf.Digest) Checkpoint {
	public, private := checkpointTestSigner(seed)
	return Checkpoint{
		Seq: 7, CoveredRowID: rowID, CoveredHead: head,
		KeyID: CheckpointKeyID(public), PublicKey: append([]byte(nil), public...),
		Signature: ed25519.Sign(private, CheckpointMessage(rowID, head)),
	}
}

func TestCheckpointMessageIsCanonical(t *testing.T) {
	head := leaf.Digest(strings.Repeat("a", 64))
	got := string(CheckpointMessage("row-uuid-1", head))
	want := "exaix-journal-checkpoint-v1\nrow-uuid-1\n" + string(head)
	if got != want {
		t.Fatalf("CheckpointMessage = %q, want %q", got, want)
	}
	public, _ := checkpointTestSigner(1)
	sum := sha256.Sum256(public)
	wantKeyID := hex.EncodeToString(sum[:CheckpointKeyIDBytes])
	if CheckpointKeyID(public) != wantKeyID {
		t.Fatalf("CheckpointKeyID = %q, want %q", CheckpointKeyID(public), wantKeyID)
	}
	if len(CheckpointKeyID(public)) != CheckpointKeyIDBytes*2 {
		t.Fatalf("CheckpointKeyID length = %d", len(CheckpointKeyID(public)))
	}
}

func TestVerifyCheckpointRejectsTampering(t *testing.T) {
	head := leaf.Digest(strings.Repeat("b", 64))
	valid := checkpointTestValue(2, "row-uuid-2", head)
	if err := VerifyCheckpoint(valid); err != nil {
		t.Fatalf("VerifyCheckpoint(valid) = %v", err)
	}
	otherPublic, otherPrivate := checkpointTestSigner(3)
	cases := map[string]func(*Checkpoint){
		"covered row id changed": func(c *Checkpoint) { c.CoveredRowID = "row-uuid-3" },
		"covered head changed":   func(c *Checkpoint) { c.CoveredHead = leaf.Digest(strings.Repeat("c", 64)) },
		"signature changed":      func(c *Checkpoint) { c.Signature[0] ^= 0xff },
		"signature truncated":    func(c *Checkpoint) { c.Signature = c.Signature[:len(c.Signature)-1] },
		"public key changed": func(c *Checkpoint) {
			c.PublicKey = append([]byte(nil), otherPublic...)
			c.KeyID = CheckpointKeyID(otherPublic)
		},
		"public key with old key id": func(c *Checkpoint) {
			c.PublicKey = append([]byte(nil), otherPublic...)
		},
		"key id changed": func(c *Checkpoint) { c.KeyID = CheckpointKeyID(otherPublic) },
		"missing covered row": func(c *Checkpoint) {
			c.CoveredRowID = ""
			c.Signature = ed25519.Sign(otherPrivate, CheckpointMessage("", c.CoveredHead))
		},
		"invalid covered head": func(c *Checkpoint) {
			c.CoveredHead = leaf.Digest(strings.Repeat("z", 64))
			c.Signature = ed25519.Sign(otherPrivate, CheckpointMessage(c.CoveredRowID, c.CoveredHead))
		},
		"nil public key": func(c *Checkpoint) { c.PublicKey = nil },
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			changed := valid
			changed.PublicKey = append([]byte(nil), valid.PublicKey...)
			changed.Signature = append([]byte(nil), valid.Signature...)
			tamper(&changed)
			if err := VerifyCheckpoint(changed); !errors.Is(err, ErrCheckpointInvalid) {
				t.Fatalf("VerifyCheckpoint = %v, want ErrCheckpointInvalid", err)
			}
		})
	}
}
