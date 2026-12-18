//go:build !linux

package credential

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/platform"
)

func TestUnavailableKeychainSourceAttributes(t *testing.T) {
	src := NewKeychainSource(platform.SnapshotBootEnvironment(), 0)
	workspace := strings.Repeat("a", 64)
	res, err := src.LookupAttributes(context.Background(), AttributeQuery{
		Application: JournalSigningApplication, Purpose: JournalSigningPurpose, Workspace: workspace,
	})
	if !errors.Is(err, ErrUnavailable) || res.Source != SourceKeychain {
		t.Fatalf("LookupAttributes = %+v, %v; want ErrUnavailable", res, err)
	}
	if _, signerErr := NewJournalSigner(context.Background(), src, workspace); !errors.Is(signerErr, ErrUnavailable) {
		t.Fatalf("NewJournalSigner = %v, want ErrUnavailable", signerErr)
	}
}
