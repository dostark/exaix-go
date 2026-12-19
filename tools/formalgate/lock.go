package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
)

const (
	sha256HexLength = 64
	toolName        = "provright"
	corpusRunner    = "provright-corpus"
	pluginFileName  = "FormalGateFacts.dll"
	lockDir         = "tools/formalgate"
	jsonNull        = "null"
)

type lockAsset struct {
	Archive  string            `json:"archive"`
	SHA256   string            `json:"sha256"`
	Binaries map[string]string `json:"binaries"`
}

type lockPlugin struct {
	Archive   string `json:"archive"`
	SHA256    string `json:"sha256"`
	DLL       string `json:"dll"`
	DLLSHA256 string `json:"dll_sha256"`
}

type lockCorpus struct {
	Archive string `json:"archive"`
	SHA256  string `json:"sha256"`
}

type toolLock struct {
	Version         string               `json:"version"`
	Tag             string               `json:"tag"`
	DafnyVersion    string               `json:"dafny_version"`
	SourceDateEpoch int64                `json:"source_date_epoch"`
	BaseURL         string               `json:"base_url"`
	Assets          map[string]lockAsset `json:"assets"`
	Plugin          lockPlugin           `json:"plugin"`
	Corpus          lockCorpus           `json:"corpus"`
}

func decodeStrictJSON(data []byte, into any) error {
	if err := checkDuplicateJSONKeys(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(into); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func checkDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	return scanJSONValue(decoder)
}

func scanJSONValue(decoder *json.Decoder) error {
	token, err := decoder.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		return scanJSONObject(decoder)
	case '[':
		return scanJSONArray(decoder)
	default:
		return fmt.Errorf("unexpected JSON delimiter %q", delim)
	}
}

func scanJSONObject(decoder *json.Decoder) error {
	seen := map[string]struct{}{}
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		key, ok := token.(string)
		if !ok {
			return errors.New("object key is not a string")
		}
		if _, exists := seen[key]; exists {
			return fmt.Errorf("duplicate key %q", key)
		}
		seen[key] = struct{}{}
		if err := scanJSONValue(decoder); err != nil {
			return err
		}
	}
	_, err := decoder.Token()
	return err
}

func scanJSONArray(decoder *json.Decoder) error {
	for decoder.More() {
		if err := scanJSONValue(decoder); err != nil {
			return err
		}
	}
	_, err := decoder.Token()
	return err
}

func requireJSONFields(data []byte, fields []string) error {
	raw, err := rawJSONObject(data)
	if err != nil {
		return err
	}
	for _, field := range fields {
		value, ok := raw[field]
		if !ok {
			return fmt.Errorf("missing required field %q", field)
		}
		if bytes.Equal(bytes.TrimSpace(value), []byte(jsonNull)) {
			return fmt.Errorf("required field %q is null", field)
		}
	}
	return nil
}

func rejectNullOptionalField(data []byte, field string) error {
	raw, err := rawJSONObject(data)
	if err != nil {
		return err
	}
	if value, ok := raw[field]; ok && bytes.Equal(bytes.TrimSpace(value), []byte(jsonNull)) {
		return fmt.Errorf("field %q is null", field)
	}
	return nil
}

func rawJSONObject(data []byte) (map[string]json.RawMessage, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	return raw, nil
}

func decodeLock(data []byte) (toolLock, error) {
	var lock toolLock
	fields := []string{
		commandVersion, "tag", "dafny_version", "source_date_epoch", "base_url",
		"assets", "plugin", commandCorpus,
	}
	if err := requireJSONFields(data, fields); err != nil {
		return lock, fmt.Errorf("decode lock.json: %w", err)
	}
	if err := decodeStrictJSON(data, &lock); err != nil {
		return lock, fmt.Errorf("decode lock.json: %w", err)
	}
	if err := validateLock(lock); err != nil {
		return lock, fmt.Errorf("invalid lock.json: %w", err)
	}
	return lock, nil
}

func validateLock(lock toolLock) error {
	if err := validateLockMetadata(lock); err != nil {
		return err
	}
	if err := validateLockAssets(lock.Assets); err != nil {
		return err
	}
	if err := validatePlugin(lock.Plugin); err != nil {
		return fmt.Errorf("plugin: %w", err)
	}
	if !safeArchiveName(lock.Corpus.Archive) || !isSHA256Hex(lock.Corpus.SHA256) {
		return errors.New("corpus archive or digest is invalid")
	}
	return nil
}

func validateLockMetadata(lock toolLock) error {
	if !safePathSegment(lock.Version) || !safePathSegment(lock.Tag) {
		return errors.New("version and tag must be safe path segments")
	}
	if strings.TrimSpace(lock.DafnyVersion) == "" || lock.SourceDateEpoch < 0 {
		return errors.New("blank dafny_version or negative source date epoch")
	}
	base, err := url.Parse(lock.BaseURL)
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return errors.New("base_url must be an absolute http or https URL")
	}
	return nil
}

func validateLockAssets(assets map[string]lockAsset) error {
	if len(assets) == 0 {
		return errors.New("assets must be non-empty")
	}
	for host, asset := range assets {
		if !supportedHost(host) {
			return fmt.Errorf("unsupported host %q", host)
		}
		if err := validateAsset(asset); err != nil {
			return fmt.Errorf("asset %s: %w", host, err)
		}
	}
	return nil
}

func validateAsset(asset lockAsset) error {
	if !safeArchiveName(asset.Archive) || !isSHA256Hex(asset.SHA256) {
		return errors.New("archive or digest is invalid")
	}
	if len(asset.Binaries) != 2 || !isSHA256Hex(asset.Binaries[toolName]) ||
		!isSHA256Hex(asset.Binaries[corpusRunner]) {
		return errors.New("binaries must name provright and provright-corpus with SHA-256 digests")
	}
	return nil
}

func validatePlugin(plugin lockPlugin) error {
	if !safeArchiveName(plugin.Archive) || !isSHA256Hex(plugin.SHA256) ||
		plugin.DLL != pluginFileName || !isSHA256Hex(plugin.DLLSHA256) {
		return errors.New("plugin archive, DLL name, or digest is invalid")
	}
	return nil
}

func supportedHost(host string) bool {
	switch host {
	case "linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64":
		return true
	default:
		return false
	}
}

func safeArchiveName(name string) bool {
	return safePathSegment(name)
}

func safePathSegment(name string) bool {
	if name == "" || name != strings.TrimSpace(name) || name == "." || name == ".." ||
		strings.HasPrefix(name, ".") {
		return false
	}
	return !strings.ContainsAny(name, `/\`) && !strings.Contains(name, "..")
}

func isSHA256Hex(value string) bool {
	if len(value) != sha256HexLength {
		return false
	}
	for _, r := range value {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
