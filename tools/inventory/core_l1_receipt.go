package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"

	"github.com/dostark/exaix-go/tools/conformance/corel1"
)

const (
	coreL1DigestLength = 64
	coreL1TestDirs     = "internal/core/l1,internal/core/l0,internal/schemas,internal/platform/configstore"
)

type coreL1ReceiptCase struct {
	ID           string   `json:"id"`
	SHA256       string   `json:"sha256"`
	ObservedKeys []string `json:"observed_keys"`
}

type coreL1Reference struct {
	Parent   string `json:"parent"`
	Lockfile string `json:"lockfile"`
}

type coreL1ReplayReceipt struct {
	Suite      string              `json:"suite"`
	Generation string              `json:"generation"`
	Reference  coreL1Reference     `json:"reference"`
	Cases      []coreL1ReceiptCase `json:"cases"`
}

func attachCoreL1Proof(ctx *context, receiptPath, manifestPath, assertionsPath string) error {
	if err := decode(receiptPath, &ctx.coreL1Receipt); err != nil {
		return fmt.Errorf("read core-l1 replay receipt: %w", err)
	}
	manifest, err := loadCoreL1Manifest(manifestPath)
	if err != nil {
		return err
	}
	ctx.coreL1Manifest = manifest
	ctx.coreL1Assertions, err = loadCoreL1Assertions(assertionsPath)
	return err
}

func loadCoreL1Manifest(selectorPath string) (coreL1ReplayReceipt, error) {
	if selectorPath == "" {
		return coreL1ReplayReceipt{}, errors.New("core-l1 close requires a published manifest selector")
	}
	var selector coreL1ReplayReceipt
	if err := decode(selectorPath, &selector); err != nil {
		return coreL1ReplayReceipt{}, err
	}
	if selector.Suite != areaCoreL1 || !validReceiptDigest(selector.Generation) {
		return coreL1ReplayReceipt{}, errors.New("invalid core-l1 manifest selector")
	}
	path := filepath.Join(filepath.Dir(selectorPath), "generations", selector.Generation, "manifest.json")
	// #nosec G304 -- The published manifest lives under the provided selector's directory.
	data, err := os.ReadFile(path)
	if err != nil {
		return coreL1ReplayReceipt{}, err
	}
	digest := sha256.Sum256(data)
	if hex.EncodeToString(digest[:]) != selector.Generation {
		return coreL1ReplayReceipt{}, errors.New("core-l1 manifest digest does not match the selector")
	}
	var manifest coreL1ReplayReceipt
	if err := json.Unmarshal(data, &manifest); err != nil {
		return coreL1ReplayReceipt{}, err
	}
	manifest.Generation = selector.Generation
	return manifest, nil
}

func validReceiptDigest(value string) bool {
	if len(value) != coreL1DigestLength {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func matchesCoreL1Manifest(receipt, manifest coreL1ReplayReceipt) bool {
	required := corel1.RequiredCaseIDs()
	count := len(required)
	if receipt.Suite != areaCoreL1 || manifest.Suite != areaCoreL1 ||
		receipt.Generation != manifest.Generation || receipt.Reference != manifest.Reference ||
		len(receipt.Cases) != count || len(manifest.Cases) != count {
		return false
	}
	received, expected := receiptCases(receipt), receiptCases(manifest)
	if len(received) != count || len(expected) != count || !maps.Equal(received, expected) {
		return false
	}
	for _, id := range required {
		if !validReceiptDigest(expected[id]) {
			return false
		}
	}
	return true
}

func loadCoreL1Assertions(path string) (map[string]bool, error) {
	// #nosec G304 -- The assertion log path is a private temporary file from the close command.
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read core-l1 assertion results: %w", err)
	}
	defer func() { _ = file.Close() }()
	return passedGoTests(json.NewDecoder(file))
}

func passedGoTests(decoder *json.Decoder) (map[string]bool, error) {
	passed := map[string]bool{}
	for {
		var event struct {
			Action string `json:"Action"`
			Test   string `json:"Test"`
		}
		err := decoder.Decode(&event)
		if errors.Is(err, io.EOF) {
			return passed, nil
		}
		if err != nil {
			return nil, fmt.Errorf("decode core-l1 assertion results: %w", err)
		}
		if event.Test != "" && event.Action == "pass" {
			passed[event.Test] = true
		}
	}
}
