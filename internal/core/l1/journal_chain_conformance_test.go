//layercheck:host-test reads frozen journal-chain conformance fixtures from testdata/conformance

package l1_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

type journalChainSuiteFile struct {
	Generation string `json:"generation"`
}

type journalChainCaseFile struct {
	ID    string `json:"id"`
	Input struct {
		Content string `json:"content"`
	} `json:"input"`
	Reference struct {
		Kind  string `json:"kind"`
		Value struct {
			HeadHash string                    `json:"head_hash"`
			Result   l0.JournalIntegrityResult `json:"result"`
		} `json:"value"`
	} `json:"reference"`
}

type journalChainInputDoc struct {
	Rows      []l1.JournalChainRow `json:"rows"`
	LongChain *struct {
		Rows int `json:"rows"`
	} `json:"long_chain"`
}

func TestJournalChainConformanceFixtures(t *testing.T) {
	t.Parallel()
	cases := loadJournalChainConformanceCases(t)
	for _, item := range cases {
		t.Run(item.ID, func(t *testing.T) {
			t.Parallel()
			verifyJournalChainConformanceCase(t, item)
		})
	}
}

func loadJournalChainConformanceCases(t *testing.T) []journalChainCaseFile {
	t.Helper()
	suiteDir := filepath.Join("..", "..", "..", "testdata", "conformance", "journal-chain")
	suiteBytes, err := os.ReadFile(filepath.Join(suiteDir, "suite.json"))
	if err != nil {
		t.Fatalf("read suite.json: %v", err)
	}
	var suite journalChainSuiteFile
	if err = json.Unmarshal(suiteBytes, &suite); err != nil {
		t.Fatalf("unmarshal suite.json: %v", err)
	}
	casesDir := filepath.Join(suiteDir, "generations", suite.Generation, "cases")
	entries, err := os.ReadDir(casesDir)
	if err != nil {
		t.Fatalf("read cases dir: %v", err)
	}
	var cases []journalChainCaseFile
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		raw, readErr := os.ReadFile(filepath.Join(casesDir, entry.Name()))
		if readErr != nil {
			t.Fatalf("read %s: %v", entry.Name(), readErr)
		}
		var item journalChainCaseFile
		if unmarshalErr := json.Unmarshal(raw, &item); unmarshalErr != nil {
			t.Fatalf("unmarshal %s: %v", entry.Name(), unmarshalErr)
		}
		cases = append(cases, item)
	}
	if len(cases) == 0 {
		t.Fatal("no journal-chain conformance cases found")
	}
	return cases
}

func verifyJournalChainConformanceCase(t *testing.T, item journalChainCaseFile) {
	t.Helper()
	var input journalChainInputDoc
	if err := json.Unmarshal([]byte(item.Input.Content), &input); err != nil {
		t.Fatalf("unmarshal input: %v", err)
	}
	rows := input.Rows
	if input.LongChain != nil {
		rows = buildConformanceLongChain(t, input.LongChain.Rows)
	}
	gotResult := l1.VerifyJournalChain(rows)
	gotHead := lastJournalRowHash(rows)
	if gotHead != item.Reference.Value.HeadHash {
		t.Fatalf("head_hash = %q, want %q", gotHead, item.Reference.Value.HeadHash)
	}
	if !reflect.DeepEqual(gotResult, item.Reference.Value.Result) {
		t.Fatalf("result = %+v, want %+v", gotResult, item.Reference.Value.Result)
	}
}

func lastJournalRowHash(rows []l1.JournalChainRow) string {
	for _, row := range slices.Backward(rows) {
		if row.RowHash != nil {
			return *row.RowHash
		}
	}
	return l1.JournalChainGenesis
}

func buildConformanceLongChain(t *testing.T, count int) []l1.JournalChainRow {
	t.Helper()
	const layout = "2006-01-02T15:04:05.000Z"
	base, err := time.Parse(layout, "2026-01-01T00:00:00.000Z")
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]l1.JournalChainRow, 0, count)
	prev := l1.JournalChainGenesis
	for i := range count {
		activity := l1.JournalActivity{
			ID:         "long-" + strconv.Itoa(i),
			TraceID:    "long-trace",
			Actor:      "long-actor",
			ActionType: "long.action",
			Timestamp:  base.Add(time.Duration(i) * time.Millisecond).UTC().Format(layout),
			Payload:    `{"i":` + strconv.Itoa(i) + "}",
		}
		hash := l1.HashJournalRecord(prev, activity)
		prevHash, rowHash := prev, hash
		rows = append(rows, l1.JournalChainRow{
			ID: activity.ID, TraceID: activity.TraceID, Actor: activity.Actor,
			ActionType: activity.ActionType, Timestamp: activity.Timestamp, Payload: activity.Payload,
			PrevHash: &prevHash, RowHash: &rowHash,
		})
		prev = hash
	}
	return rows
}
