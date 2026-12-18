package credential

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

var _ l1.CheckpointSigner = (*JournalSigner)(nil)

// JournalSigner holds the Ed25519 signing key derived from the Secret Service seed.
type JournalSigner struct {
	keyID      string
	publicKey  []byte
	privateKey ed25519.PrivateKey
}

// NewJournalSigner reads the exact journal signing item and derives one Ed25519 signer.
func NewJournalSigner(
	ctx context.Context, source AttributeSource, workspaceDigest string,
) (*JournalSigner, error) {
	query := AttributeQuery{
		Application: JournalSigningApplication, Purpose: JournalSigningPurpose, Workspace: workspaceDigest,
	}
	if source == nil || !validAttributeQuery(query) {
		return nil, ErrUnavailable
	}
	res, err := source.LookupAttributes(ctx, query)
	if err != nil {
		return nil, err
	}
	var private ed25519.PrivateKey
	err = res.Secret.WithBytes(func(raw []byte) error {
		seed, decodeErr := base64.StdEncoding.DecodeString(string(raw))
		if decodeErr != nil {
			return ErrUnavailable
		}
		defer clear(seed)
		if len(seed) != JournalSigningSeedBytes {
			return ErrUnavailable
		}
		private = ed25519.NewKeyFromSeed(seed)
		return nil
	})
	if err != nil || len(private) != ed25519.PrivateKeySize {
		return nil, ErrUnavailable
	}
	publicKey, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		return nil, ErrUnavailable
	}
	public := append([]byte(nil), publicKey...)
	return &JournalSigner{
		keyID: l0.CheckpointKeyID(public), publicKey: public, privateKey: private,
	}, nil
}

// KeyID returns the key identity stored in checkpoints.
func (s *JournalSigner) KeyID() string { return s.keyID }

// PublicKey returns a copy of the 32-byte Ed25519 public key.
func (s *JournalSigner) PublicKey() []byte { return append([]byte(nil), s.publicKey...) }

// Sign signs one canonical checkpoint message.
func (s *JournalSigner) Sign(message []byte) ([]byte, error) {
	if s == nil || len(s.privateKey) != ed25519.PrivateKeySize {
		return nil, ErrUnavailable
	}
	return ed25519.Sign(s.privateKey, message), nil
}
