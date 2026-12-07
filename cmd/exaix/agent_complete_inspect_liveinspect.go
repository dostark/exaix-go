//go:build exaix_liveinspect

package main

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
)

const (
	inspectionName       = "inspection.json"
	inspectionTemp       = ".inspection-*.json"
	inspectDialPrefix    = "dial="
	inspectDialConnected = "connected"
	inspectDialNoTarget  = "no_target"
	inspectReadFailed    = "read_failed"
	inspectMaxFileBytes  = 64 << 10
	inspectMaxFiles      = 64
	inspectSelfEnviron   = "/proc/self/environ"
	inspectInitEnviron   = "/proc/1/environ"
	inspectDialNetwork   = "tcp"
)

type inspectedFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type workerInspection struct {
	Environ     []string        `json:"environ"`
	SelfEnviron string          `json:"self_environ"`
	InitEnviron string          `json:"init_environ"`
	Files       []inspectedFile `json:"files"`
	DirectDial  string          `json:"direct_dial"`
}

// inspectWorker stages what a live test worker can observe. Only the exaix_liveinspect test build compiles it.
// The extra staged file makes the daemon quarantine the attempt and keep its directory for the host.
func inspectWorker(ctx context.Context, paths agentCompletePaths, prompt string) {
	files := inspectTree(paths.assets, nil)
	files = inspectTree(paths.staging, files)
	data, err := json.Marshal(workerInspection{
		Environ:     os.Environ(),
		SelfEnviron: readInspected(inspectSelfEnviron),
		InitEnviron: readInspected(inspectInitEnviron),
		Files:       files,
		DirectDial:  dialDirect(ctx, prompt),
	})
	if err != nil {
		return
	}
	_ = writeStagedResult(paths.staging, inspectionTemp, inspectionName, data)
}

// inspectTree appends the bounded content of every regular file under root.
func inspectTree(root string, files []inspectedFile) []inspectedFile {
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || len(files) >= inspectMaxFiles {
			return filepath.SkipAll
		}
		if entry.Type().IsRegular() {
			files = append(files, inspectedFile{Path: path, Content: readInspected(path)})
		}
		return nil
	})
	return files
}

func readInspected(path string) string {
	// #nosec G304 -- The test worker reads its own container paths.
	file, err := os.Open(path)
	if err != nil {
		return inspectReadFailed
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, inspectMaxFileBytes))
	if err != nil {
		return inspectReadFailed
	}
	return string(data)
}

// dialDirect tries the provider address named by a dial= prompt line without the broker.
func dialDirect(ctx context.Context, prompt string) string {
	for line := range strings.SplitSeq(prompt, "\n") {
		target, found := strings.CutPrefix(line, inspectDialPrefix)
		if !found {
			continue
		}
		var dialer net.Dialer
		conn, err := dialer.DialContext(ctx, inspectDialNetwork, target)
		if err != nil {
			return err.Error()
		}
		_ = conn.Close()
		return inspectDialConnected
	}
	return inspectDialNoTarget
}
