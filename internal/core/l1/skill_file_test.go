package l1_test

import (
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
)

const (
	skillFixtureDir  = "../../schemas/testdata/authored/skills"
	skillFixtureName = "technical-writing"
)

func TestDecodeSkillFileAndSidecar(t *testing.T) {
	source, err := platform.OpenSkillSource(skillFixtureDir, "tenant", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	raw, err := source.ReadSkillFile(t.Context(), skillFixtureName, platform.SkillFileName)
	if err != nil {
		t.Fatal(err)
	}
	frontmatter, err := l1.DecodeSkillFile(raw)
	if err != nil || frontmatter.Name != skillFixtureName {
		t.Fatalf("DecodeSkillFile = %+v, %v", frontmatter, err)
	}
	for _, bad := range []string{"# no frontmatter\n", "---\nname: [\n---\n"} {
		if _, badErr := l1.DecodeSkillFile([]byte(bad)); !errors.Is(badErr, l1.ErrSkillFileInvalid) {
			t.Fatalf("DecodeSkillFile(%q) error = %v, want ErrSkillFileInvalid", bad, badErr)
		}
	}

	sidecarRaw, err := source.ReadSkillFile(t.Context(), skillFixtureName, platform.SkillSidecarFileName)
	if err != nil {
		t.Fatal(err)
	}
	sidecar, err := l1.DecodeSkillSidecar(sidecarRaw)
	if err != nil || len(sidecar.Triggers.Value.Keywords.Value) == 0 {
		t.Fatalf("DecodeSkillSidecar = %+v, %v", sidecar, err)
	}
	if _, badErr := l1.DecodeSkillSidecar([]byte("unknown_key: 1\n")); !errors.Is(badErr, l1.ErrSkillFileInvalid) {
		t.Fatalf("unknown sidecar key error = %v, want ErrSkillFileInvalid", badErr)
	}
}
