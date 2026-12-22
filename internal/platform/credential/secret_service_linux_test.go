//go:build linux

package credential

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	testBootUID        uint32          = 1000
	testCollectionPath dbus.ObjectPath = "/org/freedesktop/secrets/collection/login"
	testItemPath       dbus.ObjectPath = "/org/freedesktop/secrets/collection/login/1"
	testSessionPath    dbus.ObjectPath = "/org/freedesktop/secrets/session/s1"
	testServerGUID                     = "0123456789abcdef0123456789abcdef"
	// A lookup with cancellationOnlyLookupTimeout has no deadline, so only cancellation can close the socket.
	cancellationOnlyLookupTimeout = time.Duration(math.MaxInt64)
)

type fakeSecretBus struct {
	mu               sync.Mutex
	calls            []string
	promptOrUnlock   int
	closed           chan struct{}
	closeOnce        sync.Once
	stalled          chan struct{}
	stallOnce        sync.Once
	stallBeforeAuth  bool
	stallBeforeHello bool
	omitSearchReply  bool
	serviceMissing   bool
	aliasPath        dbus.ObjectPath
	collectionLocked any
	itemLocked       any
	searchResults    []dbus.ObjectPath
	sessionPath      dbus.ObjectPath
	secretsReply     map[dbus.ObjectPath]dbusSecretValue
	lastSearchAttrs  map[string]string
}

func newFakeSecretBus() *fakeSecretBus {
	return &fakeSecretBus{
		closed:           make(chan struct{}),
		stalled:          make(chan struct{}),
		aliasPath:        testCollectionPath,
		collectionLocked: false,
		itemLocked:       false,
		searchResults:    []dbus.ObjectPath{testItemPath},
		sessionPath:      testSessionPath,
		secretsReply: map[dbus.ObjectPath]dbusSecretValue{
			testItemPath: {
				Session:     testSessionPath,
				Value:       []byte("sk-keychain-verified-7788"),
				ContentType: "text/plain",
			},
		},
	}
}

func (b *fakeSecretBus) start(t *testing.T) string {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "bus")
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go b.serveConn(conn)
		}
	}()
	return sock
}

func (b *fakeSecretBus) record(entry string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, entry)
}

// markStalled closes stalled when the bus stops answering at its configured stall point.
func (b *fakeSecretBus) markStalled() {
	b.stallOnce.Do(func() { close(b.stalled) })
}

func (b *fakeSecretBus) recordedCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

func (b *fakeSecretBus) serveConn(conn net.Conn) {
	defer func() {
		_ = conn.Close()
		b.closeOnce.Do(func() { close(b.closed) })
	}()
	reader := bufio.NewReader(conn)
	if b.stallBeforeAuth {
		b.markStalled()
		_, _ = io.Copy(io.Discard, reader)
		return
	}
	if !b.completeSASL(conn, reader) {
		return
	}
	if b.stallBeforeHello {
		b.markStalled()
		_, _ = io.Copy(io.Discard, reader)
		return
	}
	for {
		msg, err := dbus.DecodeMessage(reader)
		if err != nil {
			return
		}
		if !b.dispatchMessage(conn, msg) {
			return
		}
	}
}

func (b *fakeSecretBus) completeSASL(conn net.Conn, reader *bufio.Reader) bool {
	first, err := reader.ReadByte()
	if err != nil || first != 0 {
		return false
	}
	line1, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(line1) != "AUTH" {
		return false
	}
	if _, err = io.WriteString(conn, "REJECTED EXTERNAL\r\n"); err != nil {
		return false
	}
	line2, err := reader.ReadString('\n')
	if err != nil {
		return false
	}
	trimmed := strings.TrimSpace(line2)
	b.record(trimmed)
	wantHex := hex.EncodeToString([]byte(strconv.FormatUint(uint64(testBootUID), 10)))
	if trimmed != "AUTH EXTERNAL" && trimmed != "AUTH EXTERNAL "+wantHex {
		_, _ = io.WriteString(conn, "REJECTED EXTERNAL\r\n")
		return false
	}
	if _, err = io.WriteString(conn, "OK "+testServerGUID+"\r\n"); err != nil {
		return false
	}
	line3, err := reader.ReadString('\n')
	return err == nil && strings.TrimSpace(line3) == "BEGIN"
}

func (b *fakeSecretBus) dispatchMessage(conn net.Conn, msg *dbus.Message) bool {
	path, _ := msg.Headers[dbus.FieldPath].Value().(dbus.ObjectPath)
	iface, _ := msg.Headers[dbus.FieldInterface].Value().(string)
	member, _ := msg.Headers[dbus.FieldMember].Value().(string)
	if member == "Unlock" || member == "Prompt" {
		b.mu.Lock()
		b.promptOrUnlock++
		b.mu.Unlock()
	}
	if iface == "org.freedesktop.DBus" && member == "Hello" {
		b.record("Hello")
		return writeDBusReply(conn, msg, ":1.42")
	}
	if b.serviceMissing {
		return writeDBusError(conn, msg, "org.freedesktop.DBus.Error.ServiceUnknown")
	}
	return b.dispatchSecretCall(conn, msg, path, iface, member)
}

func (b *fakeSecretBus) dispatchSecretCall(
	conn net.Conn, msg *dbus.Message, path dbus.ObjectPath, iface, member string,
) bool {
	switch iface + "." + member {
	case "org.freedesktop.Secret.Service.ReadAlias":
		alias, _ := msg.Body[0].(string)
		b.record("ReadAlias:" + alias)
		return writeDBusReply(conn, msg, b.aliasPath)
	case "org.freedesktop.DBus.Properties.Get":
		targetIface, _ := msg.Body[0].(string)
		prop, _ := msg.Body[1].(string)
		b.record(fmt.Sprintf("Get:%s.%s@%s", targetIface, prop, path))
		if path == testCollectionPath {
			return writeDBusReply(conn, msg, dbus.MakeVariant(b.collectionLocked))
		}
		return writeDBusReply(conn, msg, dbus.MakeVariant(b.itemLocked))
	case "org.freedesktop.Secret.Collection.SearchItems":
		attrs, _ := msg.Body[0].(map[string]string)
		b.mu.Lock()
		b.lastSearchAttrs = cloneAttributes(attrs)
		b.mu.Unlock()
		if attrs["service"] != "" || attrs["username"] != "" {
			b.record(fmt.Sprintf("SearchItems:%s/%s", attrs["service"], attrs["username"]))
		} else {
			b.record("SearchItems:attrs")
		}
		if b.omitSearchReply {
			b.markStalled()
			return true
		}
		return writeDBusReply(conn, msg, b.searchResults)
	case "org.freedesktop.Secret.Service.OpenSession":
		algo, _ := msg.Body[0].(string)
		b.record("OpenSession:" + algo)
		return writeDBusReply(conn, msg, dbus.MakeVariant(""), b.sessionPath)
	case "org.freedesktop.Secret.Service.GetSecrets":
		b.record("GetSecrets")
		return writeDBusReply(conn, msg, b.secretsReply)
	case "org.freedesktop.Secret.Session.Close":
		b.record("Session.Close")
		return writeDBusReply(conn, msg)
	default:
		b.record("Unexpected:" + iface + "." + member)
		return writeDBusError(conn, msg, "org.freedesktop.DBus.Error.UnknownMethod")
	}
}

func writeDBusReply(conn net.Conn, call *dbus.Message, body ...any) bool {
	reply := &dbus.Message{
		Type: dbus.TypeMethodReply,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldReplySerial: dbus.MakeVariant(call.Serial()),
		},
		Body: body,
	}
	if len(body) > 0 {
		reply.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(body...))
	}
	return reply.EncodeTo(conn, binary.LittleEndian) == nil
}

func writeDBusError(conn net.Conn, call *dbus.Message, name string) bool {
	reply := &dbus.Message{
		Type: dbus.TypeError,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldReplySerial: dbus.MakeVariant(call.Serial()),
			dbus.FieldErrorName:   dbus.MakeVariant(name),
			dbus.FieldSignature:   dbus.MakeVariant(dbus.SignatureOf("error")),
		},
		Body: []any{"refused"},
	}
	return reply.EncodeTo(conn, binary.LittleEndian) == nil
}

func cloneAttributes(attrs map[string]string) map[string]string {
	if attrs == nil {
		return nil
	}
	out := make(map[string]string, len(attrs))
	maps.Copy(out, attrs)
	return out
}

func bootWithBusAddress(t *testing.T, addr string) platform.BootEnvironment {
	t.Helper()
	t.Setenv(EnvDBusSessionBusAddress, addr)
	return platform.SnapshotBootEnvironment(EnvDBusSessionBusAddress)
}

func TestSecretServiceSourceCallSequence(t *testing.T) {
	bus := newFakeSecretBus()
	sock := bus.start(t)
	boot := bootWithBusAddress(t, "unix:path="+sock+",guid="+testServerGUID)
	src := NewKeychainSource(boot, testBootUID)

	res, err := src.Lookup(t.Context(), EnvOpenAIAPIKey)
	if err != nil || res.Source != SourceKeychain {
		t.Fatalf("Lookup = %+v, %v", res, err)
	}
	var gotSecret string
	if err := res.Secret.WithBytes(func(b []byte) error {
		gotSecret = string(b)
		return nil
	}); err != nil || gotSecret != "sk-keychain-verified-7788" {
		t.Fatalf("secret = %q, err = %v", gotSecret, err)
	}
	want := []string{
		"AUTH EXTERNAL",
		"Hello",
		"ReadAlias:default",
		"Get:org.freedesktop.Secret.Collection.Locked@" + string(testCollectionPath),
		"SearchItems:exaix/OPENAI_API_KEY",
		"Get:org.freedesktop.Secret.Item.Locked@" + string(testItemPath),
		"OpenSession:plain",
		"GetSecrets",
		"Session.Close",
	}
	if !slices.Equal(bus.recordedCalls(), want) {
		t.Fatalf("call sequence = %v, want %v", bus.recordedCalls(), want)
	}
}

func TestSecretServiceSourceOutcomes(t *testing.T) {
	testSecretServiceInvalidAddresses(t)
	testSecretServiceProtocolRefusals(t)
}

func testSecretServiceInvalidAddresses(t *testing.T) {
	t.Helper()
	for _, addr := range []string{
		"",
		"autolaunch:",
		"tcp:host=127.0.0.1,port=1234",
		"unix:abstract=/tmp/dbus-test",
		"unix:path=relative/socket",
		"unix:path=/tmp/../escape",
		"unix:path=/tmp/one;unix:path=/tmp/two",
		"unix:path=/tmp/bus,other=1",
		"unix:path=/tmp/bus,guid=not-32-hex",
	} {
		boot := bootWithBusAddress(t, addr)
		res, err := NewKeychainSource(boot, testBootUID).Lookup(t.Context(), EnvDeepSeekAPIKey)
		if !errors.Is(err, ErrUnavailable) || res.Source != SourceKeychain {
			t.Fatalf("addr %q = %+v, %v, want ErrUnavailable", addr, res, err)
		}
	}
}

func testSecretServiceProtocolRefusals(t *testing.T) {
	t.Helper()
	cases := []struct {
		name      string
		credName  string
		configure func(*fakeSecretBus)
		wantErr   error
	}{
		{
			name:      "loopback fixture variable rejected on keychain",
			credName:  EnvCompatTestAPIKey,
			configure: func(*fakeSecretBus) {},
			wantErr:   ErrUnavailable,
		},
		{
			name:      "zero matching items maps to ErrNotFound",
			credName:  EnvDeepSeekAPIKey,
			configure: func(b *fakeSecretBus) { b.searchResults = nil },
			wantErr:   ErrNotFound,
		},
		{
			name:     "duplicate items refused",
			credName: EnvDeepSeekAPIKey,
			configure: func(b *fakeSecretBus) {
				b.searchResults = []dbus.ObjectPath{testItemPath, "/org/freedesktop/secrets/collection/login/2"}
			},
			wantErr: ErrUnavailable,
		},
		{
			name:      "absent secret service",
			credName:  EnvOpenAIAPIKey,
			configure: func(b *fakeSecretBus) { b.serviceMissing = true },
			wantErr:   ErrUnavailable,
		},
		{
			name:      "missing default alias",
			credName:  EnvOpenAIAPIKey,
			configure: func(b *fakeSecretBus) { b.aliasPath = "/" },
			wantErr:   ErrUnavailable,
		},
		{
			name:      "malformed lock property type",
			credName:  EnvOpenAIAPIKey,
			configure: func(b *fakeSecretBus) { b.collectionLocked = "locked" },
			wantErr:   ErrUnavailable,
		},
		{
			name:      "lock race empty secrets map",
			credName:  EnvOpenAIAPIKey,
			configure: func(b *fakeSecretBus) { b.secretsReply = map[dbus.ObjectPath]dbusSecretValue{} },
			wantErr:   ErrUnavailable,
		},
		{
			name:     "mismatched session in GetSecrets",
			credName: EnvOpenAIAPIKey,
			configure: func(b *fakeSecretBus) {
				b.secretsReply[testItemPath] = dbusSecretValue{
					Session: "/org/freedesktop/secrets/session/wrong", Value: []byte("sk-ok"),
				}
			},
			wantErr: ErrUnavailable,
		},
		{
			name:     "invalid secret bytes in keychain",
			credName: EnvOpenAIAPIKey,
			configure: func(b *fakeSecretBus) {
				b.secretsReply[testItemPath] = dbusSecretValue{
					Session: testSessionPath, Value: []byte("bad secret with spaces"),
				}
			},
			wantErr: ErrUnavailable,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bus := newFakeSecretBus()
			tc.configure(bus)
			sock := bus.start(t)
			boot := bootWithBusAddress(t, "unix:path="+sock)
			res, err := NewKeychainSource(boot, testBootUID).Lookup(t.Context(), tc.credName)
			if !errors.Is(err, tc.wantErr) || res.Source != SourceKeychain {
				t.Fatalf("got res=%+v err=%v, want %v", res, err, tc.wantErr)
			}
		})
	}
}

func TestSecretServiceSourceNeverPrompts(t *testing.T) {
	for _, tc := range []struct {
		name      string
		configure func(*fakeSecretBus)
	}{
		{
			name:      "locked collection",
			configure: func(b *fakeSecretBus) { b.collectionLocked = true },
		},
		{
			name:      "locked item",
			configure: func(b *fakeSecretBus) { b.itemLocked = true },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := newFakeSecretBus()
			tc.configure(bus)
			sock := bus.start(t)
			boot := bootWithBusAddress(t, "unix:path="+sock)
			res, err := NewKeychainSource(boot, testBootUID).Lookup(t.Context(), EnvOpenAIAPIKey)
			if !errors.Is(err, ErrUnavailable) || res.Source != SourceKeychain {
				t.Fatalf("locked outcome = %+v, %v", res, err)
			}
			bus.mu.Lock()
			prompts := bus.promptOrUnlock
			bus.mu.Unlock()
			if prompts != 0 || slices.Contains(bus.recordedCalls(), "OpenSession:plain") ||
				slices.Contains(bus.recordedCalls(), "GetSecrets") {
				t.Fatalf("locked object triggered session or prompt: calls=%v prompts=%d", bus.recordedCalls(), prompts)
			}
		})
	}
}

func TestSecretServiceSourceStopsWhenContextEnds(t *testing.T) {
	bus := newFakeSecretBus()
	bus.omitSearchReply = true
	sock := bus.start(t)
	boot := bootWithBusAddress(t, "unix:path="+sock)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		select {
		case <-bus.stalled:
			cancel()
		case <-ctx.Done():
		}
	}()
	src := newKeychainSourceWithTimeout(boot, testBootUID, cancellationOnlyLookupTimeout)
	res, err := src.Lookup(ctx, EnvOpenAIAPIKey)
	if !errors.Is(err, context.Canceled) || res.Source != SourceKeychain {
		t.Fatalf("canceled lookup = %+v, %v", res, err)
	}
	if !slices.Contains(bus.recordedCalls(), "SearchItems:exaix/"+EnvOpenAIAPIKey) {
		t.Fatalf("lookup was canceled before SearchItems: calls=%v", bus.recordedCalls())
	}
	awaitBusClosed(t, bus)
}

// awaitBusClosed waits until the fake bus sees the private socket close. A source that keeps it open hangs the test.
func awaitBusClosed(t *testing.T, bus *fakeSecretBus) {
	t.Helper()
	select {
	case <-bus.closed:
	case <-t.Context().Done():
		t.Fatal("private D-Bus socket remained open")
	}
}

func TestSecretServiceSetupDeadline(t *testing.T) {
	if DefaultCredentialLookupTimeout != 5*time.Second {
		t.Fatalf("DefaultCredentialLookupTimeout = %v, want 5s", DefaultCredentialLookupTimeout)
	}
	for _, tc := range []struct {
		name      string
		configure func(*fakeSecretBus)
	}{
		{name: "stalled before auth", configure: func(b *fakeSecretBus) { b.stallBeforeAuth = true }},
		{name: "stalled before hello", configure: func(b *fakeSecretBus) { b.stallBeforeHello = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := newFakeSecretBus()
			tc.configure(bus)
			sock := bus.start(t)
			boot := bootWithBusAddress(t, "unix:path="+sock)
			src := newKeychainSourceWithTimeout(boot, testBootUID, 100*time.Millisecond)
			res, err := src.Lookup(t.Context(), EnvOpenAIAPIKey)
			if !errors.Is(err, ErrUnavailable) || res.Source != SourceKeychain {
				t.Fatalf("stalled setup = %+v, %v", res, err)
			}
			<-bus.stalled
			awaitBusClosed(t, bus)
		})
	}
}

func TestSecretServiceRealSessionBusAuth(t *testing.T) {
	addr := os.Getenv(EnvDBusSessionBusAddress)
	if !strings.HasPrefix(addr, "unix:path=") {
		t.Skip("no unix:path= DBUS_SESSION_BUS_ADDRESS in ambient environment")
	}
	boot := platform.SnapshotBootEnvironment(EnvDBusSessionBusAddress)
	socketPath, ok := parseUnixSessionBusPath(boot)
	if !ok {
		t.Fatalf("parseUnixSessionBusPath rejected %q", addr)
	}
	euid := os.Geteuid()
	if euid < 0 {
		t.Fatalf("invalid euid %d", euid)
	}
	src := keychainSource{boot: boot, uid: uint32(euid), timeout: DefaultCredentialLookupTimeout}
	conn, err := src.openPrivateConn(t.Context(), socketPath)
	if err != nil {
		t.Fatalf("real dbus-daemon rejected openPrivateConn(%q): %v", addr, err)
	}
	_ = conn.Close()
}

func TestSigningSeedLookupUsesWorkspaceAttributes(t *testing.T) {
	bus := newFakeSecretBus()
	sock := bus.start(t)
	boot := bootWithBusAddress(t, "unix:path="+sock+",guid="+testServerGUID)
	src := NewKeychainSource(boot, testBootUID)

	assertNamedKeychainLookupUnchanged(t, src)
	seed := make([]byte, ed25519.SeedSize)
	for index := range seed {
		seed[index] = byte(index + 1)
	}
	encoded := base64.StdEncoding.EncodeToString(seed)
	bus.mu.Lock()
	bus.secretsReply[testItemPath] = dbusSecretValue{
		Session: testSessionPath, Value: []byte("\r\n" + encoded + "\r\n"), ContentType: "text/plain",
	}
	bus.mu.Unlock()
	workspace := strings.Repeat("a", 64)

	assertAttributeLookupTrimsSeed(t, src, bus, workspace, encoded)
	assertJournalSignerVerifies(t, src, workspace)
	assertInvalidAttributeQueriesRefused(t, src, workspace)
	assertMalformedSeedsRefused(t, src, bus, workspace)
	assertUnavailableAttributeSourcesRefused(t, workspace)
}

func assertNamedKeychainLookupUnchanged(t *testing.T, src KeychainSource) {
	t.Helper()
	named, err := src.Lookup(t.Context(), EnvOpenAIAPIKey)
	if err != nil || named.Source != SourceKeychain {
		t.Fatalf("named Lookup = %+v, %v, want unchanged keychain lookup", named, err)
	}
}

func assertAttributeLookupTrimsSeed(
	t *testing.T, src KeychainSource, bus *fakeSecretBus, workspace, encoded string,
) {
	t.Helper()
	res, err := src.LookupAttributes(t.Context(), AttributeQuery{
		Application: JournalSigningApplication, Purpose: JournalSigningPurpose, Workspace: workspace,
	})
	if err != nil || res.Source != SourceKeychain {
		t.Fatalf("LookupAttributes = %+v, %v", res, err)
	}
	if err = res.Secret.WithBytes(func(raw []byte) error {
		if string(raw) != encoded {
			t.Fatalf("trimmed seed value = %q, want %q", raw, encoded)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	bus.mu.Lock()
	attrs := cloneAttributes(bus.lastSearchAttrs)
	bus.mu.Unlock()
	wantAttrs := map[string]string{
		JournalSigningAttributeApplication: JournalSigningApplication,
		JournalSigningAttributePurpose:     JournalSigningPurpose,
		JournalSigningAttributeWorkspace:   workspace,
	}
	if len(attrs) != len(wantAttrs) {
		t.Fatalf("SearchItems attrs = %v, want exact %v", attrs, wantAttrs)
	}
	for key, want := range wantAttrs {
		if attrs[key] != want {
			t.Fatalf("SearchItems attr %q = %q, want %q", key, attrs[key], want)
		}
	}
}

func assertJournalSignerVerifies(t *testing.T, src KeychainSource, workspace string) {
	t.Helper()
	signer, err := NewJournalSigner(t.Context(), src, workspace)
	if err != nil {
		t.Fatal(err)
	}
	if signer.KeyID() != l0.CheckpointKeyID(signer.PublicKey()) {
		t.Fatalf("key id = %q, want %q", signer.KeyID(), l0.CheckpointKeyID(signer.PublicKey()))
	}
	head := leaf.Digest(strings.Repeat("b", 64))
	message := l0.CheckpointMessage("row-uuid", head)
	signature, err := signer.Sign(message)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(signer.PublicKey()), message, signature) {
		t.Fatalf("signature did not verify: %v", err)
	}
	checkpoint := l0.Checkpoint{
		Seq: 1, CoveredRowID: "row-uuid", CoveredHead: head,
		KeyID: signer.KeyID(), PublicKey: signer.PublicKey(), Signature: signature,
	}
	if err = l0.VerifyCheckpoint(checkpoint); err != nil {
		t.Fatalf("VerifyCheckpoint: %v", err)
	}
}

func assertInvalidAttributeQueriesRefused(t *testing.T, src KeychainSource, workspace string) {
	t.Helper()
	queries := []AttributeQuery{
		{Application: "other", Purpose: JournalSigningPurpose, Workspace: workspace},
		{Application: JournalSigningApplication, Purpose: "other", Workspace: workspace},
		{Application: JournalSigningApplication, Purpose: JournalSigningPurpose, Workspace: "short"},
		{Application: JournalSigningApplication, Purpose: JournalSigningPurpose, Workspace: strings.Repeat("A", 64)},
		{Application: JournalSigningApplication, Purpose: JournalSigningPurpose, Workspace: strings.Repeat("g", 64)},
		{},
	}
	for _, query := range queries {
		badRes, badErr := src.LookupAttributes(t.Context(), query)
		if !errors.Is(badErr, ErrUnavailable) || badRes.Source != SourceKeychain {
			t.Fatalf("bad query %+v = %+v, %v; want ErrUnavailable", query, badRes, badErr)
		}
	}
}

func assertMalformedSeedsRefused(
	t *testing.T, src KeychainSource, bus *fakeSecretBus, workspace string,
) {
	t.Helper()
	shortSeed := base64.StdEncoding.EncodeToString([]byte("short"))
	for _, raw := range []string{"not-base64!!", shortSeed} {
		bus.mu.Lock()
		bus.secretsReply[testItemPath] = dbusSecretValue{
			Session: testSessionPath, Value: []byte(raw), ContentType: "text/plain",
		}
		bus.mu.Unlock()
		if _, err := NewJournalSigner(t.Context(), src, workspace); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("malformed seed %q returned %v, want ErrUnavailable", raw, err)
		}
	}
}

func assertUnavailableAttributeSourcesRefused(t *testing.T, workspace string) {
	t.Helper()
	if _, err := NewJournalSigner(
		t.Context(), unavailableTestAttributeSource{}, workspace,
	); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unavailable source = %v, want ErrUnavailable", err)
	}
	if _, err := NewJournalSigner(t.Context(), nil, workspace); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nil source = %v, want ErrUnavailable", err)
	}
}

type unavailableTestAttributeSource struct{}

func (unavailableTestAttributeSource) LookupAttributes(context.Context, AttributeQuery) (LookupResult, error) {
	return LookupResult{Source: SourceKeychain}, ErrUnavailable
}

func TestKeychainLookupConfiguredOpenRouterKeyEnv(t *testing.T) {
	if !ValidKeychainCredentialName(EnvOpenRouterAPIKey) {
		t.Fatal("EnvOpenRouterAPIKey must be eligible for keychain lookup")
	}
	bus := newFakeSecretBus()
	sock := bus.start(t)
	boot := bootWithBusAddress(t, "unix:path="+sock)
	const configured = "MY_OPENROUTER_KEY"
	src := NewKeychainSource(boot, testBootUID, configured, "bad name")

	res, err := src.Lookup(t.Context(), configured)
	if err != nil || res.Source != SourceKeychain {
		t.Fatalf("configured keychain lookup = %+v, %v", res, err)
	}
	var gotSecret string
	withErr := res.Secret.WithBytes(func(raw []byte) error {
		gotSecret = string(raw)
		return nil
	})
	if withErr != nil || gotSecret != "sk-keychain-verified-7788" {
		t.Fatalf("configured keychain secret = %q, %v", gotSecret, withErr)
	}
	if calls := bus.recordedCalls(); !slices.Contains(calls, "SearchItems:exaix/"+configured) {
		t.Fatalf("configured keychain name was not searched: %v", calls)
	}
	before := len(bus.recordedCalls())
	for _, name := range []string{"OTHER_OPENROUTER_KEY", "bad name"} {
		if _, err = src.Lookup(t.Context(), name); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("Lookup(%q) = %v, want ErrUnavailable", name, err)
		}
	}
	if after := len(bus.recordedCalls()); after != before {
		t.Fatalf("refused keychain name reached the bus: before=%d after=%d", before, after)
	}

	missing := NewKeychainSource(boot, testBootUID, "MISSING_OPENROUTER_KEY")
	bus.mu.Lock()
	bus.searchResults = nil
	bus.mu.Unlock()
	if _, err = missing.Lookup(t.Context(), "MISSING_OPENROUTER_KEY"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing configured keychain item = %v, want ErrNotFound", err)
	}
	rendered := fmt.Sprintf("%v %#v %s", res.Secret, res.Secret, res.Secret)
	if strings.Contains(rendered, "sk-keychain-verified-7788") {
		t.Fatalf("keychain secret rendered in formatting: %q", rendered)
	}
}
