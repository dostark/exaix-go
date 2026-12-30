//go:build !linux

package harness

import (
	"context"

	"github.com/dostark/exaix-go/internal/attempt"
	harnesspkg "github.com/dostark/exaix-go/internal/harness"
	"github.com/dostark/exaix-go/internal/schemas"
)

func (d *BrokeredDelegateDriver) executeModeA(
	_ context.Context,
	_ context.CancelFunc,
	_ schemas.HarnessManifest,
	_ harnesspkg.ExecuteRequest,
) (harnesspkg.ExecuteResult, error) {
	return harnesspkg.ExecuteResult{}, attempt.ErrUnsupportedProfile
}
