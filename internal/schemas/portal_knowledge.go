package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyMessage = "message"
)

const (
	// Config keys.
	keyRole              = "role"
	keyLineCount         = "lineCount"
	keyResponsibility    = "responsibility"
	keyKeyFiles          = "keyFiles"
	keyEvidenceCount     = "evidenceCount"
	keyPackageManager    = "packageManager"
	keyConfigFile        = "configFile"
	keyKeyDependencies   = "keyDependencies"
	keyFile              = "file"
	keySignature         = "signature"
	keyDoc               = "doc"
	keyPageRankScore     = "pageRankScore"
	keyPrimaryLanguage   = "primaryLanguage"
	keyFramework         = "framework"
	keyLayers            = "layers"
	keyConventions       = "conventions"
	keyFrom2             = "from"
	keyTo                = "to"
	keyGatheredAt        = "gatheredAt"
	keyHeadCommitSha     = "headCommitSha"
	keyFullAnalysis      = "fullAnalysis"
	keyArchOverview      = "architectureOverview"
	keyDependenciesPK    = "dependencies"
	keyPackages          = "packages"
	keyTechStack         = "techStack"
	keySymbolMap         = "symbolMap"
	keyStats             = "stats"
	keyAstDiagnostics    = "astDiagnostics"
	keyTestInfo          = "testInfo"
	keyLicenses          = "licenses"
	keyVulnerabilities   = "vulnerabilities"
	keyGitHistory        = "gitHistory"
	keyRelationships     = "relationships"
	keyID3               = "id"
	keyLabel             = "label"
	keyDetail            = "detail"
	keyScoreKnow         = "score"
	keyReference         = "reference"
	keyCore              = "core"
	keyRelevant          = "relevant"
	keyContentKnow       = "content"
	keyBudgetUsedTokens  = "budgetUsedTokens"
	keyTestFramework     = "testFramework"
	keyBuildTool         = "buildTool"
	keyTotalFiles        = "totalFiles"
	keyTotalDirectories  = "totalDirectories"
	keyTotalLinesOfCode  = "totalLinesOfCode"
	keyExtensionDist     = "extensionDistribution"
	keyDurationMsKnow    = "durationMs"
	keyFilesScanned      = "filesScanned"
	keyFilesRead         = "filesRead"
	keyArchInferenceFail = "architectureInferenceFailed"
	keySymbolSourceFiles = "symbolSourceFilesScanned"
	keyEvidence          = "evidence"
	keyVersionKnow       = "version"
	keyPurpose2          = "purpose"

	// Names.
	edgeFileImportsFile = "file_imports_file_internal"

	// Other.
	// Portal knowledge.
	gitCommitShaLength = 40
)

func confidenceLevels() []string {
	return []string{string(levelLow), string(levelMedium), string(levelHigh)}
}

func fileRoles() []string {
	return []string{
		"entrypoint", "config", "schema", "test-helper", "core-service", "routing", "types", "migration", "build",
	}
}

func conventionCategories() []string {
	return []string{"naming", "structure", "testing", "imports", "error-handling", "typing", "other"}
}

func packageManagers() []string {
	return []string{"npm", "deno", "pip", "cargo", "go", "maven", "other"}
}

// level is a three-step scale that portal knowledge uses for confidence and severity counts.
type level string

const (
	levelLow    level = "low"
	levelMedium level = "medium"
	levelHigh   level = "high"
)

// FileSignificance marks a file that matters to a portal.
type FileSignificance struct {
	Path        string
	Role        string
	Description string
	LineCount   Field[int]
}

// ArchitectureLayer names one layer of a portal.
type ArchitectureLayer struct {
	Name           string
	Paths          []string
	Responsibility string
	KeyFiles       []string
}

// CodeConvention records one convention of a portal.
type CodeConvention struct {
	Name          string
	Description   string
	Examples      []string
	Category      string
	EvidenceCount int
	Confidence    string
}

// KeyDependency is one important dependency of a portal.
type KeyDependency struct {
	Name    string
	Version Field[string]
	Purpose Field[string]
}

// DependencyInfo describes the dependencies of one package manager config.
type DependencyInfo struct {
	PackageManager  string
	ConfigFile      string
	KeyDependencies []KeyDependency
}

// SymbolEntry is one symbol of a portal symbol map.
type SymbolEntry struct {
	Name          string
	Kind          string
	File          string
	Signature     string
	Doc           Field[string]
	PageRankScore Field[float64]
}

// MonorepoPackage is one package of a monorepo portal.
type MonorepoPackage struct {
	Name            string
	Path            string
	PrimaryLanguage string
	Framework       Field[string]
	Layers          []ArchitectureLayer
	Conventions     []CodeConvention
}

// PortalKnowledgeRelationship is one edge of the portal graph.
type PortalKnowledgeRelationship struct {
	From string
	To   string
	Kind string
}

// TechStack names the main tools of a portal.
type TechStack struct {
	PrimaryLanguage string
	Framework       Field[string]
	TestFramework   Field[string]
	BuildTool       Field[string]
}

// PortalStats counts the files of a portal.
type PortalStats struct {
	TotalFiles            int
	TotalDirectories      int
	TotalLinesOfCode      Field[int]
	ExtensionDistribution map[string]int
}

// PortalAnalysisMetadata records how a portal analysis ran.
type PortalAnalysisMetadata struct {
	DurationMs                  int
	Mode                        string
	FilesScanned                int
	FilesRead                   int
	ArchitectureInferenceFailed Field[bool]
	SymbolSourceFilesScanned    Field[int]
}

// PortalKnowledge is the knowledge that an analysis gathered about a portal. The optional report
// sections keep their validated values.
type PortalKnowledge struct {
	Portal               string
	GatheredAt           string
	Version              int
	HeadCommitSha        Field[string]
	FullAnalysis         Field[bool]
	ArchitectureOverview string
	Layers               []ArchitectureLayer
	KeyFiles             []FileSignificance
	Conventions          []CodeConvention
	Dependencies         []DependencyInfo
	Packages             Field[[]MonorepoPackage]
	TechStack            TechStack
	SymbolMap            []SymbolEntry
	Stats                PortalStats
	Metadata             PortalAnalysisMetadata
	AstDiagnostics       Field[Value]
	TestInfo             Field[Value]
	Licenses             Field[Value]
	Vulnerabilities      Field[Value]
	GitHistory           Field[Value]
	Relationships        Field[[]PortalKnowledgeRelationship]
}

// PortalKnowledgeRelevanceEntry is one retrieved piece of portal knowledge. Retrieval keeps
// the reference that says where the entry came from.
type PortalKnowledgeRelevanceEntry struct {
	Kind      string
	ID        string
	Label     string
	Detail    string
	Score     float64
	Reference string
}

// PortalKnowledgeRelevanceResult is the knowledge selected for one request.
type PortalKnowledgeRelevanceResult struct {
	Core             string
	Relevant         []PortalKnowledgeRelevanceEntry
	Content          string
	BudgetUsedTokens int
	Inclusion        string
}

func registerPortalKnowledgeDecoders(registry map[string]Decoder) {
	prefix := "portal_knowledge."
	registry[prefix+"FileSignificanceSchema"] = structuredDecoder(decodeFileSignificanceValue)
	registry[prefix+"ArchitectureLayerSchema"] = structuredDecoder(decodeArchitectureLayerValue)
	registry[prefix+"CodeConventionSchema"] = structuredDecoder(decodeCodeConventionValue)
	registry[prefix+"DependencyInfoSchema"] = structuredDecoder(decodeDependencyInfoValue)
	registry[prefix+"SymbolEntrySchema"] = structuredDecoder(decodeSymbolEntryValue)
	registry[prefix+"MonorepoPackageSchema"] = structuredDecoder(decodeMonorepoPackageValue)
	registry[prefix+"PortalKnowledgeRelationshipSchema"] = structuredDecoder(decodeKnowledgeRelationshipValue)
	registry[prefix+"PortalKnowledgeSchema"] = structuredDecoder(decodePortalKnowledgeValue)
	registry[prefix+"PortalKnowledgeRelevanceEntrySchema"] = structuredDecoder(decodeRelevanceEntryValue)
	registry[prefix+"PortalKnowledgeRelevanceResultSchema"] = structuredDecoder(decodeRelevanceResultValue)
}

func decodeFileSignificanceValue(val Value, base Path) (FileSignificance, error) {
	known := []string{keyPath, keyRole, keyDescription, keyLineCount}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FileSignificance{}, &ValidationError{Issues: issues}
	}
	var out FileSignificance
	out.Path, issues = requireBounded(kept, keyPath, 1, 0, base, issues)
	out.Role, issues = requireEnum(kept, keyRole, oneOf("file role", fileRoles()...), base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.LineCount, issues = optionalIntField(kept, keyLineCount, minInt(1), base, issues)
	if len(issues) > 0 {
		return FileSignificance{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeArchitectureLayerValue(val Value, base Path) (ArchitectureLayer, error) {
	known := []string{keyName, keyPaths, keyResponsibility, keyKeyFiles}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ArchitectureLayer{}, &ValidationError{Issues: issues}
	}
	var out ArchitectureLayer
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Paths, issues = requireStringSlice(kept, keyPaths, base, issues)
	out.Responsibility, issues = requireBounded(kept, keyResponsibility, 1, 0, base, issues)
	out.KeyFiles, issues = requireStringSlice(kept, keyKeyFiles, base, issues)
	if len(issues) > 0 {
		return ArchitectureLayer{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeCodeConventionValue(val Value, base Path) (CodeConvention, error) {
	known := []string{keyName, keyDescription, keyExamples2, keyCategoryMem, keyEvidenceCount, keyConfidenceMem}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return CodeConvention{}, &ValidationError{Issues: issues}
	}
	var out CodeConvention
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Examples, issues = requireStringSlice(kept, keyExamples2, base, issues)
	out.Category, issues = requireEnum(
		kept, keyCategoryMem, oneOf("convention category", conventionCategories()...), base, issues,
	)
	out.EvidenceCount, issues = requireIntBounded(kept, keyEvidenceCount, minInt(1), base, issues)
	out.Confidence, issues = requireEnum(
		kept, keyConfidenceMem, oneOf("confidence", confidenceLevels()...), base, issues,
	)
	if len(issues) > 0 {
		return CodeConvention{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeKeyDependencyValue(val Value, base Path) (KeyDependency, error) {
	kept, issues := decodeObjectKeys(val, []string{keyName, keyVersionKnow, keyPurpose2}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return KeyDependency{}, &ValidationError{Issues: issues}
	}
	var out KeyDependency
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Version, issues = optionalStringField(kept, keyVersionKnow, base, issues)
	out.Purpose, issues = optionalStringField(kept, keyPurpose2, base, issues)
	if len(issues) > 0 {
		return KeyDependency{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeDependencyInfoValue(val Value, base Path) (DependencyInfo, error) {
	known := []string{keyPackageManager, keyConfigFile, keyKeyDependencies}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return DependencyInfo{}, &ValidationError{Issues: issues}
	}
	var out DependencyInfo
	out.PackageManager, issues = requireEnum(
		kept, keyPackageManager, oneOf("package manager", packageManagers()...), base, issues,
	)
	out.ConfigFile, issues = requireBounded(kept, keyConfigFile, 1, 0, base, issues)
	out.KeyDependencies, issues = decodeRequiredList(kept, keyKeyDependencies, base, decodeKeyDependencyValue, issues)
	if len(issues) > 0 {
		return DependencyInfo{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeSymbolEntryValue(val Value, base Path) (SymbolEntry, error) {
	known := []string{keyName, keyKind, keyFile, keySignature, keyDoc, keyPageRankScore}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SymbolEntry{}, &ValidationError{Issues: issues}
	}
	var out SymbolEntry
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Kind, issues = requireEnum(kept, keyKind, oneOf("symbol kind", symbolKinds()...), base, issues)
	out.File, issues = requireBounded(kept, keyFile, 1, 0, base, issues)
	out.Signature, issues = requireBounded(kept, keySignature, 1, 0, base, issues)
	out.Doc, issues = optionalStringField(kept, keyDoc, base, issues)
	out.PageRankScore, issues = optionalFloatField(kept, keyPageRankScore, minFloat(0), base, issues)
	if len(issues) > 0 {
		return SymbolEntry{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeMonorepoPackageValue(val Value, base Path) (MonorepoPackage, error) {
	known := []string{keyName, keyPath, keyPrimaryLanguage, keyFramework, keyLayers, keyConventions}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return MonorepoPackage{}, &ValidationError{Issues: issues}
	}
	var out MonorepoPackage
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Path, issues = requireBounded(kept, keyPath, 1, 0, base, issues)
	out.PrimaryLanguage, issues = requireBounded(kept, keyPrimaryLanguage, 1, 0, base, issues)
	out.Framework, issues = optionalStringField(kept, keyFramework, base, issues)
	out.Layers, issues = decodeRequiredList(kept, keyLayers, base, decodeArchitectureLayerValue, issues)
	out.Conventions, issues = decodeRequiredList(kept, keyConventions, base, decodeCodeConventionValue, issues)
	if len(issues) > 0 {
		return MonorepoPackage{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeKnowledgeRelationshipValue(val Value, base Path) (PortalKnowledgeRelationship, error) {
	kept, issues := decodeObjectKeys(val, []string{keyFrom2, keyTo, keyKind}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalKnowledgeRelationship{}, &ValidationError{Issues: issues}
	}
	var out PortalKnowledgeRelationship
	out.From, issues = requireBounded(kept, keyFrom2, 1, 0, base, issues)
	out.To, issues = requireBounded(kept, keyTo, 1, 0, base, issues)
	out.Kind, issues = requireEnum(
		kept, keyKind, oneOf("relationship kind", edgeFileImportsFile, leaf.SymbolReferenceEdgeKind), base, issues,
	)
	if len(issues) > 0 {
		return PortalKnowledgeRelationship{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRelevanceEntryValue(val Value, base Path) (PortalKnowledgeRelevanceEntry, error) {
	known := []string{keyKind, keyID3, keyLabel, keyDetail, keyScoreKnow, keyReference}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalKnowledgeRelevanceEntry{}, &ValidationError{Issues: issues}
	}
	var out PortalKnowledgeRelevanceEntry
	out.Kind, issues = requireEnum(
		kept, keyKind, oneOf("relevance kind", "symbol", "key_file", "layer", "convention"), base, issues,
	)
	out.ID, issues = requireBounded(kept, keyID3, 1, 0, base, issues)
	out.Label, issues = requireBounded(kept, keyLabel, 1, 0, base, issues)
	out.Detail, issues = requireBounded(kept, keyDetail, 1, 0, base, issues)
	out.Score, issues = requireFloatBounded(kept, keyScoreKnow, minFloat(0), base, issues)
	out.Reference, issues = requireBounded(kept, keyReference, 1, 0, base, issues)
	if len(issues) > 0 {
		return PortalKnowledgeRelevanceEntry{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRelevanceResultValue(val Value, base Path) (PortalKnowledgeRelevanceResult, error) {
	known := []string{keyCore, keyRelevant, keyContentKnow, keyBudgetUsedTokens, keyInclusion}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalKnowledgeRelevanceResult{}, &ValidationError{Issues: issues}
	}
	var out PortalKnowledgeRelevanceResult
	out.Core, issues = requireString(kept, keyCore, base, issues)
	out.Relevant, issues = decodeRequiredList(kept, keyRelevant, base, decodeRelevanceEntryValue, issues)
	out.Content, issues = requireString(kept, keyContentKnow, base, issues)
	out.BudgetUsedTokens, issues = requireIntBounded(kept, keyBudgetUsedTokens, minInt(0), base, issues)
	out.Inclusion, issues = requireEnum(kept, keyInclusion, oneOf("inclusion", "summary", "adaptive"), base, issues)
	if len(issues) > 0 {
		return PortalKnowledgeRelevanceResult{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeTechStackValue(val Value, base Path) (TechStack, error) {
	known := []string{keyPrimaryLanguage, keyFramework, keyTestFramework, keyBuildTool}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return TechStack{}, &ValidationError{Issues: issues}
	}
	var out TechStack
	out.PrimaryLanguage, issues = requireBounded(kept, keyPrimaryLanguage, 1, 0, base, issues)
	out.Framework, issues = optionalStringField(kept, keyFramework, base, issues)
	out.TestFramework, issues = optionalStringField(kept, keyTestFramework, base, issues)
	out.BuildTool, issues = optionalStringField(kept, keyBuildTool, base, issues)
	if len(issues) > 0 {
		return TechStack{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePortalStatsValue(val Value, base Path) (PortalStats, error) {
	known := []string{keyTotalFiles, keyTotalDirectories, keyTotalLinesOfCode, keyExtensionDist}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalStats{}, &ValidationError{Issues: issues}
	}
	var out PortalStats
	out.TotalFiles, issues = requireIntBounded(kept, keyTotalFiles, minInt(0), base, issues)
	out.TotalDirectories, issues = requireIntBounded(kept, keyTotalDirectories, minInt(0), base, issues)
	out.TotalLinesOfCode, issues = optionalIntField(kept, keyTotalLinesOfCode, minInt(0), base, issues)
	out.ExtensionDistribution, issues = decodeCountMap(kept, keyExtensionDist, base, issues)
	if len(issues) > 0 {
		return PortalStats{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeCountMap(kept map[string]Value, key string, base Path, issues []Issue) (map[string]int, []Issue) {
	v, ok := kept[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]int, len(v.Fields))
	for _, name := range sortedKeys(v.Fields) {
		item := v.Fields[name]
		n, errs := parseIntBounded(item, p.Append(KeySeg(name)), minInt(0))
		issues = append(issues, errs...)
		out[name] = n
	}
	return out, issues
}

func decodeAnalysisMetadataValue(val Value, base Path) (PortalAnalysisMetadata, error) {
	known := []string{
		keyDurationMsKnow, keyMode2, keyFilesScanned, keyFilesRead, keyArchInferenceFail, keySymbolSourceFiles,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalAnalysisMetadata{}, &ValidationError{Issues: issues}
	}
	var out PortalAnalysisMetadata
	out.DurationMs, issues = requireIntBounded(kept, keyDurationMsKnow, minInt(0), base, issues)
	out.Mode, issues = requireEnum(kept, keyMode2, oneOf("analysis mode", "quick", "standard", "deep"), base, issues)
	out.FilesScanned, issues = requireIntBounded(kept, keyFilesScanned, minInt(0), base, issues)
	out.FilesRead, issues = requireIntBounded(kept, keyFilesRead, minInt(0), base, issues)
	out.ArchitectureInferenceFailed, issues = optionalBoolField(kept, keyArchInferenceFail, base, issues)
	out.SymbolSourceFilesScanned, issues = optionalIntField(kept, keySymbolSourceFiles, minInt(0), base, issues)
	if len(issues) > 0 {
		return PortalAnalysisMetadata{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func portalKnowledgeKeys() []string {
	return []string{
		keyPortal, keyGatheredAt, keyVersionKnow, keyHeadCommitSha, keyFullAnalysis, keyArchOverview, keyLayers,
		keyKeyFiles, keyConventions, keyDependenciesPK, keyPackages, keyTechStack, keySymbolMap, keyStats, keyMetadata,
		keyAstDiagnostics, keyTestInfo, keyLicenses, keyVulnerabilities, keyGitHistory, keyRelationships,
	}
}

func decodePortalKnowledgeValue(val Value, base Path) (PortalKnowledge, error) {
	kept, issues := decodeObjectKeys(val, portalKnowledgeKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalKnowledge{}, &ValidationError{Issues: issues}
	}
	var out PortalKnowledge
	out.Portal, issues = requireBounded(kept, keyPortal, 1, 0, base, issues)
	out.GatheredAt, issues = requireDateTime(kept, keyGatheredAt, base, issues)
	out.Version, issues = requireIntBounded(kept, keyVersionKnow, minInt(1), base, issues)
	out.HeadCommitSha, issues = decodeHeadCommitSha(kept, base, issues)
	out.FullAnalysis, issues = optionalBoolField(kept, keyFullAnalysis, base, issues)
	out.ArchitectureOverview, issues = requireString(kept, keyArchOverview, base, issues)
	issues = decodePortalKnowledgeLists(kept, &out, base, issues)
	out.TechStack, issues = decodeRequiredObject(kept, keyTechStack, base, decodeTechStackValue, issues)
	out.Stats, issues = decodeRequiredObject(kept, keyStats, base, decodePortalStatsValue, issues)
	out.Metadata, issues = decodeRequiredObject(kept, keyMetadata, base, decodeAnalysisMetadataValue, issues)
	issues = decodePortalKnowledgeReports(kept, &out, base, issues)
	if len(issues) > 0 {
		return PortalKnowledge{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeHeadCommitSha(kept map[string]Value, base Path, issues []Issue) (Field[string], []Issue) {
	field, next := optionalStringField(kept, keyHeadCommitSha, base, issues)
	if field.IsSet() && len(next) == len(issues) && len(field.Value) != gitCommitShaLength {
		next = append(next, Issue{
			Path: base.Append(KeySeg(keyHeadCommitSha)), Code: IssueInvalidString, Message: "must be 40 characters",
		})
	}
	return field, next
}

func decodePortalKnowledgeLists(kept map[string]Value, out *PortalKnowledge, base Path, issues []Issue) []Issue {
	out.Layers, issues = decodeRequiredList(kept, keyLayers, base, decodeArchitectureLayerValue, issues)
	out.KeyFiles, issues = decodeRequiredList(kept, keyKeyFiles, base, decodeFileSignificanceValue, issues)
	out.Conventions, issues = decodeRequiredList(kept, keyConventions, base, decodeCodeConventionValue, issues)
	out.Dependencies, issues = decodeRequiredList(kept, keyDependenciesPK, base, decodeDependencyInfoValue, issues)
	out.Packages, issues = optionalDecodedList(kept, keyPackages, base, decodeMonorepoPackageValue, issues)
	out.SymbolMap = []SymbolEntry{}
	if sv, ok := kept[keySymbolMap]; ok {
		out.SymbolMap, issues = decodeList(sv, base.Append(KeySeg(keySymbolMap)), decodeSymbolEntryValue, issues)
	}
	out.Relationships, issues = optionalDecodedList(
		kept, keyRelationships, base, decodeKnowledgeRelationshipValue, issues,
	)
	return issues
}

func countShape() shape { return shape{kind: shapeInt} }

func decodePortalKnowledgeReports(kept map[string]Value, out *PortalKnowledge, base Path, issues []Issue) []Issue {
	out.AstDiagnostics, issues = optionalShaped(kept, keyAstDiagnostics, astDiagnosticsShape(), base, issues)
	out.TestInfo, issues = optionalShaped(kept, keyTestInfo, testInfoShape(), base, issues)
	out.Licenses, issues = optionalShaped(kept, keyLicenses, licensesShape(), base, issues)
	out.Vulnerabilities, issues = optionalShaped(kept, keyVulnerabilities, vulnerabilitiesShape(), base, issues)
	out.GitHistory, issues = optionalShaped(kept, keyGitHistory, gitHistoryShape(), base, issues)
	return issues
}

func astDiagnosticsShape() shape {
	return objectShape(
		required("totalModules", countShape()), required("totalImports", countShape()),
		required(
			"diagnostics",
			listShape(objectShape(required(keyFile, stringShape()), required(keyMessage, stringShape()))),
		),
		required("importGraph", mapShape(stringListShape())), required("errorCount", countShape()),
	)
}

func testInfoShape() shape {
	return objectShape(
		required("testFiles", stringListShape()), required("testCount", countShape()),
		optional(keyTestFramework, stringShape()), required("detected", enumShape("executed", "inferred", "none")),
	)
}

func licensesShape() shape {
	return listShape(objectShape(
		required(keyType, nonEmptyStringShape()), required(keySource, enumShape("file", "package", "spdx")),
		optional("filePath", stringShape()), required(keyConfidenceMem, enumShape(confidenceLevels()...)),
	))
}

func vulnerabilitiesShape() shape {
	return objectShape(
		required("totalVulnerabilities", countShape()),
		required("bySeverity", objectShape(
			required("critical", countShape()), required(string(levelHigh), countShape()),
			required(string(levelMedium), countShape()), required(string(levelLow), countShape()),
		)),
		required("scannerUsed", enumShape("deno_audit", "npm_audit", "none")), optional("skipReason", stringShape()),
	)
}

func gitHistoryShape() shape {
	fileCount := listShape(objectShape(required(keyFile, stringShape()), required("commitCount", countShape())))
	return objectShape(
		required("totalCommits", countShape()), required("totalAuthors", countShape()),
		required("hasSufficientHistory", boolShape()), optional("topChangedFiles", fileCount),
		optional("topAuthors", listShape(objectShape(
			required(keyName, stringShape()), required("commitCount", countShape()), required(
				"percentage", percentShape(),
			),
		))),
		optional("hotspots", fileCount),
	)
}
