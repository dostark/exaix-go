package schemas

import (
	"slices"
	"testing"
	"time"
)

func TestComputeConfigFilesHashDeterministicAndSensitive(t *testing.T) {
	base := map[string][]byte{
		"go.mod":       []byte("module example.com/app\n\ngo 1.24\n"),
		"package.json": []byte(`{"name":"app"}`),
	}
	first := ComputeConfigFilesHash(base)
	second := ComputeConfigFilesHash(map[string][]byte{
		"package.json": []byte(`{"name":"app"}`),
		"go.mod":       []byte("module example.com/app\n\ngo 1.24\n"),
	})
	if first == "" || first != second {
		t.Fatalf("ComputeConfigFilesHash = %q vs %q, want identical non-empty digests", first, second)
	}

	modified := ComputeConfigFilesHash(map[string][]byte{
		"go.mod":       []byte("module example.com/app\n\ngo 1.25\n"),
		"package.json": []byte(`{"name":"app"}`),
	})
	if modified == first {
		t.Fatalf("ComputeConfigFilesHash did not change on file content mutation: %q", modified)
	}

	removed := ComputeConfigFilesHash(map[string][]byte{
		"go.mod": []byte("module example.com/app\n\ngo 1.24\n"),
	})
	if removed == first {
		t.Fatalf("ComputeConfigFilesHash did not change when file removed: %q", removed)
	}

	empty := ComputeConfigFilesHash(nil)
	if empty == "" || empty == first {
		t.Fatalf("ComputeConfigFilesHash(nil) = %q, want distinct non-empty digest", empty)
	}
}

type detectCardCase struct {
	name      string
	files     map[string][]byte
	wantLangs []string
	wantBuild string
	wantTest  string
	wantLint  string
}

func TestDetectKnowledgeCardByLanguage(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	nodePkg := `{"name":"web","scripts":{"build":"vite build","test":"vitest","lint":"eslint ."}}`
	tests := []detectCardCase{
		{
			name:      "go",
			files:     map[string][]byte{"go.mod": []byte("module example.com/demo\n")},
			wantLangs: []string{"go"},
			wantBuild: "go build ./...",
			wantTest:  "go test ./...",
			wantLint:  "go vet ./...",
		},
		{
			name:      "node with scripts",
			files:     map[string][]byte{"package.json": []byte(nodePkg)},
			wantLangs: []string{"node"},
			wantBuild: "npm run build",
			wantTest:  "npm test",
			wantLint:  "npm run lint",
		},
		{
			name:      "node without scripts",
			files:     map[string][]byte{"package.json": []byte(`{"name":"bare"}`)},
			wantLangs: []string{"node"},
			wantTest:  "npm test",
		},
		{
			name:      "python",
			files:     map[string][]byte{"pyproject.toml": []byte("[project]\nname = \"svc\"\n")},
			wantLangs: []string{"python"},
			wantTest:  "pytest",
			wantLint:  "ruff check .",
		},
		{
			name:      "rust",
			files:     map[string][]byte{"Cargo.toml": []byte("[package]\nname = \"crate\"\n")},
			wantLangs: []string{"rust"},
			wantBuild: "cargo build",
			wantTest:  "cargo test",
			wantLint:  "cargo clippy",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			card := DetectKnowledgeCard("demo", tc.files, []string{"cmd", "internal", "cmd"}, now)
			assertDetectedKnowledgeCard(t, card, tc)
		})
	}
}

func assertDetectedKnowledgeCard(t *testing.T, card KnowledgeCard, tc detectCardCase) {
	t.Helper()
	if card.SchemaVersion != KnowledgeCardSchemaVersion || card.Portal != "demo" {
		t.Fatalf("unexpected header: schema=%d portal=%q", card.SchemaVersion, card.Portal)
	}
	if card.GeneratedAt != "2026-12-31T16:00:00Z" {
		t.Fatalf("GeneratedAt = %q, want 2026-12-31T16:00:00Z", card.GeneratedAt)
	}
	if wantHash := ComputeConfigFilesHash(tc.files); card.ConfigFilesHash != wantHash {
		t.Fatalf("ConfigFilesHash = %q, want %q", card.ConfigFilesHash, wantHash)
	}
	if !slices.Equal(card.Languages, tc.wantLangs) {
		t.Fatalf("Languages = %v, want %v", card.Languages, tc.wantLangs)
	}
	wantCmds := KnowledgeCardCommands{Build: tc.wantBuild, Test: tc.wantTest, Lint: tc.wantLint}
	if card.Commands != wantCmds {
		t.Fatalf("Commands = %+v, want %+v", card.Commands, wantCmds)
	}
	if !slices.Equal(card.TopLevelDirs, []string{"cmd", "internal"}) {
		t.Fatalf("TopLevelDirs = %v, want [cmd internal]", card.TopLevelDirs)
	}
}

func TestFixKnowledgeCardSanitizesControlChars(t *testing.T) {
	now := time.Date(2026, 12, 31, 16, 0, 0, 0, time.UTC)
	card := DetectKnowledgeCard("demo", nil, []string{
		"cmd",
		"bad\ndir",
		"bad\rdir",
		"\x1b[31mred",
		"null\x00byte",
		"tab\tdir",
		"internal",
	}, now)
	if !slices.Equal(card.TopLevelDirs, []string{"cmd", "internal"}) {
		t.Fatalf("TopLevelDirs = %q, want [cmd internal]", card.TopLevelDirs)
	}
}
