package main

import (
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
}
