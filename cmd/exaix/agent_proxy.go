package main

import (
	"context"
	"errors"
	"flag"
	"io"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	agentProxyWord          = "proxy"
	agentProxySyntax        = "exaix agent proxy [--socket <path>] [--env <KEY=VALUE>]... -- <binary> [args...]"
	defaultContainerProxy   = "/run/exaix/proxy.sock"
	proxyPortTemplate       = "{{.ProxyPort}}"
	proxyLoopbackListenAddr = "127.0.0.1:0"
	proxyUDSDialTimeout     = 5 * time.Second
	maxProxyForwardConns    = 64
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(value string) error {
	*s = append(*s, value)
	return nil
}

// tcpToUDSForwarder relays raw TCP bytes from 127.0.0.1:<ephemeral> to a per-attempt Unix socket.
// It deliberately imports zero net/http packages to satisfy the http-egress boundary.
type tcpToUDSForwarder struct {
	listener   *net.TCPListener
	socketPath string
	port       int
	cancel     context.CancelFunc
	sem        chan struct{}
	wg         sync.WaitGroup
	closeOnce  sync.Once
	closeErr   error
}

func startTCPToUDSForwarder(ctx context.Context, socketPath string) (*tcpToUDSForwarder, error) {
	if strings.TrimSpace(socketPath) == "" {
		return nil, errors.New("proxy socket path is required")
	}
	var lc net.ListenConfig
	rawLn, err := lc.Listen(ctx, "tcp", proxyLoopbackListenAddr)
	if err != nil {
		return nil, err
	}
	tcpLn, ok := rawLn.(*net.TCPListener)
	if !ok {
		_ = rawLn.Close()
		return nil, errors.New("unexpected non-TCP listener")
	}
	tcpAddr, ok := tcpLn.Addr().(*net.TCPAddr)
	if !ok || tcpAddr.Port <= 0 {
		_ = tcpLn.Close()
		return nil, errors.New("unexpected TCP listener address")
	}
	fwdCtx, cancel := context.WithCancel(ctx)
	fwd := &tcpToUDSForwarder{
		listener:   tcpLn,
		socketPath: socketPath,
		port:       tcpAddr.Port,
		cancel:     cancel,
		sem:        make(chan struct{}, maxProxyForwardConns),
	}
	fwd.wg.Go(func() { fwd.acceptLoop(fwdCtx) })
	return fwd, nil
}

func (f *tcpToUDSForwarder) Port() int {
	return f.port
}

func (f *tcpToUDSForwarder) Close() error {
	f.closeOnce.Do(func() {
		f.cancel()
		if err := f.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			f.closeErr = err
		}
		f.wg.Wait()
	})
	return f.closeErr
}

func (f *tcpToUDSForwarder) acceptLoop(ctx context.Context) {
	for {
		conn, err := f.listener.AcceptTCP()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		select {
		case f.sem <- struct{}{}:
			f.wg.Go(func() {
				defer func() { <-f.sem }()
				f.relayConn(ctx, conn)
			})
		default:
			_ = conn.Close()
		}
	}
}

func (f *tcpToUDSForwarder) relayConn(ctx context.Context, client *net.TCPConn) {
	defer func() { _ = client.Close() }()
	dialCtx, cancelDial := context.WithTimeout(ctx, proxyUDSDialTimeout)
	upstream, err := (&net.Dialer{}).DialContext(dialCtx, "unix", f.socketPath)
	cancelDial()
	if err != nil {
		return
	}
	defer func() { _ = upstream.Close() }()
	stop := context.AfterFunc(ctx, func() {
		_ = client.Close()
		_ = upstream.Close()
	})
	defer stop()

	var copyWG sync.WaitGroup
	copyWG.Go(func() {
		_, _ = io.Copy(upstream, client)
		if unixConn, ok := upstream.(*net.UnixConn); ok {
			_ = unixConn.CloseWrite()
		}
	})
	_, _ = io.Copy(client, upstream)
	_ = client.CloseWrite()
	_ = client.SetReadDeadline(time.Now())
	copyWG.Wait()
}

// renderUDSProxyEnv expands {{.ProxyPort}} in each uds_proxy_env entry in deterministic key order.
func renderUDSProxyEnv(template map[string]string, port int) []string {
	keys := make([]string, 0, len(template))
	for k := range template {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	portText := strconv.Itoa(port)
	rendered := make([]string, 0, len(keys))
	for _, k := range keys {
		val := strings.ReplaceAll(template[k], proxyPortTemplate, portText)
		rendered = append(rendered, k+"="+val)
	}
	return rendered
}

func runAgentProxy(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("agent proxy", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	socketPath := fs.String("socket", defaultContainerProxy, "per-attempt UDS proxy socket path")
	var envSpecs stringSliceFlag
	fs.Var(&envSpecs, "env", "KEY=VALUE environment entry supporting {{.ProxyPort}}")
	if err := fs.Parse(args); err != nil {
		return writeLine(stderr, "usage: "+agentProxySyntax, exitUsage)
	}
	childArgs := fs.Args()
	if len(childArgs) == 0 {
		return writeLine(stderr, "usage: "+agentProxySyntax, exitUsage)
	}
	envMap, ok := parseEnvSpecs(envSpecs)
	if !ok {
		return writeLine(stderr, "usage: "+agentProxySyntax, exitUsage)
	}
	fwd, err := startTCPToUDSForwarder(ctx, *socketPath)
	if err != nil {
		return writeLine(stderr, "agent proxy error: "+err.Error(), exitFailure)
	}
	defer func() { _ = fwd.Close() }()

	// #nosec G204 -- Child command and args come from the brokered Mode A harness manifest entrypoint.
	cmd := exec.CommandContext(ctx, childArgs[0], childArgs[1:]...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), renderUDSProxyEnv(envMap, fwd.Port())...)
	if err := cmd.Run(); err != nil {
		if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
			return exitErr.ExitCode()
		}
		return writeLine(stderr, "agent proxy error: "+err.Error(), exitFailure)
	}
	return exitOK
}

func parseEnvSpecs(specs []string) (map[string]string, bool) {
	out := make(map[string]string, len(specs))
	for _, spec := range specs {
		key, val, found := strings.Cut(spec, agentEnvSeparator)
		if !found || key == "" {
			return nil, false
		}
		out[key] = val
	}
	return out, true
}
