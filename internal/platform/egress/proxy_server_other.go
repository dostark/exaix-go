//go:build !linux

package egress

import (
	"net"
	"os"
)

func openProxySocketDir(string) (*os.Root, error) {
	return nil, ErrProxyUnsupportedPlatform
}

func listenProxySocket(*os.Root, string) (*net.UnixListener, error) {
	return nil, ErrProxyUnsupportedPlatform
}

func wrapPeerCredListener(listener *net.UnixListener, _ []uint32) net.Listener {
	return listener
}
