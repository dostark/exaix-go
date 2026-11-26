//layercheck:host-test reads fixture files from a temporary directory

package l1

import (
	"os"
	"testing"
	"time"
)

func TestSeed(t *testing.T) {
	_, _ = os.ReadFile(t.TempDir())
	_ = time.Now()
}
