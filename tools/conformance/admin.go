package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	adminSuite        = "admin"
	adminClassKept    = "kept"
	adminClassPlanned = "planned_difference"

	adminKindCommand  = "command"
	adminKindJournal  = "journal"
	adminKindLimits   = "limits"
	adminKindRegistry = "registry"
	adminKindMemory   = "memory"
	adminKindConfig   = "config-rows"

	adminOutputMember = "output"
	adminTypeMember   = "type"
)

// adminEnvelope is the recorded content of one admin conformance case.
type adminEnvelope struct {
	Class   string          `json:"class"`
	Kind    string          `json:"kind"`
	Command string          `json:"command,omitempty"`
	Args    []string        `json:"args,omitempty"`
	Output  json.RawMessage `json:"output"`
}

// adminReceiptValue is the reference value of one admin case: a receipt of its recorded output.
type adminReceiptValue struct {
	Class   string `json:"class"`
	Command string `json:"command,omitempty"`
	Kind    string `json:"kind"`
	SHA256  string `json:"sha256"`
}

// adminReceipt is the suite-level summary that the reference receipt test checks.
type adminReceipt struct {
	CaseCount int
	Kept      int
	Planned   int
	Commands  []string
	Kinds     []string
	Reference reference
}

// adminCommands returns the kept admin commands that the suite records.
func adminCommands() map[string]string {
	return map[string]string{
		"config set":              "write one override and journal config.updated",
		"config unset":            "append a null override",
		"config history":          "list override history",
		"config rollback":         "append the historical value",
		"config compact":          "keep one row per key",
		"config lock add":         "lock one key",
		"config lock remove":      "unlock one key",
		"config lock list":        "list locked keys",
		"config block add":        "add a block pattern",
		"config block remove":     "remove a block pattern",
		"config block list":       "list block patterns",
		"memory search":           "rank memory entries",
		"memory project list":     "list project memory",
		"memory project show":     "show one project memory",
		"memory execution list":   "list execution memory",
		"memory execution show":   "show one execution memory",
		"memory global show":      "show global memory",
		"memory global learnings": "list global learnings",
		"memory global stats":     "show global memory statistics",
		"memory rebuild-index":    "rebuild the derived index",
		"memory delete":           "tombstone one entry",
		"cost report":             "print the cost table",
	}
}

// adminCredentialKeys names the configuration keys that must never carry a value in the fixture.
func adminCredentialKeys() []string {
	return []string{
		"api_key", "apikey", "secret", "password", "credential", "credentials",
		"private_key", "auth_token", "access_token", "refresh_token", "client_secret",
	}
}

// replayAdmin validates one admin case and returns the receipt of its recorded output.
func replayAdmin(item suiteCase) (outcome, bool) {
	value, err := adminOutcome(item)
	if err != nil {
		return outcome{Kind: kindError, Category: "replay: " + err.Error()}, true
	}
	return outcome{Kind: kindValue, Value: value}, true
}

func adminOutcome(item suiteCase) (adminReceiptValue, error) {
	envelope, decoded, err := decodeAdminEnvelope(item.Input.Content)
	if err != nil {
		return adminReceiptValue{}, err
	}
	if validationErr := validateAdminEnvelope(envelope, decoded); validationErr != nil {
		return adminReceiptValue{}, validationErr
	}
	canonicalOutput, err := canonicalJSONValue(decoded[adminOutputMember])
	if err != nil {
		return adminReceiptValue{}, err
	}
	digest := sha256.Sum256(canonicalOutput)
	receipt := adminReceiptValue{
		Class: envelope.Class, Kind: envelope.Kind,
		SHA256: hex.EncodeToString(digest[:]),
	}
	if envelope.Kind == adminKindCommand || envelope.Kind == adminKindJournal {
		receipt.Command = envelope.Command
	}
	return receipt, nil
}

// decodeAdminEnvelope decodes the recorded content and returns its envelope and decoded output members.
func decodeAdminEnvelope(content string) (adminEnvelope, map[string]any, error) {
	var envelope adminEnvelope
	decoder := json.NewDecoder(strings.NewReader(content))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return adminEnvelope{}, nil, fmt.Errorf("envelope: %w", err)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(content), &raw); err != nil {
		return adminEnvelope{}, nil, fmt.Errorf("envelope: %w", err)
	}
	if len(envelope.Output) == 0 {
		return adminEnvelope{}, nil, errors.New("envelope has no output")
	}
	var output any
	outputDecoder := json.NewDecoder(bytes.NewReader(envelope.Output))
	outputDecoder.UseNumber()
	if err := outputDecoder.Decode(&output); err != nil {
		return adminEnvelope{}, nil, fmt.Errorf("output: %w", err)
	}
	decoded := map[string]any{adminOutputMember: output}
	return envelope, decoded, nil
}

// validateAdminEnvelope checks the class, kind, command and per-kind shape of one admin case.
func validateAdminEnvelope(envelope adminEnvelope, decoded map[string]any) error {
	if envelope.Class != adminClassKept && envelope.Class != adminClassPlanned {
		return fmt.Errorf("invalid class %q", envelope.Class)
	}
	switch envelope.Kind {
	case adminKindCommand:
		if _, ok := adminCommands()[envelope.Command]; !ok {
			return fmt.Errorf("unknown command %q", envelope.Command)
		}
	case adminKindJournal:
		if envelope.Command == "" {
			return errors.New("journal case has no command")
		}
	case adminKindLimits:
		return validateAdminLimits(decoded[adminOutputMember])
	case adminKindRegistry:
		return validateAdminRegistry(decoded[adminOutputMember])
	case adminKindMemory:
		return validateAdminMemory(decoded[adminOutputMember])
	case adminKindConfig:
		return validateAdminConfigRows(decoded[adminOutputMember])
	default:
		return fmt.Errorf("invalid kind %q", envelope.Kind)
	}
	return rejectAdminCredentials(decoded[adminOutputMember])
}

func validateAdminLimits(value any) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("limits output is not an object")
	}
	for _, key := range []string{
		"hard_limit", "warn_threshold", "cli_debounce_window_ms", "cli_debounce_max_writes",
		"history_default", "history_max",
	} {
		number, ok := object[key].(json.Number)
		if !ok || number.String() == "0" {
			return fmt.Errorf("limits output lacks %s", key)
		}
	}
	for _, key := range []string{"pattern_wildcard", "checksum_key"} {
		text, ok := object[key].(string)
		if !ok || text == "" {
			return fmt.Errorf("limits output lacks %s", key)
		}
	}
	return rejectAdminCredentials(value)
}

func validateAdminRegistry(value any) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("registry output is not an object")
	}
	settings, ok := object["settings"].([]any)
	if !ok || len(settings) == 0 {
		return errors.New("registry output has no settings")
	}
	count, ok := object["count"].(json.Number)
	if !ok {
		return errors.New("registry output has no count")
	}
	parsed, err := count.Int64()
	if err != nil || parsed != int64(len(settings)) {
		return errors.New("registry count does not match its settings")
	}
	registry := l1.NewAdminConfigRegistry()
	seen := map[string]bool{}
	for _, entry := range settings {
		key, err := validateAdminRegistrySetting(entry, registry)
		if err != nil {
			return err
		}
		if seen[key] {
			return fmt.Errorf("duplicate registry key %q", key)
		}
		seen[key] = true
	}
	return rejectAdminCredentials(value)
}

func validateAdminRegistrySetting(entry any, registry *l1.ConfigRegistry) (string, error) {
	item, ok := entry.(map[string]any)
	if !ok {
		return "", errors.New("registry setting is not an object")
	}
	key, ok := item["key"].(string)
	if !ok || key == "" {
		return "", errors.New("registry setting has no key")
	}
	if typ, ok := item[adminTypeMember].(string); !ok || typ == "" {
		return "", fmt.Errorf("registry setting %s has no type", key)
	}
	if err := validateAdminRegistryMetadata(item, key, registry); err != nil {
		return "", err
	}
	return key, nil
}

func validateAdminRegistryMetadata(item map[string]any, key string, registry *l1.ConfigRegistry) error {
	definition, found := registry.Definition(key)
	rawEdition, hasEdition := item["edition"]
	rawTier, hasTier := item["tier"]
	if !hasEdition && !hasTier {
		return nil
	}
	if !found {
		return fmt.Errorf("registry setting %s is not registered", key)
	}
	if hasEdition {
		edition, err := adminStringList(rawEdition, key)
		if err != nil {
			return err
		}
		if !slices.Equal(edition, definition.Edition) {
			return fmt.Errorf("registry setting %s edition differs from the registry", key)
		}
	}
	if hasTier {
		tier, ok := rawTier.(string)
		if !ok || tier == "" {
			return fmt.Errorf("registry setting %s has an invalid tier", key)
		}
		if tier != string(registry.ResolveTier(key)) {
			return fmt.Errorf("registry setting %s tier differs from the registry", key)
		}
	}
	return nil
}

func adminStringList(value any, key string) ([]string, error) {
	items, ok := value.([]any)
	if !ok {
		return nil, fmt.Errorf("registry setting %s edition is not an array", key)
	}
	edition := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := item.(string)
		if !ok || text == "" {
			return nil, fmt.Errorf("registry setting %s edition has an invalid value", key)
		}
		edition = append(edition, text)
	}
	return edition, nil
}

func validateAdminMemory(value any) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("memory output is not an object")
	}
	if format, ok := object["format"].(string); !ok || format == "" {
		return errors.New("memory output has no format")
	}
	return rejectAdminCredentials(value)
}

func validateAdminConfigRows(value any) error {
	object, ok := value.(map[string]any)
	if !ok {
		return errors.New("config rows output is not an object")
	}
	if _, ok := object["overrides"].([]any); !ok {
		return errors.New("config rows output has no overrides")
	}
	for _, key := range []string{"history_limit_default", "history_limit_max"} {
		if _, ok := object[key].(json.Number); !ok {
			return fmt.Errorf("config rows output lacks %s", key)
		}
	}
	return rejectAdminCredentials(value)
}

// rejectAdminCredentials refuses an output that carries a credential-bearing key with a value.
func rejectAdminCredentials(value any) error {
	forbidden := adminCredentialKeys()
	stack := []any{value}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch typed := current.(type) {
		case map[string]any:
			children, err := adminCredentialChildren(typed, forbidden)
			if err != nil {
				return err
			}
			stack = append(stack, children...)
		case []any:
			stack = append(stack, typed...)
		}
	}
	return nil
}

func adminCredentialChildren(object map[string]any, forbidden []string) ([]any, error) {
	children := make([]any, 0, len(object))
	for key, child := range object {
		if slices.Contains(forbidden, strings.ToLower(key)) && adminCredentialPresent(child) {
			return nil, fmt.Errorf("credential-bearing key %q", key)
		}
		children = append(children, child)
	}
	return children, nil
}

func adminCredentialPresent(value any) bool {
	switch typed := value.(type) {
	case nil:
		return false
	case string:
		return typed != ""
	case []any:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

// canonicalJSONValue renders one decoded JSON value in canonical member order.
func canonicalJSONValue(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// AdminSuiteReceipt replays the admin suite and returns its receipt.
func AdminSuiteReceipt(directory string) (adminReceipt, error) {
	loaded, err := LoadSuite(directory)
	if err != nil {
		return adminReceipt{}, err
	}
	if loaded.Name != adminSuite {
		return adminReceipt{}, fmt.Errorf("suite %s is not the admin suite", loaded.Name)
	}
	subject, ok := subjects()[adminSuite]
	if !ok {
		return adminReceipt{}, errors.New("admin subject is not registered")
	}
	result, err := Replay(loaded, subject, nil)
	if err != nil {
		return adminReceipt{}, err
	}
	if result.Unported != 0 {
		return adminReceipt{}, fmt.Errorf("admin suite has %d unported cases", result.Unported)
	}
	return buildAdminReceipt(loaded)
}

func buildAdminReceipt(loaded suite) (adminReceipt, error) {
	receipt := adminReceipt{CaseCount: len(loaded.Cases), Reference: loaded.Reference}
	commands := map[string]bool{}
	kinds := map[string]bool{}
	for _, item := range loaded.Cases {
		envelope, _, err := decodeAdminEnvelope(item.Input.Content)
		if err != nil {
			return adminReceipt{}, fmt.Errorf("case %s: %w", item.ID, err)
		}
		if envelope.Class == adminClassKept {
			receipt.Kept++
		} else {
			receipt.Planned++
		}
		if envelope.Command != "" {
			commands[envelope.Command] = true
		}
		kinds[envelope.Kind] = true
	}
	for name := range adminCommands() {
		if !commands[name] {
			return adminReceipt{}, fmt.Errorf("admin suite lacks command case %q", name)
		}
	}
	receipt.Commands = sortedStringSet(commands)
	receipt.Kinds = sortedStringSet(kinds)
	return receipt, nil
}

func sortedStringSet(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}
