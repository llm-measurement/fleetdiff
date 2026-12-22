// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package postgres

import (
	"bufio"
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	process "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/exportdata"
	"github.com/llm-measurement/fleetdiff/internal/spend"
)

const (
	maxSQLiteSnapshotBytes = 256 << 20
	maxSQLiteValueBytes    = 1 << 20
)

// SQLite input is a completed, standalone backup with no in-place writer.
// Deserialization binds the held fd without inventing a WAL filename for it.
func exportSQLite(parent context.Context, o exportdata.Options) (exportdata.Result, error) {
	if o.Format != "csv" || o.CredentialFile != "" {
		return exportdata.Result{}, exportdata.ErrConfiguration
	}
	if _, present := os.LookupEnv("FLEETDIFF_AGENTGATEWAY_DATABASE_URL"); present {
		return exportdata.Result{}, exportdata.ErrCredentials
	}
	query, err := gatewayQuery(o, true)
	if err != nil {
		return exportdata.Result{}, err
	}
	binary, err := process.LookPath("sqlite3")
	if err != nil {
		return exportdata.Result{}, exportdata.ErrSQLiteBinary
	}
	root, name, err := openParent(o.SQLitePath)
	if err != nil {
		return exportdata.Result{}, exportdata.ErrConfiguration
	}
	defer root.Close()
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return exportdata.Result{}, exportdata.ErrConfiguration
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return exportdata.Result{}, exportdata.ErrConfiguration
	}
	if err := checkSQLiteSnapshot(root, name, f, info); err != nil {
		return exportdata.Result{}, err
	}
	abs, err := filepath.Abs(o.SQLitePath)
	if err != nil {
		return exportdata.Result{}, exportdata.ErrConfiguration
	}
	dir, err := newOutput(o.Directory)
	if err != nil {
		return exportdata.Result{}, err
	}
	defer dir.close()
	file, err := dir.create("spend.csv")
	if err != nil {
		return exportdata.Result{}, err
	}
	defer file.Close()
	header := []string{"request_id", "call_type", "startTime", "endTime", "status", "custom_llm_provider", "model", "model_group", "prompt_tokens", "completion_tokens", "total_tokens", "spend", "user", "team_id", "session_id"}
	if o.UsageDetails {
		header = append(header, "cache_read_input_tokens", "cache_write_input_tokens", "reasoning_output_tokens")
	}
	if o.Routing {
		header = append(header, "original_model_group", "gateway_retry_count")
	}
	csvHeader := csv.NewWriter(file)
	if err := csvHeader.Write(header); err != nil {
		return exportdata.Result{}, exportdata.ErrStorage
	}
	csvHeader.Flush()
	if csvHeader.Error() != nil {
		return exportdata.Result{}, exportdata.ErrStorage
	}
	ctx, cancel := context.WithTimeout(parent, 120*time.Second)
	defer cancel()
	cmd := process.CommandContext(ctx, binary, "-safe", "-batch", "-bail", "-init", "/dev/null", "-readonly", "-deserialize", "-maxsize", strconv.Itoa(maxSQLiteSnapshotBytes), "-csv", "-noheader", "/dev/fd/3")
	cmd.ExtraFiles = []*os.File{f}
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/nonexistent"}
	cmd.WaitDelay = time.Second
	// No arbitrary SQL, shell, init file, extension, or stderr reaches the caller.
	// A base table is required: a view could evaluate unrelated expressions.
	guard := "SELECT json_extract('invalid','$') WHERE NOT EXISTS (SELECT 1 FROM main.sqlite_schema WHERE type='table' AND name='request_logs' AND upper(sql) NOT LIKE 'CREATE VIRTUAL%');\n"
	cmd.Stdin = strings.NewReader(".timeout 5000\n.limit length " + strconv.Itoa(maxSQLiteValueBytes) + "\nPRAGMA query_only=ON; PRAGMA trusted_schema=OFF; BEGIN;\n" + guard + query + " LIMIT " + strconv.Itoa(spend.MaxRows+1) + ";\nCOMMIT;\n")
	position, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return exportdata.Result{}, exportdata.ErrStorage
	}
	w := &byteLimit{w: file, remaining: spend.MaxFileBytes - position}
	cmd.Stderr = io.Discard
	if err := runSQLiteCommand(cmd, w); err != nil {
		if ctx.Err() != nil {
			return exportdata.Result{}, exportdata.ErrInterrupted
		}
		if errors.Is(err, exportdata.ErrLimit) {
			return exportdata.Result{}, exportdata.ErrLimit
		}
		return exportdata.Result{}, exportdata.ErrDatabase
	}
	if err := checkSQLiteSourceIdentity(root, name, abs, f, info); err != nil {
		return exportdata.Result{}, err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return exportdata.Result{}, exportdata.ErrStorage
	}
	var count int64
	if err := spend.ReadRoutingRoot(dir.root, "spend.csv", func(spend.Row) error { count++; return ctx.Err() }); err != nil {
		return exportdata.Result{}, exportdata.ErrLimit
	}
	if err := dir.publish(ctx); err != nil {
		return exportdata.Result{}, err
	}
	return exportdata.Result{Directory: o.Directory, SpendPath: filepath.Join(o.Directory, "spend.csv"), Start: o.Start, End: o.End, Rows: count}, nil
}

func runSQLiteCommand(cmd *process.Cmd, output io.Writer) error {
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	copyErr := copySQLiteRows(output, stdout)
	var killErr error
	if copyErr != nil {
		// A bounded writer can stop early; do not wait on a child blocked on stdout.
		killErr = cmd.Process.Kill()
		if errors.Is(killErr, os.ErrProcessDone) {
			killErr = nil
		}
	}
	return errors.Join(copyErr, killErr, cmd.Wait())
}

func copySQLiteRows(output io.Writer, input io.Reader) error {
	reader := bufio.NewReader(input)
	// Older CLIs print this exact status even when setting the limit. It is
	// metadata, not CSV. Strip at most one known prefix; all other output stays.
	preamble := []byte(fmt.Sprintf("%20s %d\n", "length", maxSQLiteValueBytes))
	prefix, _ := reader.Peek(len(preamble)) // Copy below retains any underlying read error.
	if bytes.Equal(prefix, preamble) {
		if _, err := reader.Discard(len(preamble)); err != nil {
			return err
		}
	}
	_, err := io.Copy(output, reader)
	return err
}

func checkSQLiteSourceIdentity(root *os.Root, name, absolute string, f *os.File, original os.FileInfo) error {
	current, err := root.Lstat(name)
	if err != nil || !os.SameFile(original, current) {
		return exportdata.ErrConfiguration
	}
	currentRoot, currentName, err := openParent(absolute)
	if err != nil {
		return exportdata.ErrConfiguration
	}
	current, err = currentRoot.Lstat(currentName)
	currentRoot.Close()
	if err != nil || currentName != name || !os.SameFile(original, current) {
		return exportdata.ErrConfiguration
	}
	return checkSQLiteSnapshot(root, name, f, original)
}

func checkSQLiteSnapshot(root *os.Root, name string, f *os.File, original os.FileInfo) error {
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || current.Size() < 100 || current.Size() > maxSQLiteSnapshotBytes || current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
		return exportdata.ErrSQLiteSnapshot
	}
	var header [20]byte
	if _, err := f.ReadAt(header[:], 0); err != nil || string(header[:16]) != "SQLite format 3\x00" || header[18] != 1 || header[19] != 1 {
		return exportdata.ErrSQLiteSnapshot
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := root.Lstat(name + suffix); !os.IsNotExist(err) {
			return exportdata.ErrSQLiteSnapshot
		}
	}
	return nil
}
