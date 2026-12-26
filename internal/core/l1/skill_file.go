package l1

import (
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrSkillFileInvalid reports a SKILL.md or exaix.yaml file that the kept skill folder schemas refuse.
var ErrSkillFileInvalid = errors.New("skill_file_invalid")

// DecodeSkillFile decodes the frontmatter of one SKILL.md file. It splits the file with the blueprint delimiter rule.
func DecodeSkillFile(raw []byte) (schemas.SkillFrontmatter, error) {
	frontmatter, _, found := splitFrontmatter(string(raw))
	if !found {
		return schemas.SkillFrontmatter{}, ErrSkillFileInvalid
	}
	value, err := schemas.DecodeSkillFrontmatter([]byte(frontmatter), schemas.DefaultLimits())
	if err != nil {
		return schemas.SkillFrontmatter{}, fmt.Errorf("%w: %w", ErrSkillFileInvalid, err)
	}
	return value, nil
}

// DecodeSkillSidecar decodes one exaix.yaml skill sidecar file.
func DecodeSkillSidecar(raw []byte) (schemas.SkillSidecar, error) {
	value, err := schemas.DecodeSkillSidecar(raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.SkillSidecar{}, fmt.Errorf("%w: %w", ErrSkillFileInvalid, err)
	}
	return value, nil
}
