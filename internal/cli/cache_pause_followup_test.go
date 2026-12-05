// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func cachePauseFollowupRows(t *testing.T) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(pauseCLIFile(t))
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatal(err)
	}
	return rows[:3]
}

func runCachePauseFollowup(t *testing.T, rows []map[string]any, format string) []byte {
	t.Helper()
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "PRIVATE_FOLLOWUP.json")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var out, errs bytes.Buffer
	args := []string{"investigate", "--litellm-spend", path, "--cache-pauses", "--period", "2026-10-03", "--format", format}
	if code := Run(args, &out, &errs); code != 0 || errs.Len() != 0 {
		t.Fatalf("exit=%d stderr=%s", code, &errs)
	}
	if strings.Contains(out.String(), "PRIVATE_") || strings.Contains(out.String(), path) {
		t.Fatal("follow-up leaked private identity or path")
	}
	return out.Bytes()
}

func TestCachePauseCLINoTimingEligibleRowsExplainedOnce(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		value       any
		want        string
	}{
		{"no_success", "status", "failure", "all selected rows were excluded (failed_call: 3)."},
		{"unknown_status", "status", nil, "all selected rows were excluded (unknown_status: 3)."},
		{"missing_sessions", "session_id", nil, "all selected rows were excluded (missing_session: 3)."},
		{"missing_writes", "cache_write_input_tokens", nil, "all selected rows were excluded (missing_write_tokens: 3)."},
		{"invalid_split", "cache_write_5m_input_tokens", 1, "all selected rows were excluded (invalid_or_incomplete_ttl_split: 3)."},
		{"eligible", "status", "success", ""},
		{"zero_writes", "cache_write_input_tokens", 0, ""},
		{"unpriced", "model", "PRIVATE_UNPRICED_MODEL", ""},
		{"incomplete_usage", "completion_tokens", nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := cachePauseFollowupRows(t)
			for _, row := range rows {
				row[tc.field] = tc.value
			}
			out := string(runCachePauseFollowup(t, rows, "text"))
			const prefix = "Timing attribution unavailable: "
			wantCount := 0
			if tc.want != "" {
				wantCount = 1
				if !strings.Contains(out, prefix+tc.want+"\n") {
					t.Fatal("missing timing exclusion reason", out)
				}
			}
			if strings.Count(out, prefix) != wantCount {
				t.Fatal("timing explanation missing, duplicated, or shown for eligible rows")
			}
		})
	}
}

func TestCachePauseTimingAvailabilityEmptyAndMixedReasons(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []spend.CachePauseBucket
		want string
	}{
		{"empty", nil, "no rows in the selected period."},
		{"mixed", []spend.CachePauseBucket{
			{Name: "failed_call", CachePauseAmount: spend.CachePauseAmount{Rows: 2}},
			{Name: "missing_session", CachePauseAmount: spend.CachePauseAmount{Rows: 1}},
		}, "all selected rows were excluded (failed_call: 2; missing_session: 1)."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			renderCachePauseTimingAvailability(&out, spend.CachePauseReport{Coverage: tc.rows})
			if out.String() != "Timing attribution unavailable: "+tc.want+"\n" {
				t.Fatal("wrong timing explanation", out.String())
			}
		})
	}
}

func TestCachePauseCLISingletonWarningExactHalf(t *testing.T) {
	for _, tc := range []struct {
		name     string
		sessions []string
		want     bool
	}{
		{"no_sessions", []string{"", "", ""}, false},
		{"below_half", []string{"same", "same", "same"}, false},
		{"exactly_half", []string{"single", "same", "same"}, false},
		{"above_half", []string{"first", "second", "third"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows := cachePauseFollowupRows(t)
			for i, session := range tc.sessions {
				rows[i]["session_id"] = session
			}
			var report spend.SessionReport
			if err := json.Unmarshal(runCachePauseFollowup(t, rows, "json"), &report); err != nil {
				t.Fatal(err)
			}
			if report.CachePauses == nil || report.CachePauses.MostlySingletonSessions != tc.want {
				t.Fatal("wrong singleton majority flag")
			}
			if tc.name == "exactly_half" && (report.Sessions != 2 || report.Singletons != 1) {
				t.Fatal("fixture must have exactly half singleton sessions")
			}
			out := string(runCachePauseFollowup(t, rows, "text"))
			const warning = "Most observed sessions contain one call; verify session propagation: docs/CACHE_PAUSES.md#verify-session-propagation.\n"
			count := 0
			if tc.want {
				count = 1
			}
			if strings.Count(out, warning) != count {
				t.Fatal("wrong singleton warning count")
			}
		})
	}
}
