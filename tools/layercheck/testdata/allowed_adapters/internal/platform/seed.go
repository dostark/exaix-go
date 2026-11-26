package platform

import (
	"net"
	"os"
	"os/exec"
	"os/signal"
	"time"
)

// Seed uses host APIs and the wall clock where the adapter may.
func Seed() time.Time {
	signal.Reset()
	_ = net.IPv4len
	_ = exec.ErrDot
	_, _ = os.Getwd()
	return time.Now()
}
