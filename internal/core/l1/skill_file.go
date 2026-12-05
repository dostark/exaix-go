package l1

import (
	"errors"
	"fmt"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	skillFrontmatterSchema = "skill_folder.SkillFrontmatterSchema"
	skillSidecarSchema     = "skill_folder.SkillSidecarSchema"
)

// ErrSkillFileInvalid reports a SKILL.md or exaix.yaml file that the kept skill folder schemas refuse.
var ErrSkillFileInvalid = errors.New("skill_file_invalid")

// DecodeSkillFile decodes the frontmatter of one SKILL.md file. It splits the file with the blueprint delimiter rule.
func DecodeSkillFile(raw []byte) (schemas.SkillFrontmatter, error) {
	frontmatter, _, found := splitFrontmatter(string(raw))
	if !found {
		return schemas.SkillFrontmatter{}, ErrSkillFileInvalid
	}
	return decodeSkillSchema[schemas.SkillFrontmatter](skillFrontmatterSchema, []byte(frontmatter))
}

// DecodeSkillSidecar decodes one exaix.yaml skill sidecar file.
func DecodeSkillSidecar(raw []byte) (schemas.SkillSidecar, error) {
	return decodeSkillSchema[schemas.SkillSidecar](skillSidecarSchema, raw)
}

func decodeSkillSchema[T any](schema string, raw []byte) (T, error) {
	var zero T
	decode, ok := schemas.Decoders()[schema]
	if !ok {
		return zero, fmt.Errorf("%w: %s is not registered", ErrSkillFileInvalid, schema)
	}
	value, err := decode(raw, schemas.DefaultLimits())
	if err != nil {
		return zero, fmt.Errorf("%w: %w", ErrSkillFileInvalid, err)
	}
	typed, ok := value.(T)
	if !ok {
		return zero, fmt.Errorf("%w: %s returned %T", ErrSkillFileInvalid, schema, value)
	}
	return typed, nil
}
