// Command parsers replays the recorded YAML and TOML decision cases.
//
// Boundary: tool. It reads the recorded parser cases and writes nothing.
package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	exitFailure     = 1
	schema          = 1
	parserErrorKind = "error"
)

type expected struct {
	Kind  schemas.ValueKind `json:"kind"`
	Value json.RawMessage   `json:"value"`
	Error string            `json:"error"`
}

type reference struct {
	Kind  schemas.ValueKind `json:"kind"`
	Value any               `json:"value"`
}

type testCase struct {
	Parser     string    `json:"parser"`
	ID         string    `json:"id"`
	Input      string    `json:"input"`
	Path       []string  `json:"path"`
	Candidates []string  `json:"candidates"`
	Target     string    `json:"target"`
	Expected   expected  `json:"expected"`
	D28        bool      `json:"d28"`
	Reference  reference `json:"reference"`
}

type document struct {
	SchemaVersion int        `json:"schema_version"`
	Cases         []testCase `json:"cases"`
}

type value = schemas.Value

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
	var doc document
	// #nosec G304,G703 -- The case path is fixed under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return doc, err
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return doc, err
	}
	if doc.SchemaVersion != schema {
		return doc, errors.New("unsupported case schema")
	}
	return doc, nil
}

func run(cases document) error {
	for _, item := range cases.Cases {
		if item.D28 && item.Reference.Kind == "" {
			return fmt.Errorf("%s: D28 case has no reference outcome", item.ID)
		}
		switch item.Parser {
		case "glob":
			if err := runGlobCase(item); err != nil {
				return fmt.Errorf("%s: %w", item.ID, err)
			}
		case "regex":
			if err := runRegexCase(item); err != nil {
				return fmt.Errorf("%s: %w", item.ID, err)
			}
		default:
			if err := runDataCase(item); err != nil {
				return fmt.Errorf("%s: %w", item.ID, err)
			}
		}
	}
	return nil
}

func runGlobCase(item testCase) error {
	matches := make([]string, 0)
	for _, candidate := range item.Candidates {
		matched, err := readtools.MatchGlob(item.Input, candidate)
		if err != nil {
			if item.Expected.Kind == parserErrorKind {
				if err.Error() != item.Expected.Error {
					return fmt.Errorf("error %q != %q", err.Error(), item.Expected.Error)
				}
				return nil
			}
			return err
		}
		if matched {
			matches = append(matches, candidate)
		}
	}
	if item.Expected.Kind == parserErrorKind {
		return fmt.Errorf("expected a %s error", item.Expected.Error)
	}
	slices.Sort(matches)
	return compareStringList(item.Expected, matches)
}

func compareStringList(want expected, got []string) error {
	var expectedList []string
	if err := json.Unmarshal(want.Value, &expectedList); err != nil {
		return err
	}
	if !slices.Equal(got, expectedList) {
		return fmt.Errorf("matches %v != %v", got, expectedList)
	}
	return nil
}

func runRegexCase(item testCase) error {
	compiled, err := regexp.Compile(item.Input)
	if item.Expected.Kind == parserErrorKind {
		if err == nil {
			return fmt.Errorf("expected a %s error", item.Expected.Error)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if item.Expected.Kind != "bool" {
		return fmt.Errorf("unsupported regex expectation %s", item.Expected.Kind)
	}
	var want bool
	if err := json.Unmarshal(item.Expected.Value, &want); err != nil {
		return err
	}
	if got := compiled.MatchString(item.Target); got != want {
		return fmt.Errorf("match %t != %t", got, want)
	}
	return nil
}

func runDataCase(item testCase) error {
	actual, err := parseCase(item)
	if err != nil {
		if item.Expected.Kind == parserErrorKind && item.Expected.Error == "syntax" && isSyntaxError(err) {
			return nil
		}
		return err
	}
	if item.Expected.Kind == parserErrorKind {
		return fmt.Errorf("expected a %s error", item.Expected.Error)
	}
	return compare(item.Expected, actual)
}

func isSyntaxError(err error) bool {
	var validation *schemas.ValidationError
	return errors.As(err, &validation) &&
		len(validation.Issues) == 1 && validation.Issues[0].Code == schemas.IssueSyntaxError
}

func parseCase(item testCase) (value, error) {
	var decoded value
	var err error
	limits := schemas.DefaultLimits()
	switch item.Parser {
	case "yaml":
		decoded, err = schemas.DecodeYAML([]byte(item.Input), limits)
	case "toml":
		decoded, err = schemas.DecodeTOML([]byte(item.Input), limits)
	default:
		return value{}, fmt.Errorf("unknown parser %s", item.Parser)
	}
	if err != nil {
		return value{}, err
	}
	return schemas.SelectPath(decoded, item.Path), nil
}

func compare(want expected, got value) error {
	if want.Kind != got.Kind {
		return fmt.Errorf("kind %s != %s", want.Kind, got.Kind)
	}
	switch want.Kind {
	case schemas.KindNull, schemas.KindAbsent:
		return nil
	case schemas.KindString:
		return compareString(want, got.Text)
	case schemas.KindBool:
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
	if want.Kind == schemas.KindInt || want.Kind == schemas.KindFloat {
		text = normalizeNumber(want.Kind, text)
	}
	if text != got.Text && text != got.Number {
		return fmt.Errorf("value %q != %q", text, first(got.Text, got.Number))
	}
	return nil
}

func normalizeNumber(kind schemas.ValueKind, text string) string {
	if kind == schemas.KindInt {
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
