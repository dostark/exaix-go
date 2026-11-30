package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"time"
)

const (
	childWriter      = "writer"
	childKillWriter  = "kill-writer"
	killWriterBudget = 30 * time.Second
)

// startWriter starts a child that inserts one row after a one-byte barrier.
func startWriter(spec driverSpec, path, id string) (*exec.Cmd, io.WriteCloser, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	// #nosec G204 -- The executable is this program and the arguments are fixed names and paths.
	command := exec.CommandContext(context.Background(), executable,
		"-child="+childWriter, "-driver="+spec.Slug, "-db="+path, "-id="+id)
	command.Stderr = os.Stderr
	stdin, err := command.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	if startErr := command.Start(); startErr != nil {
		return nil, nil, startErr
	}
	return command, stdin, nil
}

// startKillWriter starts a child that signals after its INSERT and before its COMMIT.
func startKillWriter(spec driverSpec, path string) (*exec.Cmd, io.ReadCloser, error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	// #nosec G204 -- The executable is this program and the arguments are fixed names and paths.
	command := exec.CommandContext(context.Background(), executable,
		"-child="+childKillWriter, "-driver="+spec.Slug, "-db="+path)
	command.Stderr = os.Stderr
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, nil, err
	}
	if startErr := command.Start(); startErr != nil {
		return nil, nil, startErr
	}
	return command, stdout, nil
}

// runChild is the child entry point. The parent releases or kills the child.
func runChild(mode, slug, path, id string) int {
	spec, ok := findDriver(slug)
	if !ok {
		fmt.Fprintln(os.Stderr, "unknown driver "+slug)
		return 1
	}
	db, err := openDB(spec, path, busyDefaultMs)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = db.Close() }()
	switch mode {
	case childWriter:
		return runBarrierWriter(db, id)
	case childKillWriter:
		return runKillWriter(db)
	default:
		fmt.Fprintln(os.Stderr, "unknown child mode "+mode)
		return 1
	}
}

func runBarrierWriter(db *sql.DB, id string) int {
	buffer := make([]byte, 1)
	if _, err := io.ReadFull(os.Stdin, buffer); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if _, err = tx.ExecContext(context.Background(), "INSERT INTO qual(id) VALUES (?)", id); err != nil {
		_ = tx.Rollback()
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if err = tx.Commit(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func runKillWriter(db *sql.DB) int {
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if _, err = tx.ExecContext(context.Background(), "INSERT INTO qual(id) VALUES (?)", "killed"); err != nil {
		_ = tx.Rollback()
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if _, err = os.Stdout.Write([]byte{1}); err != nil {
		_ = tx.Rollback()
		return 1
	}
	time.Sleep(killWriterBudget)
	_ = tx.Rollback()
	fmt.Fprintln(os.Stderr, "the parent did not kill the writer")
	return 1
}
