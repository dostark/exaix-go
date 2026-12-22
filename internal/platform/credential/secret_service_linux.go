//go:build linux

package credential

import (
	"bytes"
	"context"
	"errors"
	"net"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"

	"github.com/dostark/exaix-go/internal/platform"
)

const (
	dbusUnixPrefix           = "unix:"
	dbusKeyPath              = "path"
	dbusKeyGUID              = "guid"
	dbusGUIDHexChars         = 32
	dbusPercentEscapeWidth   = 2
	dbusHexBase              = 16
	dbusHexByteBits          = 8
	minPrintableBusPathByte  = 0x20
	asciiDeleteByte          = 0x7f
	secretServiceBusName     = "org.freedesktop.secrets"
	secretServiceObjectPath  = dbus.ObjectPath("/org/freedesktop/secrets")
	secretRootPath           = dbus.ObjectPath("/")
	secretDefaultAlias       = "default"
	secretPlainAlgorithm     = "plain"
	secretAttrService        = "service"
	secretAttrUsername       = "username"
	secretLockedProperty     = "Locked"
	dbusPropertiesGetMethod  = "org.freedesktop.DBus.Properties.Get"
	secretCollectionIface    = "org.freedesktop.Secret.Collection"
	secretItemIface          = "org.freedesktop.Secret.Item"
	secretReadAliasMethod    = "org.freedesktop.Secret.Service.ReadAlias"
	secretSearchItemsMethod  = "org.freedesktop.Secret.Collection.SearchItems"
	secretOpenSessionMethod  = "org.freedesktop.Secret.Service.OpenSession"
	secretGetSecretsMethod   = "org.freedesktop.Secret.Service.GetSecrets"
	secretSessionCloseMethod = "org.freedesktop.Secret.Session.Close"
	expectedSingleMatchCount = 1
)

type dbusSecretValue struct {
	Session     dbus.ObjectPath
	Parameters  []byte
	Value       []byte
	ContentType string
}

type keychainSource struct {
	boot       platform.BootEnvironment
	uid        uint32
	timeout    time.Duration
	extraNames []string
}

var _ KeychainSource = keychainSource{}

// NewKeychainSource builds a bounded Linux Secret Service reader over a boot session-bus snapshot.
func NewKeychainSource(boot platform.BootEnvironment, uid uint32, extraKeyNames ...string) KeychainSource {
	return newKeychainSourceWithTimeout(boot, uid, DefaultCredentialLookupTimeout, extraKeyNames...)
}

func newKeychainSourceWithTimeout(
	boot platform.BootEnvironment, uid uint32, timeout time.Duration, extraKeyNames ...string,
) KeychainSource {
	if timeout <= 0 {
		timeout = DefaultCredentialLookupTimeout
	}
	return keychainSource{
		boot: boot, uid: uid, timeout: timeout, extraNames: validExtraCredentialNames(extraKeyNames),
	}
}

func (s keychainSource) Lookup(ctx context.Context, name string) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !ValidKeychainCredentialName(name) && !slices.Contains(s.extraNames, name) {
		return res, ErrUnavailable
	}
	socketPath, ok := parseUnixSessionBusPath(s.boot)
	if !ok {
		return res, ErrUnavailable
	}
	lookupCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	secret, err := s.fetchSecret(lookupCtx, socketPath, name)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if errors.Is(err, ErrNotFound) {
			return res, ErrNotFound
		}
		return res, ErrUnavailable
	}
	res.Secret = secret
	return res, nil
}

func (s keychainSource) fetchSecret(
	ctx context.Context, socketPath, name string,
) (Secret, error) {
	busConn, err := s.openPrivateConn(ctx, socketPath)
	if err != nil {
		return Secret{}, ErrUnavailable
	}
	defer func() { _ = busConn.Close() }()

	itemPath, err := findUnlockedDefaultItem(ctx, busConn, name)
	if err != nil {
		return Secret{}, err
	}
	return readItemSecret(ctx, busConn, itemPath)
}

// LookupAttributes reads the journal signing item selected by the exact attributes.
// It trims CR/LF around the returned value before validation and keeps named Lookup unchanged.
func (s keychainSource) LookupAttributes(ctx context.Context, query AttributeQuery) (LookupResult, error) {
	res := LookupResult{Source: SourceKeychain}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if !validAttributeQuery(query) {
		return res, ErrUnavailable
	}
	socketPath, ok := parseUnixSessionBusPath(s.boot)
	if !ok {
		return res, ErrUnavailable
	}
	lookupCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	secret, err := s.fetchAttributeSecret(lookupCtx, socketPath, query)
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if errors.Is(err, ErrNotFound) {
			return res, ErrNotFound
		}
		return res, ErrUnavailable
	}
	res.Secret = secret
	return res, nil
}

func (s keychainSource) fetchAttributeSecret(
	ctx context.Context, socketPath string, query AttributeQuery,
) (Secret, error) {
	busConn, err := s.openPrivateConn(ctx, socketPath)
	if err != nil {
		return Secret{}, ErrUnavailable
	}
	defer func() { _ = busConn.Close() }()

	itemPath, err := findUnlockedItem(ctx, busConn, attributeMap(query))
	if err != nil {
		return Secret{}, err
	}
	return readItemSecretTrimmed(ctx, busConn, itemPath)
}

func attributeMap(query AttributeQuery) map[string]string {
	return map[string]string{
		JournalSigningAttributeApplication: query.Application,
		JournalSigningAttributePurpose:     query.Purpose,
		JournalSigningAttributeWorkspace:   query.Workspace,
	}
}

func (s keychainSource) openPrivateConn(ctx context.Context, socketPath string) (*dbus.Conn, error) {
	deadline, hasDeadline := ctx.Deadline()
	var dialer net.Dialer
	rawConn, err := dialer.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, ErrUnavailable
	}
	if hasDeadline {
		if deadlineErr := rawConn.SetDeadline(deadline); deadlineErr != nil {
			_ = rawConn.Close()
			return nil, ErrUnavailable
		}
	}
	stopConn := context.AfterFunc(ctx, func() { _ = rawConn.Close() })
	busConn, err := dbus.NewConn(rawConn, dbus.WithContext(ctx))
	if err != nil {
		stopConn()
		_ = rawConn.Close()
		return nil, ErrUnavailable
	}
	uidText := strconv.FormatUint(uint64(s.uid), 10)
	if err := busConn.Auth([]dbus.Auth{dbus.AuthExternal(uidText)}); err != nil {
		stopConn()
		_ = busConn.Close()
		return nil, ErrUnavailable
	}
	if err := busConn.Hello(); err != nil {
		stopConn()
		_ = busConn.Close()
		return nil, ErrUnavailable
	}
	return busConn, nil
}

func findUnlockedDefaultItem(
	ctx context.Context, busConn *dbus.Conn, name string,
) (dbus.ObjectPath, error) {
	attrs := map[string]string{
		secretAttrService:  KeychainServiceName,
		secretAttrUsername: name,
	}
	return findUnlockedItem(ctx, busConn, attrs)
}

func findUnlockedItem(
	ctx context.Context, busConn *dbus.Conn, attrs map[string]string,
) (dbus.ObjectPath, error) {
	serviceObj := busConn.Object(secretServiceBusName, secretServiceObjectPath)
	var collectionPath dbus.ObjectPath
	if err := serviceObj.CallWithContext(
		ctx, secretReadAliasMethod, 0, secretDefaultAlias,
	).Store(&collectionPath); err != nil || !validSecretObjectPath(collectionPath) {
		return "", ErrUnavailable
	}
	if locked, err := readLockedProperty(ctx, busConn, collectionPath, secretCollectionIface); err != nil || locked {
		return "", ErrUnavailable
	}
	collObj := busConn.Object(secretServiceBusName, collectionPath)
	var items []dbus.ObjectPath
	if err := collObj.CallWithContext(
		ctx, secretSearchItemsMethod, 0, attrs,
	).Store(&items); err != nil {
		return "", ErrUnavailable
	}
	if len(items) == 0 {
		return "", ErrNotFound
	}
	if len(items) != expectedSingleMatchCount || !validSecretObjectPath(items[0]) {
		return "", ErrUnavailable
	}
	if locked, err := readLockedProperty(ctx, busConn, items[0], secretItemIface); err != nil || locked {
		return "", ErrUnavailable
	}
	return items[0], nil
}

func readLockedProperty(
	ctx context.Context, busConn *dbus.Conn, path dbus.ObjectPath, iface string,
) (bool, error) {
	obj := busConn.Object(secretServiceBusName, path)
	var prop dbus.Variant
	if err := obj.CallWithContext(
		ctx, dbusPropertiesGetMethod, 0, iface, secretLockedProperty,
	).Store(&prop); err != nil {
		return true, ErrUnavailable
	}
	locked, ok := prop.Value().(bool)
	if !ok {
		return true, ErrUnavailable
	}
	return locked, nil
}

func readItemSecret(
	ctx context.Context, busConn *dbus.Conn, itemPath dbus.ObjectPath,
) (Secret, error) {
	return readItemSecretFrom(ctx, busConn, itemPath, false)
}

func readItemSecretTrimmed(
	ctx context.Context, busConn *dbus.Conn, itemPath dbus.ObjectPath,
) (Secret, error) {
	return readItemSecretFrom(ctx, busConn, itemPath, true)
}

func readItemSecretFrom(
	ctx context.Context, busConn *dbus.Conn, itemPath dbus.ObjectPath, trimNewlines bool,
) (Secret, error) {
	serviceObj := busConn.Object(secretServiceBusName, secretServiceObjectPath)
	var sessionOut dbus.Variant
	var sessionPath dbus.ObjectPath
	if err := serviceObj.CallWithContext(
		ctx, secretOpenSessionMethod, 0, secretPlainAlgorithm, dbus.MakeVariant(""),
	).Store(&sessionOut, &sessionPath); err != nil || !validSecretObjectPath(sessionPath) {
		return Secret{}, ErrUnavailable
	}
	defer func() {
		if ctx.Err() == nil {
			sessionObj := busConn.Object(secretServiceBusName, sessionPath)
			_ = sessionObj.CallWithContext(ctx, secretSessionCloseMethod, 0).Err
		}
	}()

	var secrets map[dbus.ObjectPath]dbusSecretValue
	callErr := serviceObj.CallWithContext(
		ctx, secretGetSecretsMethod, 0, []dbus.ObjectPath{itemPath}, sessionPath,
	).Store(&secrets)
	defer clearSecretMap(secrets)
	if callErr != nil || len(secrets) != expectedSingleMatchCount {
		return Secret{}, ErrUnavailable
	}
	entry, ok := secrets[itemPath]
	if !ok || entry.Session != sessionPath {
		return Secret{}, ErrUnavailable
	}
	value := entry.Value
	if trimNewlines {
		value = bytes.Trim(value, "\r\n")
	}
	return NewSecretBytes(value)
}

func clearSecretMap(secrets map[dbus.ObjectPath]dbusSecretValue) {
	for _, entry := range secrets {
		clear(entry.Value)
		clear(entry.Parameters)
	}
}

func validSecretObjectPath(path dbus.ObjectPath) bool {
	return path.IsValid() && path != "" && path != secretRootPath
}

func parseUnixSessionBusPath(boot platform.BootEnvironment) (string, bool) {
	raw, found := boot.Lookup(EnvDBusSessionBusAddress)
	if !found || raw == "" || strings.Contains(raw, ";") {
		return "", false
	}
	rest, ok := strings.CutPrefix(raw, dbusUnixPrefix)
	if !ok || rest == "" {
		return "", false
	}
	var socketPath string
	hasGUID := false
	for part := range strings.SplitSeq(rest, ",") {
		if !applyUnixBusOption(part, &socketPath, &hasGUID) {
			return "", false
		}
	}
	return socketPath, validAbsoluteSocketPath(socketPath)
}

func applyUnixBusOption(part string, socketPath *string, hasGUID *bool) bool {
	key, val, hasEq := strings.Cut(part, "=")
	if !hasEq || key == "" || val == "" {
		return false
	}
	switch key {
	case dbusKeyPath:
		decoded, valid := unescapeDBusValue(val)
		if !valid || *socketPath != "" {
			return false
		}
		*socketPath = decoded
		return true
	case dbusKeyGUID:
		if *hasGUID || !validDBusGUID(val) {
			return false
		}
		*hasGUID = true
		return true
	default:
		return false
	}
}

func unescapeDBusValue(raw string) (string, bool) {
	var out []byte
	for i := 0; i < len(raw); i++ {
		if raw[i] != '%' {
			out = append(out, raw[i])
			continue
		}
		if i+dbusPercentEscapeWidth >= len(raw) {
			return "", false
		}
		decoded, err := strconv.ParseUint(raw[i+1:i+1+dbusPercentEscapeWidth], dbusHexBase, dbusHexByteBits)
		if err != nil {
			return "", false
		}
		out = append(out, byte(decoded))
		i += dbusPercentEscapeWidth
	}
	if !utf8.Valid(out) {
		return "", false
	}
	for _, b := range out {
		if b < minPrintableBusPathByte || b == asciiDeleteByte {
			return "", false
		}
	}
	return string(out), true
}

func validDBusGUID(raw string) bool {
	if len(raw) != dbusGUIDHexChars {
		return false
	}
	for i := range len(raw) {
		ch := raw[i]
		isDigit := ch >= '0' && ch <= '9'
		isHexLower := ch >= 'a' && ch <= 'f'
		isHexUpper := ch >= 'A' && ch <= 'F'
		if !isDigit && !isHexLower && !isHexUpper {
			return false
		}
	}
	return true
}

func validAbsoluteSocketPath(path string) bool {
	return path != "" && path != "/" && filepath.IsAbs(path) && filepath.Clean(path) == path
}
