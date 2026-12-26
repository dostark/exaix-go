package egress_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
)

const (
	setupTestLimit = 5 * time.Second
	setupTestSend  = 30 * time.Second
)

type testResolver func(ctx context.Context, network, host string) ([]netip.Addr, error)

type fixedCredential struct{}

func (fixedCredential) Lookup(context.Context, string) (credential.LookupResult, error) {
	secret, err := credential.NewSecret(testFixtureSecret)
	return credential.LookupResult{Secret: secret}, err
}

// memoryNetwork is the network of one sender in a synctest bubble. Its connections are net.Pipe pairs,
// so each limit expires on the fake clock. Nil functions give a public address and a TLS server.
type memoryNetwork struct {
	resolve testResolver
	dial    func(ctx context.Context) (net.Conn, error)
	// certHost is the name in the server certificate. The default is the requested host.
	certHost string
	// onHello runs in the server when it receives the first bytes of the handshake.
	onHello func()
	// answer handles the connection after the handshake. The default answers one request.
	answer func(conn net.Conn, received *atomic.Int32)

	received atomic.Int32
	dials    atomic.Int32
}

// passTime waits on the fake clock. Call it only inside a synctest bubble.
func passTime(delay time.Duration) { <-time.After(delay) }

func readRequest(conn net.Conn, received *atomic.Int32) error {
	req, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return err
	}
	received.Add(1)
	_, err = io.Copy(io.Discard, req.Body)
	return err
}

func writeReply(conn net.Conn) {
	body := validJSONReply("reply")
	_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
}

func answerAfter(delay time.Duration) func(net.Conn, *atomic.Int32) {
	return func(conn net.Conn, received *atomic.Int32) {
		if readRequest(conn, received) == nil {
			passTime(delay)
			writeReply(conn)
		}
	}
}

func (n *memoryNetwork) sender(t *testing.T) *egress.Sender {
	t.Helper()
	host := publicFixtureHost
	if n.certHost != "" {
		host = n.certHost
	}
	cert, roots := fixtureCertificate(t, host)
	opts := egress.SenderOptions{
		Credentials: fixedCredential{}, RootCAs: roots, LookupNetIP: n.resolve,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			n.dials.Add(1)
			if n.dial != nil {
				return n.dial(ctx)
			}
			return n.serveTLS(cert), nil //nolint:contextcheck // The server does not end with the dial context.
		},
	}
	if n.resolve == nil {
		opts.LookupNetIP = testResolver(func(context.Context, string, string) ([]netip.Addr, error) {
			return publicAnswers(), nil
		})
	}
	sender, err := egress.NewSender(opts)
	if err != nil {
		t.Fatal(err)
	}
	return sender
}

func (n *memoryNetwork) serveTLS(cert tls.Certificate) net.Conn {
	client, server := net.Pipe()
	config := &tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) {
			if n.onHello != nil {
				n.onHello()
			}
			return nil, nil //nolint:nilnil // A nil config keeps the server config.
		},
	}
	go func() {
		// Only the raw connection closes. A TLS close message could wait for a client that no longer reads.
		defer func() { _ = server.Close() }()
		conn := tls.Server(server, config)
		if conn.HandshakeContext(context.Background()) != nil {
			return
		}
		answer := n.answer
		if answer == nil {
			answer = answerAfter(0)
		}
		answer(conn, &n.received)
	}()
	return client
}

// silentConn accepts each byte and never answers.
func silentConn(context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	go func() { _, _ = io.Copy(io.Discard, server) }()
	return client, nil
}

// resetConn reads the start of the handshake and closes the connection.
func resetConn(context.Context) (net.Conn, error) {
	client, server := net.Pipe()
	go func() {
		_, _ = server.Read(make([]byte, 1))
		_ = server.Close()
	}()
	return client, nil
}

func blockedDial(ctx context.Context) (net.Conn, error) {
	<-ctx.Done()
	return nil, &net.OpError{Op: "dial", Net: "tcp", Err: ctx.Err()}
}

func blockedLookup(ctx context.Context, _, _ string) ([]netip.Addr, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// setupSend is the result of one send and its time on the fake clock.
type setupSend struct {
	err      error
	content  string
	elapsed  time.Duration
	received int32
	dials    int32
}

// prepareSend builds the network of one send and can keep the cancel function of the call.
type prepareSend func(cancel context.CancelFunc) (*memoryNetwork, *httptrace.ClientTrace)

// sendInBubble sends one request with setupTestLimit for the setup and setupTestSend for the send. A
// tool round has no setup limit of its own. The prepare function gets the cancel function of the call.
func sendInBubble(t *testing.T, round bool, prepare prepareSend) setupSend {
	t.Helper()
	var out setupSend
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), setupTestSend)
		defer cancel()
		network, trace := prepare(cancel)
		if trace != nil {
			ctx = httptrace.WithClientTrace(ctx, trace)
		}
		sender := network.sender(t)
		start := time.Now()
		if round {
			_, out.err = sender.SendRound(ctx, newPublicPermit(t, 1<<20))
		} else {
			var result daemon.ProviderHTTPResult
			result, out.err = sender.Send(ctx, newPublicPermit(t, 1<<20), setupTestLimit)
			out.content = result.Result.Content
		}
		out.elapsed = time.Since(start)
		// A server that still waits must end before its bubble ends.
		passTime(3 * setupTestSend)
		out.received, out.dials = network.received.Load(), network.dials.Load()
	})
	return out
}

func assertPreSend(
	t *testing.T, sent setupSend, reason leaf.ProviderReason, stage daemon.ProviderSendStage,
) {
	t.Helper()
	failure := assertSendReason(t, sent.err, reason)
	if failure.WriteMayHaveBegun || failure.Stage != stage || sent.received != 0 {
		t.Fatalf("failure = %+v with %d requests at the server, want stage %s and no request",
			failure, sent.received, stage)
	}
}

func assertOutcomeUnknown(t *testing.T, sent setupSend) {
	t.Helper()
	failure := assertSendReason(t, sent.err, leaf.ProviderOutcomeUnknown)
	if !failure.WriteMayHaveBegun || failure.Stage != daemon.ProviderSendStagePostWrite {
		t.Fatalf("failure = %+v, want a post-write unknown outcome", failure)
	}
}

type setupCase struct {
	name    string
	network func(cancel context.CancelFunc) *memoryNetwork
	reason  leaf.ProviderReason
	stage   daemon.ProviderSendStage
	// atLimit requires that the send ends exactly at its setup limit. Otherwise it ends at once.
	atLimit bool
}

func (c setupCase) prepare(cancel context.CancelFunc) (*memoryNetwork, *httptrace.ClientTrace) {
	return c.network(cancel), nil
}

// wantElapsed is the time of the failure. Only the send limit bounds the setup of a round.
func (c setupCase) wantElapsed(round bool) time.Duration {
	switch {
	case !c.atLimit:
		return 0
	case round:
		return setupTestSend
	default:
		return setupTestLimit
	}
}

func setupFailureCases() []setupCase {
	timeoutError := &net.DNSError{Err: "i/o timeout", Name: publicFixtureHost, IsTimeout: true}
	notFound := &net.DNSError{Err: "no such host", Name: publicFixtureHost, IsNotFound: true}
	fixed := func(network func() *memoryNetwork) func(context.CancelFunc) *memoryNetwork {
		return func(context.CancelFunc) *memoryNetwork { return network() }
	}
	lookup := func(answers []netip.Addr, err error) func() *memoryNetwork {
		return func() *memoryNetwork {
			return &memoryNetwork{resolve: func(context.Context, string, string) ([]netip.Addr, error) {
				return answers, err
			}}
		}
	}
	dialWith := func(dial func(context.Context) (net.Conn, error)) func() *memoryNetwork {
		return func() *memoryNetwork { return &memoryNetwork{dial: dial} }
	}
	const failed, refused, cancelled = leaf.ProviderErrorReason, leaf.ProviderAddressNotAllowed, leaf.ProviderCancelled
	const dial, policy = daemon.ProviderSendStageDial, daemon.ProviderSendStagePolicy
	return []setupCase{
		{"lookup ends with the context", fixed(func() *memoryNetwork {
			return &memoryNetwork{resolve: blockedLookup}
		}), failed, dial, true},
		{"resolver reports its own timeout", fixed(lookup(nil, timeoutError)), failed, dial, false},
		{"dial timeout", fixed(dialWith(blockedDial)), failed, dial, true},
		{"dial refused", fixed(dialWith(func(context.Context) (net.Conn, error) {
			return nil, errors.New("connection refused")
		})), failed, dial, false},
		{"TLS stall", fixed(dialWith(silentConn)), failed, dial, true},
		{"TLS reset", fixed(dialWith(resetConn)), failed, dial, false},
		{"host not found", fixed(lookup(nil, notFound)), refused, policy, false},
		{"private address", fixed(lookup([]netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil)), refused, policy, false},
		{"certificate for another name", fixed(func() *memoryNetwork {
			return &memoryNetwork{certHost: "wrong.fixture.invalid"}
		}), refused, policy, false},
		{"cancelled lookup", func(cancel context.CancelFunc) *memoryNetwork {
			return &memoryNetwork{resolve: func(ctx context.Context, network, host string) ([]netip.Addr, error) {
				cancel()
				return blockedLookup(ctx, network, host)
			}}
		}, cancelled, policy, false},
		{"cancelled dial", func(cancel context.CancelFunc) *memoryNetwork {
			return &memoryNetwork{dial: func(ctx context.Context) (net.Conn, error) {
				cancel()
				return blockedDial(ctx)
			}}
		}, cancelled, policy, false},
		{"cancelled call with a refused dial", func(cancel context.CancelFunc) *memoryNetwork {
			return &memoryNetwork{dial: func(context.Context) (net.Conn, error) {
				cancel()
				return nil, errors.New("connection refused")
			}}
		}, cancelled, policy, false},
		{"cancelled handshake", func(cancel context.CancelFunc) *memoryNetwork {
			return &memoryNetwork{onHello: cancel}
		}, cancelled, policy, false},
	}
}

func TestConnectionSetupTimeoutIsPreSendFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range setupFailureCases() {
		for _, round := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/round=%t", tc.name, round), func(t *testing.T) {
				t.Parallel()
				sent := sendInBubble(t, round, tc.prepare)
				assertPreSend(t, sent, tc.reason, tc.stage)
				if want := tc.wantElapsed(round); sent.elapsed != want {
					t.Fatalf("setup failed after %s, want %s", sent.elapsed, want)
				}
			})
		}
	}
}

// afterHandshake runs step when the client has a verified connection and before it can write a request.
func afterHandshake(step func()) *httptrace.ClientTrace {
	return &httptrace.ClientTrace{TLSHandshakeDone: func(tls.ConnectionState, error) { step() }}
}

// The time between a complete handshake and the first request byte is still before the send.
func TestLimitBetweenSetupAndWrite(t *testing.T) {
	t.Parallel()
	send := func(t *testing.T, step func(cancel context.CancelFunc)) setupSend {
		t.Helper()
		return sendInBubble(t, false, func(cancel context.CancelFunc) (*memoryNetwork, *httptrace.ClientTrace) {
			return &memoryNetwork{}, afterHandshake(func() { step(cancel) })
		})
	}
	t.Run("send deadline passes", func(t *testing.T) {
		t.Parallel()
		sent := send(t, func(context.CancelFunc) { passTime(setupTestSend + time.Nanosecond) })
		assertPreSend(t, sent, leaf.ProviderErrorReason, daemon.ProviderSendStageDial)
	})
	t.Run("call is cancelled", func(t *testing.T) {
		t.Parallel()
		sent := send(t, func(cancel context.CancelFunc) { cancel() })
		assertPreSend(t, sent, leaf.ProviderCancelled, daemon.ProviderSendStagePolicy)
	})
	t.Run("setup limit passes after the handshake", func(t *testing.T) {
		t.Parallel()
		sent := send(t, func(context.CancelFunc) { passTime(setupTestLimit + time.Second) })
		if sent.err != nil || sent.content != "reply" || sent.received != 1 {
			t.Fatalf("send on a ready connection = %+v, want the reply", sent)
		}
	})
}

// The handshake and the setup limit can end at the same time. Either order is correct, but a pre-send
// failure must never belong to a request that the server received.
func TestSetupLimitAtHandshakeEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		offset     time.Duration
		mayFail    bool
		maySucceed bool
	}{
		{offset: -time.Nanosecond, maySucceed: true},
		{offset: 0, mayFail: true, maySucceed: true},
		{offset: time.Nanosecond, mayFail: true},
	} {
		t.Run(fmt.Sprintf("offset %s", tc.offset), func(t *testing.T) {
			t.Parallel()
			sent := sendInBubble(t, false, func(context.CancelFunc) (*memoryNetwork, *httptrace.ClientTrace) {
				return &memoryNetwork{onHello: func() { passTime(setupTestLimit + tc.offset) }}, nil
			})
			if sent.err == nil {
				if !tc.maySucceed || sent.received != 1 {
					t.Fatalf("send succeeded with %d requests", sent.received)
				}
				return
			}
			if !tc.mayFail {
				t.Fatalf("send failed before its limit: %v", sent.err)
			}
			assertPreSend(t, sent, leaf.ProviderErrorReason, daemon.ProviderSendStageDial)
		})
	}
}

func TestSendTimeoutAfterWriteIsOutcomeUnknown(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		answer  func(cancel context.CancelFunc) func(net.Conn, *atomic.Int32)
		elapsed time.Duration
	}{
		"server reads the request and never answers": {
			answer: func(context.CancelFunc) func(net.Conn, *atomic.Int32) {
				return func(conn net.Conn, received *atomic.Int32) {
					_ = readRequest(conn, received)
					_, _ = io.Copy(io.Discard, conn)
				}
			}, elapsed: setupTestSend,
		},
		"server stops reading": {
			answer: func(context.CancelFunc) func(net.Conn, *atomic.Int32) {
				return func(net.Conn, *atomic.Int32) { passTime(2 * setupTestSend) }
			}, elapsed: setupTestSend,
		},
		"call is cancelled after the write": {
			answer: func(cancel context.CancelFunc) func(net.Conn, *atomic.Int32) {
				return func(conn net.Conn, received *atomic.Int32) {
					_ = readRequest(conn, received)
					cancel()
					_, _ = io.Copy(io.Discard, conn)
				}
			},
		},
		// The client cannot know how much the server read, so a closed connection is never a pre-send failure.
		"server closes the ready connection": {
			answer: func(context.CancelFunc) func(net.Conn, *atomic.Int32) {
				return func(net.Conn, *atomic.Int32) {}
			},
		},
	} {
		for _, round := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/round=%t", name, round), func(t *testing.T) {
				t.Parallel()
				prepare := func(cancel context.CancelFunc) (*memoryNetwork, *httptrace.ClientTrace) {
					return &memoryNetwork{answer: tc.answer(cancel)}, nil
				}
				sent := sendInBubble(t, round, prepare)
				assertOutcomeUnknown(t, sent)
				if sent.elapsed != tc.elapsed || sent.dials != 1 {
					t.Fatalf("send ended after %s with %d dials, want %s and one dial",
						sent.elapsed, sent.dials, tc.elapsed)
				}
			})
		}
	}
}

func TestSetupLimitKeepsReplyTime(t *testing.T) {
	t.Parallel()
	const delay = setupTestSend - time.Second
	sent := sendInBubble(t, false, func(context.CancelFunc) (*memoryNetwork, *httptrace.ClientTrace) {
		return &memoryNetwork{answer: answerAfter(delay)}, nil
	})
	if sent.err != nil || sent.content != "reply" || sent.elapsed != delay {
		t.Fatalf("slow reply = %+v, want the reply after %s", sent, delay)
	}
}
