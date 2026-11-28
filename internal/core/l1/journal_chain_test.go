//layercheck:host-test reads the frozen journal-chain conformance suite and builds seeded rows

package l1_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
)

const (
	journalChainSuiteDir  = "../../../testdata/conformance/journal-chain"
	journalChainLongCase  = "long-chain-head"
	journalChainRowCount  = 10000
	journalChainTimeBase  = "2026-01-01T00:00:00.000Z"
	journalChainTimeStamp = "2006-01-02T15:04:05.000Z"
	journalChainSchema    = "journal-chain"
)

// chainCase is one published journal-chain case document.
type chainCase struct {
	ID     string `json:"id"`
	Schema string `json:"schema"`
	Input  struct {
		Kind    string `json:"kind"`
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

// chainInput is the content of a journal-chain case input.
type chainInput struct {
	Rows      []l1.JournalChainRow `json:"rows"`
	LongChain *struct {
		Rows int `json:"rows"`
	} `json:"long_chain"`
}

type chainSuiteSelection struct {
	Generation string `json:"generation"`
}

type chainSuiteManifest struct {
	Cases []struct {
		ID   string `json:"id"`
		File string `json:"file"`
	} `json:"cases"`
}

// loadJournalChainCases reads every case of the selected generation.
func loadJournalChainCases(t *testing.T) map[string]chainCase {
	t.Helper()
	selectionBytes, err := os.ReadFile(filepath.Join(journalChainSuiteDir, "suite.json"))
	if err != nil {
		t.Fatal(err)
	}
	var selection chainSuiteSelection
	if unmarshalErr := json.Unmarshal(selectionBytes, &selection); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	generationDir := filepath.Join(journalChainSuiteDir, "generations", selection.Generation)
	manifestBytes, err := os.ReadFile(filepath.Join(generationDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var manifest chainSuiteManifest
	if unmarshalErr := json.Unmarshal(manifestBytes, &manifest); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	cases := make(map[string]chainCase, len(manifest.Cases))
	for _, entry := range manifest.Cases {
		data, readErr := os.ReadFile(filepath.Join(generationDir, entry.File))
		if readErr != nil {
			t.Fatal(readErr)
		}
		var item chainCase
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if decodeErr := decoder.Decode(&item); decodeErr != nil {
			t.Fatalf("%s: %v", entry.ID, decodeErr)
		}
		if item.ID != entry.ID || item.Schema != journalChainSchema || item.Input.Kind != "json" {
			t.Fatalf("%s: unexpected case header", entry.ID)
		}
		cases[entry.ID] = item
	}
	if len(cases) != 8 {
		t.Fatalf("got %d journal-chain cases", len(cases))
	}
	return cases
}

func decodeChainInput(t *testing.T, item chainCase) chainInput {
	t.Helper()
	var content chainInput
	decoder := json.NewDecoder(strings.NewReader(item.Input.Content))
	if err := decoder.Decode(&content); err != nil {
		t.Fatalf("%s: %v", item.ID, err)
	}
	return content
}

// headHashOf returns the row hash of the last hashed row, or the empty string.
func headHashOf(rows []l1.JournalChainRow) string {
	for _, row := range slices.Backward(rows) {
		if row.RowHash != nil {
			return *row.RowHash
		}
	}
	return ""
}

func sameResult(got, want l0.JournalIntegrityResult) bool {
	return got.OK == want.OK && got.RowsChecked == want.RowsChecked &&
		got.UnhashedPrefix == want.UnhashedPrefix && sameString(got.FirstBrokenID, want.FirstBrokenID) &&
		sameString(got.ExpectedHash, want.ExpectedHash) && sameString(got.ActualHash, want.ActualHash)
}

func sameString(left, right *string) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	return *left == *right
}

func TestVerifyJournalChainMatchesPinnedCases(t *testing.T) {
	cases := loadJournalChainCases(t)
	for id, item := range cases {
		if id == journalChainLongCase {
			continue
		}
		content := decodeChainInput(t, item)
		if content.Rows == nil || content.LongChain != nil {
			t.Fatalf("%s: needs one row set and no long chain", id)
		}
		got := l1.VerifyJournalChain(content.Rows)
		if !sameResult(got, item.Reference.Value.Result) {
			t.Fatalf("%s: result %+v, want %+v", id, got, item.Reference.Value.Result)
		}
		if head := headHashOf(content.Rows); head != item.Reference.Value.HeadHash {
			t.Fatalf("%s: head %q, want %q", id, head, item.Reference.Value.HeadHash)
		}
	}
}

// longChainRows builds the seeded chain that the case names.
func longChainRows(count int) []l1.JournalChainRow {
	base, err := time.Parse(journalChainTimeStamp, journalChainTimeBase)
	if err != nil {
		panic(err)
	}
	rows := make([]l1.JournalChainRow, 0, count)
	prev := l1.JournalChainGenesis
	for index := range count {
		stamp := base.Add(time.Duration(index) * time.Millisecond).UTC().Format(journalChainTimeStamp)
		activity := l1.JournalActivity{
			ID:         "long-" + strconv.Itoa(index),
			TraceID:    "long-trace",
			Actor:      "long-actor",
			ActionType: "long.action",
			Timestamp:  stamp,
			Payload:    `{"i":` + strconv.Itoa(index) + "}",
		}
		hash := l1.HashJournalRecord(prev, activity)
		prevHash := prev
		rowHash := hash
		rows = append(rows, l1.JournalChainRow{
			ID: activity.ID, TraceID: activity.TraceID, Actor: activity.Actor,
			ActionType: activity.ActionType, Timestamp: activity.Timestamp, Payload: activity.Payload,
			PrevHash: &prevHash, RowHash: &rowHash,
		})
		prev = hash
	}
	return rows
}

func TestVerifyJournalChainLongChainHead(t *testing.T) {
	item, ok := loadJournalChainCases(t)[journalChainLongCase]
	if !ok {
		t.Fatal("the long-chain case is missing")
	}
	content := decodeChainInput(t, item)
	if content.LongChain == nil || content.LongChain.Rows != journalChainRowCount {
		t.Fatalf("the long-chain case names %+v", content.LongChain)
	}
	rows := longChainRows(journalChainRowCount)
	if head := headHashOf(rows); head != item.Reference.Value.HeadHash {
		t.Fatalf("head %q, want %q", head, item.Reference.Value.HeadHash)
	}
	got := l1.VerifyJournalChain(rows)
	if !sameResult(got, item.Reference.Value.Result) {
		t.Fatalf("result %+v, want %+v", got, item.Reference.Value.Result)
	}
}

// validRow builds one correctly linked row.
func validRow(id, payload, prev string) l1.JournalChainRow {
	activity := l1.JournalActivity{
		ID: id, TraceID: "trace-" + id, Actor: "system", ActionType: "test.action",
		Timestamp: "2026-01-01T00:00:00.000Z", Payload: payload,
	}
	hash := l1.HashJournalRecord(prev, activity)
	prevHash := prev
	rowHash := hash
	return l1.JournalChainRow{
		ID: activity.ID, TraceID: activity.TraceID, Actor: activity.Actor,
		ActionType: activity.ActionType, Timestamp: activity.Timestamp, Payload: activity.Payload,
		PrevHash: &prevHash, RowHash: &rowHash,
	}
}

func TestVerifyJournalChainDistinguishesGenesisFromNull(t *testing.T) {
	row := validRow("genesis-row", "{}", l1.JournalChainGenesis)
	got := l1.VerifyJournalChain([]l1.JournalChainRow{row})
	if !got.OK || got.RowsChecked != 1 || got.UnhashedPrefix != 0 {
		t.Fatalf("the empty-string genesis did not pass: %+v", got)
	}
	row.PrevHash = nil
	got = l1.VerifyJournalChain([]l1.JournalChainRow{row})
	if got.OK {
		t.Fatal("a nil prev_hash on a hashed row passed")
	}
	if !sameString(got.FirstBrokenID, &row.ID) || got.ExpectedHash == nil ||
		*got.ExpectedHash != "" || got.ActualHash != nil {
		t.Fatalf("nil link report %+v", got)
	}
}

// mutateString changes one byte, or appends one when the value is empty.
func mutateString(value string, delta byte) string {
	if value == "" {
		return string([]byte{delta})
	}
	changed := []byte(value)
	changed[0] ^= delta
	return string(changed)
}

func FuzzVerifyJournalChain(f *testing.F) {
	f.Add([]byte{0, 0, 1})
	f.Add([]byte{5, 1, 0x80})
	f.Add([]byte{2, 2, 0xff})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) < 3 {
			return
		}
		delta := raw[2]
		if delta == 0 {
			delta = 1
		}
		first := validRow("first", "{}", l1.JournalChainGenesis)
		rows := []l1.JournalChainRow{first, validRow("second", `{"a":1}`, *first.RowHash)}
		index := int(raw[0]) % len(rows)
		switch int(raw[1]) % 8 {
		case 0:
			rows[index].ID = mutateString(rows[index].ID, delta)
		case 1:
			rows[index].TraceID = mutateString(rows[index].TraceID, delta)
		case 2:
			rows[index].Actor = mutateString(rows[index].Actor, delta)
		case 3:
			rows[index].ActionType = mutateString(rows[index].ActionType, delta)
		case 4:
			rows[index].Timestamp = mutateString(rows[index].Timestamp, delta)
		case 5:
			rows[index].Payload = mutateString(rows[index].Payload, delta)
		case 6:
			rows[index].PrevHash = new(mutateString(valueOf(rows[index].PrevHash), delta))
		default:
			rows[index].RowHash = new(mutateString(valueOf(rows[index].RowHash), delta))
		}
		if l1.VerifyJournalChain(rows).OK {
			t.Fatalf("a changed hashed field passed at row %d", index)
		}
	})
}

func valueOf(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
