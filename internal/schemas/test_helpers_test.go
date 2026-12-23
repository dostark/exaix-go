package schemas

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func globFiles(t *testing.T, dir, pattern string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join("testdata", "authored", dir, pattern))
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures under %s/%s: %v", dir, pattern, err)
	}
	return files
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(raw)
}

func frontmatterOf(t *testing.T, path string) string {
	t.Helper()
	text := readFile(t, path)
	rest, found := strings.CutPrefix(text, "---\n")
	if !found {
		t.Fatalf("%s has no frontmatter", path)
	}
	block, _, found := strings.Cut(rest, "\n---")
	if !found {
		t.Fatalf("%s frontmatter is not closed", path)
	}
	return block
}

func valueToAny(v Value) any {
	switch v.Kind {
	case KindNull:
		return nil
	case KindBool:
		return v.Bool
	case KindString:
		return v.Text
	case KindInt, KindFloat:
		if f, err := strconv.ParseFloat(v.Number, floatBits); err == nil {
			return f
		}
		return v.Number
	case KindList:
		out := make([]any, 0, len(v.Items))
		for _, item := range v.Items {
			out = append(out, valueToAny(item))
		}
		return out
	case KindMap:
		out := make(map[string]any, len(v.Fields))
		for k, item := range v.Fields {
			out[k] = valueToAny(item)
		}
		return out
	default:
		return nil
	}
}
