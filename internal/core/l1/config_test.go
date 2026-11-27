package l1_test

import (
	"context"
	"embed"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

//go:embed testdata/reference
var referenceFiles embed.FS

const (
	referencePath = "testdata/reference/"
	inputName     = "exa.config.toml"
)

var errFakeRead = errors.New("fake read failure")

// fakeReader serves one in-memory file under its base name.
type fakeReader struct {
	name string
	data []byte
	err  error
}

func (f fakeReader) ReadConfigFile(_ context.Context, name string) ([]byte, error) {
	if f.err != nil {
		return nil, f.err
	}
	if name != f.name {
		return nil, errFakeRead
	}
	return f.data, nil
}

func referenceInput(t *testing.T, id string) []byte {
	t.Helper()
	data, err := referenceFiles.ReadFile(referencePath + id + "/" + inputName)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestConfigLoadResolvesAuthoredRoot(t *testing.T) {
	tests := []struct {
		name         string
		input        []byte
		wantLevel    leaf.LogLevel
		wantRoot     string
		wantAbsolute bool
	}{
		{"pinned debug case", referenceInput(t, "config-explicit-root"), leaf.LogLevelDebug, "workspace", false},
		{
			"pinned warn case", referenceInput(t, "config-explicit-root-alternate"),
			leaf.LogLevelWarn, "nested/alternate", false,
		},
		{"root omitted", []byte("[system]\nlog_level = \"error\"\n"), leaf.LogLevelError, ".", false},
		{"dot root", []byte("[system]\nroot = \".\"\n"), leaf.LogLevelInfo, ".", false},
		{"unclean root", []byte("[system]\nroot = \"a/./b/../c\"\n"), leaf.LogLevelInfo, "a/c", false},
		{"root above the file directory", []byte("[system]\nroot = \"../up\"\n"), leaf.LogLevelInfo, "../up", false},
		{"absolute root is not retained", []byte("[system]\nroot = \"/srv/exaix\"\n"), leaf.LogLevelInfo, "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := l1.LoadConfigFile(t.Context(), fakeReader{name: inputName, data: tt.input}, inputName)
			if err != nil {
				t.Fatal(err)
			}
			if got.LogLevel != tt.wantLevel || got.Root != tt.wantRoot || got.RootAbsolute != tt.wantAbsolute {
				t.Errorf("got %+v, want level %q root %q absolute %v", got, tt.wantLevel, tt.wantRoot, tt.wantAbsolute)
			}
		})
	}
}

func TestConfigLoadReturnsTypedFailures(t *testing.T) {
	t.Run("invalid field keeps path and code", func(t *testing.T) {
		reader := fakeReader{name: inputName, data: referenceInput(t, "config-invalid-field")}
		_, err := l1.LoadConfigFile(t.Context(), reader, inputName)
		var invalid *schemas.ValidationError
		if !errors.As(err, &invalid) || len(invalid.Issues) != 1 {
			t.Fatalf("error = %v, want one validation issue", err)
		}
		issue := invalid.Issues[0]
		if issue.Path.String() != "system.log_level" || issue.Code != schemas.IssueInvalidValue {
			t.Errorf("issue = %s %s, want system.log_level invalid_value", issue.Path, issue.Code)
		}
	})
	t.Run("missing system table is invalid", func(t *testing.T) {
		_, err := l1.LoadConfigFile(t.Context(), fakeReader{name: inputName, data: []byte("")}, inputName)
		var invalid *schemas.ValidationError
		if !errors.As(err, &invalid) || len(invalid.Issues) != 1 || invalid.Issues[0].Path.String() != "system" {
			t.Fatalf("error = %v, want one issue at system", err)
		}
	})
	t.Run("malformed document is a validation failure", func(t *testing.T) {
		reader := fakeReader{name: inputName, data: []byte("[system\nroot =")}
		_, err := l1.LoadConfigFile(t.Context(), reader, inputName)
		if _, ok := errors.AsType[*schemas.ValidationError](err); !ok {
			t.Fatalf("error = %v, want a validation error", err)
		}
	})
	t.Run("read failure passes through unchanged", func(t *testing.T) {
		_, err := l1.LoadConfigFile(t.Context(), fakeReader{err: errFakeRead}, inputName)
		if !errors.Is(err, errFakeRead) {
			t.Fatalf("error = %v, want the reader error", err)
		}
	})
	t.Run("nil reader fails without panic", func(t *testing.T) {
		if _, err := l1.LoadConfigFile(t.Context(), nil, inputName); err == nil {
			t.Fatal("nil reader was accepted")
		}
	})
}
