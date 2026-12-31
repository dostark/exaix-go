package l1

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// ResolvedSkillsSchemaV1 is the only version of the skills slot.
	ResolvedSkillsSchemaV1 = 1

	maxResolvedSkills       = 256
	maxResolvedSkillIDBytes = 128
	skillDigestPrefix       = "sha256:"
)

// SkillDigest returns the lowercase hex SHA-256 digest of a raw SKILL.md file.
func SkillDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// FormatSkillDigest formats a hex SHA-256 skill digest with the canonical sha256: prefix.
func FormatSkillDigest(digest string) string {
	if digest == "" {
		return ""
	}
	if strings.HasPrefix(digest, skillDigestPrefix) {
		return digest
	}
	return skillDigestPrefix + digest
}

// ErrInvalidResolvedSkills reports a skills slot that has no valid form.
var ErrInvalidResolvedSkills = errors.New("invalid_resolved_skills")

// ResolvedSkill names one skill that planning used. SHA256 is the digest of its raw SKILL.md bytes.
type ResolvedSkill struct {
	ID       string `json:"id"`
	SHA256   string `json:"sha256"`
	Critical bool   `json:"critical"`
}

// ResolvedSkillsState is the content of the skills slot of one run. The list can be empty.
type ResolvedSkillsState struct {
	SchemaVersion int             `json:"schema_version"`
	Skills        []ResolvedSkill `json:"skills"`
}

// The wire types have pointers, so that the decoder finds a member that is missing or null.
type resolvedSkillWire struct {
	ID       *string `json:"id"`
	SHA256   *string `json:"sha256"`
	Critical *bool   `json:"critical"`
}

type resolvedSkillsWire struct {
	SchemaVersion *int                 `json:"schema_version"`
	Skills        *[]resolvedSkillWire `json:"skills"`
}

// EncodeResolvedSkillsState returns the slot bytes of a valid state.
func EncodeResolvedSkillsState(state ResolvedSkillsState) ([]byte, error) {
	if !validResolvedSkills(state) {
		return nil, ErrInvalidResolvedSkills
	}
	if state.Skills == nil {
		state.Skills = []ResolvedSkill{}
	}
	return json.Marshal(state)
}

// DecodeResolvedSkillsState decodes slot bytes. It refuses an unknown, duplicate, missing or null member.
func DecodeResolvedSkillsState(raw []byte) (ResolvedSkillsState, error) {
	var wire resolvedSkillsWire
	if schemas.DecodeJSONStruct(raw, &wire, schemas.DefaultLimits(), true) != nil ||
		wire.SchemaVersion == nil || wire.Skills == nil {
		return ResolvedSkillsState{}, ErrInvalidResolvedSkills
	}
	state := ResolvedSkillsState{
		SchemaVersion: *wire.SchemaVersion, Skills: make([]ResolvedSkill, 0, len(*wire.Skills)),
	}
	for _, skill := range *wire.Skills {
		if skill.ID == nil || skill.SHA256 == nil || skill.Critical == nil {
			return ResolvedSkillsState{}, ErrInvalidResolvedSkills
		}
		state.Skills = append(state.Skills, ResolvedSkill{
			ID: *skill.ID, SHA256: *skill.SHA256, Critical: *skill.Critical,
		})
	}
	if !validResolvedSkills(state) {
		return ResolvedSkillsState{}, ErrInvalidResolvedSkills
	}
	return state, nil
}

func validResolvedSkills(state ResolvedSkillsState) bool {
	if state.SchemaVersion != ResolvedSkillsSchemaV1 || len(state.Skills) > maxResolvedSkills {
		return false
	}
	seen := make(map[string]struct{}, len(state.Skills))
	for _, skill := range state.Skills {
		_, duplicate := seen[skill.ID]
		_, digestErr := leaf.ParseDigest(skill.SHA256)
		if skill.ID == "" || len(skill.ID) > maxResolvedSkillIDBytes || !utf8.ValidString(skill.ID) ||
			duplicate || digestErr != nil {
			return false
		}
		seen[skill.ID] = struct{}{}
	}
	return true
}
