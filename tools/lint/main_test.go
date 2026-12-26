package main

import (
	"os"
	"strings"
	"testing"
)

func TestLinterConfigSerializesConcurrentRuns(t *testing.T) {
	config, err := os.ReadFile("../../.golangci.yml")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(config), "\n  allow-serial-runners: true\n") {
		t.Fatal(".golangci.yml run section must set allow-serial-runners: true")
	}
}
