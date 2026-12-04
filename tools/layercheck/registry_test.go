package main

import (
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"
)

func TestPureServiceRegistryConsistency(t *testing.T) {
	pkgdocBytes, err := os.ReadFile("../pkgdoc/main.go")
	if err != nil {
		t.Fatal(err)
	}
	pkgdocSrc := string(pkgdocBytes)

	lintBytes, err := os.ReadFile("../../.golangci.yml")
	if err != nil {
		t.Fatal(err)
	}
	lintCfg := string(lintBytes)

	for _, rule := range pureServiceLayers() {
		wantPkgdoc := `{"` + rule.prefix + `", "` + rule.label + `"}`
		if !strings.Contains(pkgdocSrc, wantPkgdoc) {
			t.Errorf("tools/pkgdoc/main.go missing pure-service rule %s", wantPkgdoc)
		}
		wantDepguard := `"**/` + rule.prefix + `/**"`
		if !strings.Contains(lintCfg, wantDepguard) {
			t.Errorf(".golangci.yml depguard missing files pattern %s", wantDepguard)
		}
		if !strings.Contains(lintCfg, "|"+rule.prefix) && !strings.Contains(lintCfg, "("+rule.prefix) {
			t.Errorf(".golangci.yml forbidigo clock rule missing %s", rule.prefix)
		}
	}

	t.Run("broker boundary", testBrokerBoundary)
}

func testBrokerBoundary(t *testing.T) {
	const dir = "internal/broker"
	const name = dir + "/policy_test.go"
	src := "package broker\n" +
		"import (\n_ \"os/exec\"\n_ \"" + testModulePath + "/internal/platform\"\nclock \"time\"\n)\n" +
		"var _ = clock.Now\n"
	file, err := parser.ParseFile(token.NewFileSet(), name, src, parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	got := astDiagnostics(module{path: testModulePath}, dir, name, file)
	for _, want := range []diagnostic{
		{name, "broker-host", "os/exec"},
		{name, "broker-platform", "internal/platform"},
		{name, "broker-clock", "time.Now"},
	} {
		if !hasDiagnostic(got, want) {
			t.Errorf("missing %v in %v", want, got)
		}
	}
}
