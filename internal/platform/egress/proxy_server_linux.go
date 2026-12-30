//go:build linux

package egress

import (
	"errors"
	"io/fs"
	"net"
	"os"
	"slices"
	"syscall"
)

const (
	proxyDirMode    = 0o711
	proxySocketMode = 0o666
	maxUnixPathLen  = 104
)

func openProxySocketDir(dir string) (*os.Root, error) {
	info, err := os.Lstat(dir)
	if err != nil || !isOwnerProxyDir(info) {
		return nil, ErrProxySocketUnsafe
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, ErrProxySocketUnsafe
	}
	opened, err := root.Stat(".")
	if err != nil || !os.SameFile(info, opened) || !isOwnerProxyDir(opened) {
		_ = root.Close()
		return nil, ErrProxySocketUnsafe
	}
	return root, nil
}

func isOwnerProxyDir(info fs.FileInfo) bool {
	if !info.IsDir() || info.Mode().Perm() != proxyDirMode {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	euid := os.Geteuid()
	return ok && euid >= 0 && uint64(stat.Uid) == uint64(euid)
}

func listenProxySocket(root *os.Root, path string) (*net.UnixListener, error) {
	if len(path) > maxUnixPathLen {
		return nil, ErrProxySocketUnsafe
	}
	if _, err := root.Lstat(ProxySocketName); !errors.Is(err, fs.ErrNotExist) {
		return nil, ErrProxySocketUnsafe
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, ErrProxySocketUnsafe
	}
	listener.SetUnlinkOnClose(false)
	if err := root.Chmod(ProxySocketName, proxySocketMode); err != nil {
		_ = listener.Close()
		_ = root.Remove(ProxySocketName)
		return nil, ErrProxySocketUnsafe
	}
	return listener, nil
}

type peerCredListener struct {
	*net.UnixListener
	allowedUIDs []uint32
}

func wrapPeerCredListener(listener *net.UnixListener, allowedUIDs []uint32) net.Listener {
	uids := slices.Clone(allowedUIDs)
	if len(uids) == 0 {
		euid := os.Geteuid()
		if euid >= 0 {
			// #nosec G115 -- Non-negative Linux euid fits in uint32.
			uids = []uint32{uint32(euid)}
		}
	}
	return &peerCredListener{UnixListener: listener, allowedUIDs: uids}
}

func (l *peerCredListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.AcceptUnix()
		if err != nil {
			return nil, err
		}
		uid, ok := readUnixPeerUID(conn)
		if !ok || !slices.Contains(l.allowedUIDs, uid) {
			_ = conn.Close()
			continue
		}
		return conn, nil
	}
}

func readUnixPeerUID(conn *net.UnixConn) (uint32, bool) {
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0, false
	}
	var (
		uid   uint32
		valid bool
	)
	ctrlErr := raw.Control(func(fd uintptr) {
		// #nosec G115 -- File descriptors returned by net.UnixConn fit in int on Linux.
		cred, optErr := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if optErr == nil {
			uid = cred.Uid
			valid = true
		}
	})
	if ctrlErr != nil || !valid {
		return 0, false
	}
	return uid, true
}
