package l0

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestAciDocsMeetLimits(t *testing.T) {
	t.Parallel()
	defaultTools := CoreExecutionTools()
	if len(defaultTools) != 10 {
		t.Fatalf("default tools = %d, want 10", len(defaultTools))
	}
	enabledTools := CoreExecutionTools(CoreExecutionOptions{RunCommandEnabled: true})
	if len(enabledTools) != 11 {
		t.Fatalf("enabled tools = %d, want 11", len(enabledTools))
	}
	for _, set := range []struct {
		name  string
		tools []Tool
	}{
		{"default", defaultTools},
		{"run_command enabled", enabledTools},
	} {
		for _, tool := range set.tools {
			t.Run(set.name+"/"+tool.Name, func(t *testing.T) {
				t.Parallel()
				assertAciDocMeetsLimits(t, tool)
			})
		}
	}
}

func assertAciDocMeetsLimits(t *testing.T, tool Tool) {
	t.Helper()
	doc := tool.AciDoc
	if doc == nil {
		t.Fatal("no document")
	}
	within := func(t *testing.T, name, text string, low, high int) {
		t.Helper()
		if count := utf8.RuneCountInString(text); count < low || count > high {
			t.Errorf("%s has %d runes, want %d..%d", name, count, low, high)
		}
	}
	input := func(t *testing.T, name string, value map[string]any) {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil || value == nil || len(value) > 16 || utf8.RuneCount(raw) > 1000 {
			t.Errorf("%s = %s, %v", name, raw, err)
		}
	}
	within(t, "summary", doc.Summary, 10, 200)
	within(t, "when to use", doc.WhenToUse, 10, 600)
	within(t, "when not to use", doc.WhenNotToUse, 10, 600)
	within(t, "output", doc.Example.Output, 1, 1000)
	within(t, "rationale", doc.Example.Rationale, 10, 400)
	within(t, "why wrong", doc.AntiExample.WhyWrong, 10, 400)
	input(t, "example input", doc.Example.Input)
	input(t, "anti-example input", doc.AntiExample.Input)
	raw, err := json.Marshal(tool)
	if err != nil || strings.Contains(string(raw), doc.Summary) {
		t.Errorf("the provider form of the tool carries the document: %s, %v", raw, err)
	}
}

// aciGuidanceSHA256 is the digest of the text that the frozen TypeScript renderer gives for the ten tools.
const aciGuidanceSHA256 = "f26c66b3a6bcb433c424f4f961293aab68973c45d93b2f084b289a7a59834368"

func TestRenderAciDocFragments(t *testing.T) {
	t.Parallel()
	const moveFragment = "### move_file\n" +
		"Summary: \"Moves or renames a file from one path to another, removing the source.\"\n" +
		"When to use: \"Use to relocate or rename a file while keeping its content unchanged.\"\n" +
		"When NOT to use: \"Do not use to duplicate a file while keeping the original in place — use copy_file; " +
		"move_file always removes the source path.\"\n" +
		"Side effects: portal\n" +
		"Example input: {\"from\":\"src/old_name.ts\",\"to\":\"src/new_name.ts\"}\n" +
		"Example output: \"{\\\"from\\\":\\\"src/old_name.ts\\\",\\\"to\\\":\\\"src/new_name.ts\\\"}\"\n" +
		"Example rationale: \"Renames a file in place after choosing a clearer name, " +
		"without a separate delete step.\"\n" +
		"Anti-example input (do NOT do this): {\"from\":\"src/a.ts\"}\n" +
		"Anti-example why wrong: \"move_file requires both from and to — to is missing entirely, " +
		"leaving no destination.\""
	tools := CoreExecutionTools()
	if one, cut := RenderAciDocFragments(tools, []string{"move_file", "unknown"}, 4096); one != moveFragment || cut {
		t.Fatalf("fragment = %s, truncated %t\nwant %s", one, cut, moveFragment)
	}
	patch, _ := RenderAciDocFragments(tools, []string{"patch_file"}, 4096)
	if !strings.Contains(patch,
		`Example input: {"path":"src/greeting.ts","replace":"return `+"`Hi there, ${name}!`"+`;","search":`) {
		t.Errorf("example keys are not sorted: %s", patch)
	}
	all, cut := RenderAciDocFragments(tools, CoreExecutionToolNames(), 1<<20)
	if digest := fmt.Sprintf("%x", sha256.Sum256([]byte(all))); digest != aciGuidanceSHA256 || cut {
		t.Errorf("guidance of all tools = %s, truncated %t, want %s\n%s", digest, cut, aciGuidanceSHA256, all)
	}
	assertAciFragmentBounds(t, tools[0])
}

func TestRenderAciDocFragmentsIncludesRunCommand(t *testing.T) {
	t.Parallel()
	options := CoreExecutionOptions{RunCommandEnabled: true}
	text, cut := RenderAciDocFragments(CoreExecutionTools(options), CoreExecutionToolNames(options), 1<<20)
	if cut {
		t.Fatal("enabled guidance reported truncation")
	}
	if !strings.Contains(text, "### run_command\n") {
		t.Fatalf("enabled guidance has no run_command fragment: %s", text)
	}
}

func assertAciFragmentBounds(t *testing.T, base Tool) {
	t.Helper()
	sized := func(name string, size int) Tool {
		tool := base
		doc := *tool.AciDoc
		tool.Name, doc.Summary = name, strings.Repeat("é", size)
		tool.AciDoc = &doc
		return tool
	}
	small, _ := RenderAciDocFragments([]Tool{sized("a", 1)}, []string{"a"}, 4096)
	third, _ := RenderAciDocFragments([]Tool{sized("c", 1)}, []string{"c"}, 4096)
	size := utf8.RuneCountInString(small)
	mixed := []Tool{sized("a", 1), sized("b", 100), sized("c", 1)}
	if text, cut := RenderAciDocFragments(mixed, []string{"a", "b", "c"}, 2*size); text != small+"\n\n"+third || !cut {
		t.Errorf("guidance = %s, truncated %t, want a and c", text, cut)
	}
	if text, cut := RenderAciDocFragments(mixed, []string{"a"}, size-1); text != "" || !cut {
		t.Errorf("one rune less than the fragment = %q, truncated %t", text, cut)
	}
	if text, cut := RenderAciDocFragments([]Tool{sized("a", 5000)}, []string{"a"}, 1<<20); text != "" || !cut {
		t.Errorf("a fragment over the fragment limit = %d bytes, truncated %t", len(text), cut)
	}
	if text, cut := RenderAciDocFragments([]Tool{{Name: "a"}}, []string{"a"}, 4096); text != "" || cut {
		t.Errorf("a tool without a document = %q, truncated %t", text, cut)
	}
}
