package schemas

import (
	"strings"
	"testing"
)

const validLayer = `{"name":"core","paths":["src"],"responsibility":"r","keyFiles":["a.ts"]}`

const validConvention = `{"name":"n","description":"d","examples":[],"category":"naming","evidenceCount":1,` +
	`"confidence":"low"}`

func knowledgeDoc(extra string) string {
	return `{"portal":"p","gatheredAt":"2026-01-01T00:00:00Z","version":1,"architectureOverview":"o","layers":` +
		`[` + validLayer +
		`],"keyFiles":[{"path":"a","role":"entrypoint","description":"d","lineCount":3}],"conventions":` +
		`[` + validConvention +
		`],"dependencies":[{"packageManager":"deno","configFile":"deno.json","keyDependencies":[{"name":"x"}]}],` +
		`"techStack":{"primaryLanguage":"ts"},"stats":{"totalFiles":1,"totalDirectories":1,"extensionDistribution":` +
		`{"ts":1}},` +
		`"metadata":{"durationMs":1,"mode":"quick","filesScanned":1,"filesRead":1}` + extra + `}`
}

func TestPortalKnowledgePartDecoders(t *testing.T) {
	t.Parallel()

	accepted := map[string]string{
		"FileSignificanceSchema":  `{"path":"a","role":"core-service","description":"d"}`,
		"ArchitectureLayerSchema": validLayer,
		"CodeConventionSchema":    validConvention,
		"DependencyInfoSchema": `{"packageManager":"cargo","configFile":"Cargo.toml",` +
			`"keyDependencies":[]}`,
		"SymbolEntrySchema": `{"name":"n","kind":"enum","file":"f","signature":"s","doc":"d",` +
			`"pageRankScore":0}`,
		"MonorepoPackageSchema": `{"name":"n","path":"p","primaryLanguage":"go","layers":` +
			`[` + validLayer + `],"conventions":[]}`,
		"PortalKnowledgeRelationshipSchema": `{"from":"a","to":"b","kind":"file_imports_file_internal"}`,
		"PortalKnowledgeRelevanceEntrySchema": `{"kind":"symbol","id":"i","label":"l","detail":"d","score":0.5,` +
			`"reference":"r"}`,
		"PortalKnowledgeRelevanceResultSchema": `{"core":"c","relevant":[],"content":"x","budgetUsedTokens":0,` +
			`"inclusion":"adaptive"}`,
	}
	for name, doc := range accepted {
		if _, err := decodeNamed(t, "portal_knowledge."+name, doc); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	rejected := []struct{ schema, doc, want string }{
		{"FileSignificanceSchema", `{"path":"a","role":"wizard","description":"d"}`, "role"},
		{"FileSignificanceSchema", `{"path":"a","role":"build","description":"d","lineCount":0}`, "lineCount"},
		{"FileSignificanceSchema", `{"path":"","role":"build","description":"d"}`, "path"},
		{"ArchitectureLayerSchema", `{"name":"","paths":[],"responsibility":"r","keyFiles":[]}`, "name"},
		{"CodeConventionSchema", strings.Replace(validConvention, `"naming"`, `"vibes"`, 1), "category"},
		{
			"CodeConventionSchema",
			strings.Replace(validConvention, `"evidenceCount":1`, `"evidenceCount":0`, 1),
			"evidenceCount",
		},
		{"CodeConventionSchema", strings.Replace(validConvention, `"low"`, `"certain"`, 1), "confidence"},
		{"DependencyInfoSchema", `{"packageManager":"gem","configFile":"c","keyDependencies":[]}`, "packageManager"},
		{
			"DependencyInfoSchema",
			`{"packageManager":"npm","configFile":"c","keyDependencies":[{"name":""}]}`,
			"keyDependencies[0].name",
		},
		{"SymbolEntrySchema", `{"name":"n","kind":"macro","file":"f","signature":"s"}`, "kind"},
		{
			"SymbolEntrySchema",
			`{"name":"n","kind":"type","file":"f","signature":"s","pageRankScore":-1}`,
			"pageRankScore",
		},
		{"MonorepoPackageSchema", `{"name":"n","path":"p","primaryLanguage":"go"}`, "layers"},
		{"PortalKnowledgeRelationshipSchema", `{"from":"a","to":"b","kind":"other"}`, "kind"},
		{
			"PortalKnowledgeRelevanceEntrySchema",
			`{"kind":"file","id":"i","label":"l","detail":"d","score":0,"reference":"r"}`,
			"kind",
		},
		{
			"PortalKnowledgeRelevanceEntrySchema",
			`{"kind":"layer","id":"i","label":"l","detail":"d","score":-1,"reference":"r"}`,
			"score",
		},
		{
			"PortalKnowledgeRelevanceResultSchema",
			`{"core":"c","relevant":[],"content":"x","budgetUsedTokens":-1,"inclusion":"summary"}`,
			"budgetUsedTokens",
		},
		{
			"PortalKnowledgeRelevanceResultSchema",
			`{"core":"c","relevant":[],"content":"x","budgetUsedTokens":0,"inclusion":"full"}`,
			"inclusion",
		},
	}
	for _, c := range rejected {
		assertRejected(t, "portal_knowledge."+c.schema, c.doc, c.want)
	}
}

func TestPortalKnowledgeRules(t *testing.T) {
	t.Parallel()
	const schema = "portal_knowledge.PortalKnowledgeSchema"

	got, err := decodeAs[PortalKnowledge](t, schema, knowledgeDoc(""))
	if err != nil {
		t.Fatalf("minimal document: %v", err)
	}
	if got.SymbolMap == nil || len(got.SymbolMap) != 0 || got.Version != 1 {
		t.Errorf("defaults = %+v", got)
	}
	full := knowledgeDoc(`,"headCommitSha":"` + strings.Repeat("a", 40) + `","fullAnalysis":true,"packages":[],` +
		`"symbolMap":[],` +
		`"astDiagnostics":{"totalModules":1,"totalImports":1,"diagnostics":[{"file":"f","message":"m"}],` +
		`"importGraph":` +
		`{"a":["b"]},"errorCount":0},` +
		`"testInfo":{"testFiles":[],"testCount":0,"detected":"inferred"},` +
		`"licenses":[{"type":"MIT","source":"spdx","confidence":"high"}],` +
		`"vulnerabilities":{"totalVulnerabilities":0,"bySeverity":{"critical":0,"high":0,"medium":0,"low":0},` +
		`"scannerUsed":"none"},` +
		`"gitHistory":{"totalCommits":1,"totalAuthors":1,"hasSufficientHistory":false,"topAuthors":[{"name":"n",` +
		`"commitCount":1,"percentage":100}]},` +
		`"relationships":[{"from":"a","to":"b","kind":"file_imports_file_internal"}]`)
	complete, err := decodeAs[PortalKnowledge](t, schema, full)
	if err != nil {
		t.Fatalf("full document: %v", err)
	}
	assertPortalReports(t, complete)
	t.Run("negative module count", func(t *testing.T) {
		t.Parallel()
		invalid := strings.Replace(full, `"totalModules":1`, `"totalModules":-1`, 1)
		assertValidationIssueAt(t, schema, invalid, "astDiagnostics.totalModules", IssueTooSmall)
	})
	cases := map[string]string{
		`,"headCommitSha":"abc"`:                                       "headCommitSha",
		`,"testInfo":{"testFiles":[],"testCount":0,"detected":"x"}`:    "testInfo.detected",
		`,"licenses":[{"type":"","source":"file","confidence":"low"}]`: "licenses[0].type",
		`,"vulnerabilities":{"totalVulnerabilities":0,"bySeverity":{},"scannerUsed":` +
			`"none"}`: "vulnerabilities.bySeverity",
		`,"gitHistory":{"totalCommits":1,"totalAuthors":1,"hasSufficientHistory":true,"topAuthors":[{"name":"n",` +
			`"commitCount":1,"percentage":101}]}`: "gitHistory.topAuthors[0].percentage",
		`,"relationships":[{"from":"a","to":"b","kind":` +
			`"calls"}]`: "relationships[0].kind",
	}
	for extra, want := range cases {
		assertRejected(t, schema, knowledgeDoc(extra), want)
	}
	assertRejected(t, schema, strings.Replace(knowledgeDoc(""), `"version":1`, `"version":0`, 1), "version")
	assertRejected(
		t,
		schema,
		strings.Replace(knowledgeDoc(""), `"gatheredAt":"2026-01-01T00:00:00Z"`, `"gatheredAt":"x"`, 1),
		"gatheredAt",
	)
	assertRejected(t, schema, strings.Replace(knowledgeDoc(""), `"mode":"quick"`, `"mode":"slow"`, 1), "metadata.mode")
	assertRejected(t, schema, strings.Replace(knowledgeDoc(""), `"portal":"p",`, ``, 1), "portal")
}

func assertPortalReports(t *testing.T, got PortalKnowledge) {
	t.Helper()
	assertReportValue(t, got.AstDiagnostics, `{"totalModules":1,"totalImports":1,`+
		`"diagnostics":[{"file":"f","message":"m"}],"importGraph":{"a":["b"]},"errorCount":0}`)
	assertReportValue(t, got.TestInfo, `{"testFiles":[],"testCount":0,"detected":"inferred"}`)
	assertReportValue(t, got.Licenses, `[{"type":"MIT","source":"spdx","confidence":"high"}]`)
	assertReportValue(t, got.Vulnerabilities, `{"totalVulnerabilities":0,`+
		`"bySeverity":{"critical":0,"high":0,"medium":0,"low":0},"scannerUsed":"none"}`)
	assertReportValue(t, got.GitHistory, `{"totalCommits":1,"totalAuthors":1,"hasSufficientHistory":false,`+
		`"topAuthors":[{"name":"n","commitCount":1,"percentage":100}]}`)
}
