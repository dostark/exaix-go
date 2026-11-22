// Command parsers replays the recorded YAML and TOML decision cases.
//
// Boundary: tool. It reads the recorded parser cases and writes nothing.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/pelletier/go-toml/v2"
)

const (
	exitFailure = 1
	schema      = 1
	kindString  = "string"
)

type expected struct {
	Kind  string          `json:"kind"`
	Value json.RawMessage `json:"value"`
	Error string          `json:"error"`
}

type reference struct {
	Kind  string `json:"kind"`
	Value any    `json:"value"`
}

type testCase struct {
	Parser    string    `json:"parser"`
	ID        string    `json:"id"`
	Input     string    `json:"input"`
	Path      []string  `json:"path"`
	Expected  expected  `json:"expected"`
	D28       bool      `json:"d28"`
	Reference reference `json:"reference"`
}

type document struct {
	SchemaVersion int        `json:"schema_version"`
	Cases         []testCase `json:"cases"`
}

type value struct {
	Kind   string
	Number string
	Text   string
	Bool   bool
	Items  []value
	Fields map[string]value
}

func main() {
	path := "port/decisions/parser_cases.json"
	if len(os.Args) > 1 {
		path = os.Args[1]
	}
	cases, err := load(path)
	if err != nil {
		fail(err)
	}
	if err := run(cases); err != nil {
		fail(err)
	}
	fmt.Printf("parsers: ok (%d cases)\n", len(cases.Cases))
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(exitFailure)
}

func load(path string) (document, error) {
	var value document
	// #nosec G304,G703 -- The case path is fixed under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	if value.SchemaVersion != schema {
		return value, errors.New("unsupported case schema")
	}
	return value, nil
}

func run(cases document) error {
	for _, item := range cases.Cases {
		if item.D28 && item.Reference.Kind == "" {
			return fmt.Errorf("%s: D28 case has no reference outcome", item.ID)
		}
		actual, err := parseCase(item)
		if err != nil {
			if item.Expected.Kind == "error" && item.Expected.Error == "syntax" {
				continue
			}
			return fmt.Errorf("%s: %w", item.ID, err)
		}
		if item.Expected.Kind == "error" {
			return fmt.Errorf("%s: expected a %s error", item.ID, item.Expected.Error)
		}
		if err := compare(item.Expected, actual); err != nil {
			return fmt.Errorf("%s: %w", item.ID, err)
		}
	}
	return nil
}

func parseCase(item testCase) (value, error) {
	switch item.Parser {
	case "yaml":
		var decoded any
		if err := yaml.Unmarshal([]byte(item.Input), &decoded); err != nil {
			return value{}, fmt.Errorf("yaml: %w", err)
		}
		return selectPath(normalize(decoded), item.Path), nil
	case "toml":
		var decoded map[string]any
		if err := toml.Unmarshal([]byte(item.Input), &decoded); err != nil {
			return value{}, fmt.Errorf("toml: %w", err)
		}
		return selectPath(normalize(decoded), item.Path), nil
	default:
		return value{}, fmt.Errorf("unknown parser %s", item.Parser)
	}
}

func selectPath(current value, path []string) value {
	for _, key := range path {
		next, ok := current.Fields[key]
		if !ok {
			return value{Kind: "absent"}
		}
		current = next
	}
	return current
}

func normalize(raw any) value {
	switch item := raw.(type) {
	case nil:
		return value{Kind: "null"}
	case string:
		return value{Kind: kindString, Text: item}
	case bool:
		return value{Kind: "bool", Bool: item}
	case map[string]any:
		fields := map[string]value{}
		for key, child := range item {
			fields[key] = normalize(child)
		}
		return value{Kind: "map", Fields: fields}
	case []any:
		items := make([]value, 0, len(item))
		for _, child := range item {
			items = append(items, normalize(child))
		}
		return value{Kind: "list", Items: items}
	default:
		return normalizeScalar(item)
	}
}

func normalizeScalar(raw any) value {
	switch item := raw.(type) {
	case int:
		return value{Kind: "int", Number: strconv.Itoa(item)}
	case int64:
		return value{Kind: "int", Number: strconv.FormatInt(item, 10)}
	case uint64:
		return value{Kind: "int", Number: strconv.FormatUint(item, 10)}
	case float64:
		return value{Kind: "float", Number: strconv.FormatFloat(item, 'g', -1, 64)}
	case time.Time:
		return value{Kind: "datetime", Text: item.UTC().Format(time.RFC3339)}
	case toml.LocalDateTime:
		return value{Kind: "local_datetime", Text: item.String()}
	case toml.LocalDate:
		return value{Kind: "date", Text: item.String()}
	case toml.LocalTime:
		return value{Kind: "time", Text: item.String()}
	default:
		return value{Kind: kindString, Text: fmt.Sprint(item)}
	}
}

func compare(want expected, got value) error {
	if want.Kind != got.Kind {
		return fmt.Errorf("kind %s != %s", want.Kind, got.Kind)
	}
	switch want.Kind {
	case "null", "absent":
		return nil
	case kindString:
		return compareString(want, got.Text)
	case "bool":
		return compareBool(want, got.Bool)
	default:
		return compareScalar(want, got)
	}
}

func compareString(want expected, text string) error {
	var expectedText string
	if err := json.Unmarshal(want.Value, &expectedText); err != nil {
		return err
	}
	if expectedText != text {
		return fmt.Errorf("value %q != %q", expectedText, text)
	}
	return nil
}

func compareBool(want expected, flag bool) error {
	var expectedFlag bool
	if err := json.Unmarshal(want.Value, &expectedFlag); err != nil {
		return err
	}
	if expectedFlag != flag {
		return fmt.Errorf("value %t != %t", expectedFlag, flag)
	}
	return nil
}

func compareScalar(want expected, got value) error {
	var text string
	if err := json.Unmarshal(want.Value, &text); err != nil {
		return err
	}
	if want.Kind == "int" || want.Kind == "float" {
		text = normalizeNumber(want.Kind, text)
	}
	if text != got.Text && text != got.Number {
		return fmt.Errorf("value %q != %q", text, first(got.Text, got.Number))
	}
	return nil
}

func normalizeNumber(kind, text string) string {
	if kind == "int" {
		if number, err := strconv.ParseInt(text, 10, 64); err == nil {
			return strconv.FormatInt(number, 10)
		}
	}
	return text
}

func first(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
