// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func cachePauseRootRead(path string, visit func(Row) error) error {
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer root.Close()
	return ReadRoutingRoot(root, filepath.Base(path), visit)
}

func cachePauseReaderInput(t *testing.T, ext string, extra map[string]any) string {
	t.Helper()
	row := make(map[string]any)
	for key, value := range pauseFixture("request", "session", "2026-09-02T00:00:00Z", 400) {
		row[key] = value
	}
	maps.Copy(row, extra)
	var output bytes.Buffer
	if ext == ".csv" {
		header := slices.Sorted(maps.Keys(row))
		values := make([]string, len(header))
		for i, key := range header {
			values[i] = fmt.Sprint(row[key])
		}
		writer := csv.NewWriter(&output)
		if err := writer.WriteAll([][]string{header, values}); err != nil {
			t.Fatal(err)
		}
	} else {
		var value any = row
		if ext == ".json" {
			value = []any{row}
		}
		if err := json.NewEncoder(&output).Encode(value); err != nil {
			t.Fatal(err)
		}
	}
	return readerWrite(t, ext, output.String())
}

func cachePauseReaderDefaultReports(t *testing.T, path string) []byte {
	t.Helper()
	opts := options(t)
	comparison, err := Investigate(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	sessionOpts := sessionOptions()
	sessionOpts.SecretEnv = opts.SecretEnv
	session, err := ReviewSessions(path, sessionOpts)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal([]any{comparison, session})
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func cachePauseReaderDefaultsEqual(t *testing.T, baseline, path string) {
	t.Helper()
	for name, read := range map[string]func(string, func(Row) error) error{
		"Read": Read, "ReadRouting": ReadRouting, "ReadRoutingRoot": cachePauseRootRead,
	} {
		t.Run(name, func(t *testing.T) {
			var original, current bytes.Buffer
			for file, output := range map[string]*bytes.Buffer{baseline: &original, path: &current} {
				encoder := json.NewEncoder(output)
				if err := read(file, func(row Row) error { return encoder.Encode(row) }); err != nil {
					t.Fatal(err)
				}
			}
			if !bytes.Equal(original.Bytes(), current.Bytes()) {
				t.Fatal("default reader changed for an ignored TTL field")
			}
		})
	}
	if !bytes.Equal(cachePauseReaderDefaultReports(t, baseline), cachePauseReaderDefaultReports(t, path)) {
		t.Fatal("default reports changed for an ignored TTL field")
	}
}

func TestCachePauseReaderWrongShapesIgnoredWithoutOptIn(t *testing.T) {
	for _, ext := range []string{".json", ".jsonl"} {
		for _, field := range []string{"cache_write_5m_input_tokens", "cache_write_1h_input_tokens"} {
			for _, value := range []any{true, false, map[string]any{"private": "SENTINEL_NESTED"}, []any{"SENTINEL_ARRAY"}} {
				t.Run(ext+"/"+field+"/"+fmt.Sprintf("%T-%v", value, value), func(t *testing.T) {
					baseline := cachePauseReaderInput(t, ext, nil)
					path := cachePauseReaderInput(t, ext, map[string]any{field: value})
					cachePauseReaderDefaultsEqual(t, baseline, path)
					visits := 0
					err := ReadCachePauses(path, func(Row) error { visits++; return nil })
					if !errors.Is(err, errSpendScalar) || visits != 0 {
						t.Fatalf("opt-in accepted a nonscalar TTL field: %v, visits=%d", err, visits)
					}
				})
			}
		}
	}
}

func TestCachePauseReaderScalarsRetainedOnlyWithOptIn(t *testing.T) {
	for _, ext := range []string{".csv", ".json", ".jsonl"} {
		t.Run(ext, func(t *testing.T) {
			baseline := cachePauseReaderInput(t, ext, nil)
			path := cachePauseReaderInput(t, ext, map[string]any{
				"cache_write_5m_input_tokens": 400, "cache_write_1h_input_tokens": "0",
			})
			cachePauseReaderDefaultsEqual(t, baseline, path)
			visits := 0
			if err := ReadCachePauses(path, func(row Row) error {
				visits++
				if row.Values["cache_write_5m_input_tokens"] != "400" || row.Values["cache_write_1h_input_tokens"] != "0" {
					t.Fatal("opt-in lost a scalar TTL value or explicit zero")
				}
				return nil
			}); err != nil || visits != 1 {
				t.Fatalf("opt-in scalar read: %v, visits=%d", err, visits)
			}
		})
	}
}
