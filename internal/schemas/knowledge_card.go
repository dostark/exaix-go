package schemas

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	// KnowledgeCardSchemaVersion is the current JSON schema version for Tier 1 knowledge.json cards.
	KnowledgeCardSchemaVersion = 1
	// KnowledgeCardFileName is the workspace metadata filename for a portal's Tier 1 repo card.
	KnowledgeCardFileName = "knowledge.json"

	configFileCargoTOML     = "Cargo.toml"
	configFileGoMod         = "go.mod"
	configFilePackageJSON   = "package.json"
	configFilePyprojectTOML = "pyproject.toml"

	langGo     = "go"
	langNode   = "node"
	langPython = "python"
	langRust   = "rust"

	cmdGoBuild   = "go build ./..."
	cmdGoTest    = "go test ./..."
	cmdGoLint    = "go vet ./..."
	cmdNodeBuild = "npm run build"
	cmdNodeTest  = "npm test"
	cmdNodeLint  = "npm run lint"
	cmdPyTest    = "pytest"
	cmdPyLint    = "ruff check ."
	cmdRustBuild = "cargo build"
	cmdRustTest  = "cargo test"
	cmdRustLint  = "cargo clippy"
)

// KnowledgeCardCommands holds detected build, test, and lint commands for a portal repository.
type KnowledgeCardCommands struct {
	Build string `json:"build,omitempty"`
	Test  string `json:"test,omitempty"`
	Lint  string `json:"lint,omitempty"`
}

// KnowledgeCard is the zero-LLM Tier 1 repository card written to workspace Portals/<portal>/knowledge.json.
type KnowledgeCard struct {
	SchemaVersion   int                   `json:"schema_version"`
	Portal          string                `json:"portal"`
	ConfigFilesHash string                `json:"config_files_hash"`
	GeneratedAt     string                `json:"generated_at"`
	Languages       []string              `json:"languages"`
	ConfigFiles     []string              `json:"config_files"`
	TopLevelDirs    []string              `json:"top_level_dirs,omitempty"`
	Commands        KnowledgeCardCommands `json:"commands"`
}

// KnowledgeConfigFileNames returns the sorted list of repository config filenames inspected for Tier 1 cards.
func KnowledgeConfigFileNames() []string {
	return []string{
		configFileCargoTOML,
		configFileGoMod,
		configFilePackageJSON,
		configFilePyprojectTOML,
	}
}

// ComputeConfigFilesHash returns a deterministic SHA-256 hex digest over the sorted config file map.
func ComputeConfigFilesHash(files map[string][]byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)

	hasher := sha256.New()
	for _, name := range names {
		data := files[name]
		_, _ = hasher.Write([]byte(name))
		_, _ = hasher.Write([]byte{0})
		_, _ = hasher.Write([]byte(strconv.Itoa(len(data))))
		_, _ = hasher.Write([]byte{0})
		_, _ = hasher.Write(data)
		_, _ = hasher.Write([]byte{0})
	}
	return hex.EncodeToString(hasher.Sum(nil))
}

// DetectKnowledgeCard constructs a deterministic Tier 1 KnowledgeCard from inspected config files and directories.
func DetectKnowledgeCard(
	portal string, configFiles map[string][]byte, topLevelDirs []string, now time.Time,
) KnowledgeCard {
	presentFiles := sortedMapKeys(configFiles)
	langs, cmds := detectLanguagesAndCommands(configFiles)
	dirs := sortedUniqueStrings(topLevelDirs)

	return KnowledgeCard{
		SchemaVersion:   KnowledgeCardSchemaVersion,
		Portal:          portal,
		ConfigFilesHash: ComputeConfigFilesHash(configFiles),
		GeneratedAt:     now.UTC().Format(time.RFC3339),
		Languages:       langs,
		ConfigFiles:     presentFiles,
		TopLevelDirs:    dirs,
		Commands:        cmds,
	}
}

func detectLanguagesAndCommands(files map[string][]byte) ([]string, KnowledgeCardCommands) {
	langs := []string{}
	var cmds KnowledgeCardCommands

	if _, ok := files[configFileGoMod]; ok {
		langs = append(langs, langGo)
		mergeCommands(&cmds, KnowledgeCardCommands{
			Build: cmdGoBuild,
			Test:  cmdGoTest,
			Lint:  cmdGoLint,
		})
	}
	if data, ok := files[configFilePackageJSON]; ok {
		langs = append(langs, langNode)
		mergeCommands(&cmds, detectNodeCommands(data))
	}
	if _, ok := files[configFilePyprojectTOML]; ok {
		langs = append(langs, langPython)
		mergeCommands(&cmds, KnowledgeCardCommands{
			Test: cmdPyTest,
			Lint: cmdPyLint,
		})
	}
	if _, ok := files[configFileCargoTOML]; ok {
		langs = append(langs, langRust)
		mergeCommands(&cmds, KnowledgeCardCommands{
			Build: cmdRustBuild,
			Test:  cmdRustTest,
			Lint:  cmdRustLint,
		})
	}
	slices.Sort(langs)
	return langs, cmds
}

func detectNodeCommands(raw []byte) KnowledgeCardCommands {
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	cmds := KnowledgeCardCommands{Test: cmdNodeTest}
	if err := json.Unmarshal(raw, &pkg); err != nil {
		return cmds
	}
	if strings.TrimSpace(pkg.Scripts["build"]) != "" {
		cmds.Build = cmdNodeBuild
	}
	if strings.TrimSpace(pkg.Scripts["lint"]) != "" {
		cmds.Lint = cmdNodeLint
	}
	return cmds
}

func mergeCommands(dst *KnowledgeCardCommands, src KnowledgeCardCommands) {
	if dst.Build == "" {
		dst.Build = src.Build
	}
	if dst.Test == "" {
		dst.Test = src.Test
	}
	if dst.Lint == "" {
		dst.Lint = src.Lint
	}
}

func sortedMapKeys(files map[string][]byte) []string {
	keys := make([]string, 0, len(files))
	for name := range files {
		keys = append(keys, name)
	}
	slices.Sort(keys)
	return keys
}

func sortedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if hasControlRune(value) {
			continue
		}
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			out = append(out, trimmed)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}
