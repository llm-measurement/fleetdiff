// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

// Outcomes have an independent, deliberately smaller input budget than spend.
const (
	MaxSessionOutcomeBytes = 32 << 20
	MaxSessionOutcomeRows  = 250_000
)

type sessionOutcome uint8

const (
	outcomeUnknown sessionOutcome = iota
	outcomeAccepted
	outcomeRejected
)

var (
	errSessionOutcomesFile     = errors.New("outcomes input must be a readable regular no-follow CSV file")
	errSessionOutcomesCSV      = errors.New("invalid outcomes CSV; use exactly session_id,outcome with accepted or rejected labels")
	errSessionOutcomesIDSpace  = errors.New("outcomes session_id must not have leading or trailing whitespace; remove it from the outcomes CSV")
	errSessionOutcomesSize     = errors.New("outcomes input exceeds 32 MiB; export a smaller outcomes CSV")
	errSessionOutcomesRows     = errors.New("outcomes input exceeds 250,000 rows or sessions; export a smaller outcomes CSV")
	errSessionOutcomesConflict = errors.New("conflicting session outcomes; supply one consistent outcome per session")
	errSessionOutcomesChanged  = errors.New("outcomes file changed while reading; retry with a stable export")
	errSessionSourceChanged    = errors.New("spend file changed while reading; retry with a stable export")
)

type sessionOutcomeLabels struct {
	values map[[32]byte]sessionOutcome
	digest [32]byte
	info   os.FileInfo
}

func readSessionOutcomeLabels(path string, key []byte) (sessionOutcomeLabels, error) {
	labels := sessionOutcomeLabels{values: make(map[[32]byte]sessionOutcome)}
	file, info, err := openSessionOutcomeCSV(path)
	if err != nil {
		return labels, err
	}
	defer file.Close()
	labels.info = info
	digest := sha256.New()
	budget := &spendByteBudget{r: io.TeeReader(file, digest), left: MaxSessionOutcomeBytes}
	err = parseSessionOutcomeCSV(bufio.NewReaderSize(budget, 4096), labels.values, key)
	if err != nil {
		return sessionOutcomeLabels{}, err
	}
	labels.digest = [32]byte(digest.Sum(nil))
	current, err := file.Stat()
	if err != nil || !sameSessionOutcomeFile(info, current) {
		return sessionOutcomeLabels{}, errSessionOutcomesChanged
	}
	return labels, nil
}

func openSessionOutcomeCSV(path string) (*os.File, os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, nil, errSessionOutcomesFile
	}
	if info.Size() > MaxSessionOutcomeBytes {
		return nil, nil, errSessionOutcomesSize
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return nil, nil, errSessionOutcomesFile
	}
	defer root.Close()
	file, err := root.OpenFile(filepath.Base(path), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, errSessionOutcomesFile
	}
	current, err := file.Stat()
	if err != nil || !current.Mode().IsRegular() || !sameSessionOutcomeFile(info, current) {
		file.Close()
		return nil, nil, errSessionOutcomesFile
	}
	return file, current, nil
}

func sameSessionOutcomeFile(before, after os.FileInfo) bool {
	return os.SameFile(before, after) && before.Size() == after.Size() && before.ModTime().Equal(after.ModTime())
}

func sessionOutcomeID(key []byte, raw string) [32]byte {
	return requestDigest(key, "session-budget/session\x00"+raw)
}

func parseSessionOutcomeCSV(reader *bufio.Reader, labels map[[32]byte]sessionOutcome, key []byte) error {
	// Skip an optional file-start BOM only after raw bytes enter the budget and digest.
	if prefix, _ := reader.Peek(3); bytes.Equal(prefix, []byte{0xef, 0xbb, 0xbf}) {
		_, _ = reader.Discard(3)
	}
	var header []string
	rows := 0
	for {
		frame, err := sessionOutcomeCSVFrame(reader)
		if err != nil {
			return err
		}
		if len(frame) == 0 {
			if header == nil {
				return errSessionOutcomesCSV
			}
			return nil
		}
		if len(bytes.TrimSuffix(bytes.TrimSuffix(frame, []byte{'\n'}), []byte{'\r'})) == 0 {
			continue
		}
		record, err := sessionOutcomeCSVRecord(frame)
		if err != nil {
			return err
		}
		if header == nil {
			if !sessionOutcomeHeader(record) {
				return errSessionOutcomesCSV
			}
			header = record
			continue
		}
		rows++
		if rows > MaxSessionOutcomeRows {
			return errSessionOutcomesRows
		}
		if err := storeSessionOutcome(record, header, labels, key); err != nil {
			return err
		}
	}
}

func sessionOutcomeCSVFrame(reader *bufio.Reader) ([]byte, error) {
	frame := make([]byte, 0, 256)
	quoted := false
	for {
		char, err := reader.ReadByte()
		if err == io.EOF {
			return frame, nil
		}
		if err == errSpendSize {
			return nil, errSessionOutcomesSize
		}
		if err != nil {
			return nil, errSessionOutcomesFile
		}
		if len(frame) == MaxRowBytes {
			return nil, errSpendRow
		}
		frame = append(frame, char)
		if char == '"' {
			quoted = !quoted
		}
		if char == '\n' && !quoted {
			return frame, nil
		}
	}
}

func sessionOutcomeCSVRecord(frame []byte) ([]string, error) {
	if !utf8.Valid(frame) {
		return nil, errSpendUTF8
	}
	body := bytes.TrimSuffix(bytes.TrimSuffix(frame, []byte{'\n'}), []byte{'\r'})
	if err := preflightSpendCSV(body); err != nil {
		return nil, err
	}
	reader := csv.NewReader(bytes.NewReader(frame))
	reader.FieldsPerRecord = 2
	record, err := reader.Read()
	if err != nil {
		return nil, errSessionOutcomesCSV
	}
	return record, nil
}

func sessionOutcomeHeader(record []string) bool {
	if len(record) != 2 {
		return false
	}
	return record[0] == "session_id" && record[1] == "outcome" ||
		record[0] == "outcome" && record[1] == "session_id"
}

func storeSessionOutcome(record, header []string, labels map[[32]byte]sessionOutcome, key []byte) error {
	if len(record) != 2 {
		return errSessionOutcomesCSV
	}
	idColumn, outcomeColumn := 0, 1
	if header[0] == "outcome" {
		idColumn, outcomeColumn = 1, 0
	}
	if record[idColumn] == "" {
		return errSessionOutcomesCSV
	}
	if strings.TrimSpace(record[idColumn]) != record[idColumn] {
		return errSessionOutcomesIDSpace
	}
	var label sessionOutcome
	switch record[outcomeColumn] {
	case "accepted":
		label = outcomeAccepted
	case "rejected":
		label = outcomeRejected
	default:
		return errSessionOutcomesCSV
	}
	id := sessionOutcomeID(key, record[idColumn])
	if previous, exists := labels[id]; exists {
		if previous != label {
			return errSessionOutcomesConflict
		}
		return nil
	}
	if len(labels) >= MaxSessions {
		return errSessionOutcomesRows
	}
	labels[id] = label
	return nil
}
