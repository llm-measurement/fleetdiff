// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

var sessionOutcomeCanaries = []string{
	"outcome-person@example.invalid", "Bearer outcome-bearer-canary", "PROMPT_OUTCOME_CANARY",
	"SESSION_OUTCOME_CANARY", "private-context", "private-request", "private-model", "private-key",
	"private-team", "private-agent", "private-secret", "private-outcomes", "private-spend",
}

func sessionOutcomeCLIFixture(t *testing.T) (string, string, []map[string]any, [][]string) {
	t.Helper()
	rows := []map[string]any{
		sessionOutcomeCLIRow(0, "private-context-before", "2026-09-01T12:00:00Z", "10"),
		sessionOutcomeCLIRow(1, sessionOutcomeCanaries[0], "2026-09-02T12:00:00Z", "2"),
		sessionOutcomeCLIRow(2, sessionOutcomeCanaries[1], "2026-09-02T13:00:00Z", "1"),
		sessionOutcomeCLIRow(3, sessionOutcomeCanaries[2], "2026-09-02T14:00:00Z", "9"),
		sessionOutcomeCLIRow(4, sessionOutcomeCanaries[0]+"-after", "2026-09-03T12:00:00Z", "4"),
		sessionOutcomeCLIRow(5, sessionOutcomeCanaries[1]+"-after", "2026-09-03T13:00:00Z", "2"),
		sessionOutcomeCLIRow(6, sessionOutcomeCanaries[2]+"-after", "2026-09-03T14:00:00Z", "10"),
		sessionOutcomeCLIRow(7, "private-context-after", "2026-09-04T12:00:00Z", "20"),
	}
	labels := [][]string{
		{"session_id", "outcome"}, {sessionOutcomeCanaries[0], "accepted"}, {sessionOutcomeCanaries[1], "rejected"},
		{sessionOutcomeCanaries[0] + "-after", "accepted"}, {sessionOutcomeCanaries[1] + "-after", "rejected"},
		{sessionOutcomeCanaries[3], "accepted"}, {"private-context-before", "accepted"},
		{sessionOutcomeCanaries[0], "accepted"},
	}
	dir := t.TempDir()
	path, outcomes := filepath.Join(dir, "private-spend.json"), filepath.Join(dir, "private-outcomes.csv")
	writeSessionOutcomeRows(t, path, rows)
	writeSessionOutcomeLabels(t, outcomes, labels)
	return path, outcomes, rows, labels
}

func sessionOutcomeCLIRow(index int, id, at, cost string) map[string]any {
	return map[string]any{
		"request_id": fmt.Sprintf("private-request-%d", index), "session_id": id,
		"call_type": "completion", "status": "success", "startTime": at, "endTime": at,
		"prompt_tokens": 10, "completion_tokens": 2, "total_tokens": 12, "spend": cost,
		"model": "private-model", "api_key": "private-key", "team_id": "private-team", "agent_id": "private-agent",
		"gateway_retry_count": index % 2 * 2, "attempted_fallbacks": 99,
	}
}

func writeSessionOutcomeRows(t *testing.T, path string, rows []map[string]any) {
	t.Helper()
	data, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func writeSessionOutcomeLabels(t *testing.T, path string, labels [][]string) {
	t.Helper()
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.WriteAll(labels); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buffer.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
}

func sessionOutcomeCLIArgs(source, path, outcomes, format string, pair, hashes bool) []string {
	args := []string{"investigate", "--" + source + "-spend", path, "--session-outcomes", outcomes, "--format", format}
	if pair {
		args = append(args, "--before-period", "2026-09-02", "--after-period", "2026-09-03")
	} else {
		args = append(args, "--period", "2026-09-02")
	}
	if hashes {
		args = append(args, "--show-hashes")
	}
	return args
}

func assertSessionOutcomeCLIPrivacy(t *testing.T, text string, paths ...string) {
	t.Helper()
	for _, canary := range append(append([]string{}, sessionOutcomeCanaries...), paths...) {
		if strings.Contains(text, canary) {
			t.Fatal("raw outcome, source identity, secret or local path leaked")
		}
	}
}

func TestSessionOutcomeCLIBothSourcesAndPeriods(t *testing.T) {
	path, outcomes, _, _ := sessionOutcomeCLIFixture(t)
	t.Setenv("SESSION_OUTCOME_CLI_SECRET", strings.Repeat("private-secret", 4))
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, pair := range []bool{false, true} {
			for _, format := range []string{"text", "json"} {
				for _, hashes := range []bool{false, true} {
					args := sessionOutcomeCLIArgs(source, path, outcomes, format, pair, hashes)
					args = append(args, "--hash-secret-env", "SESSION_OUTCOME_CLI_SECRET")
					var out, errout bytes.Buffer
					if code := Run(args, &out, &errout); code != 0 || errout.Len() != 0 {
						t.Fatalf("source=%s pair=%v format=%s hashes=%v exit=%d stderr=%s", source, pair, format, hashes, code, &errout)
					}
					assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
					if format == "json" {
						assertSessionOutcomeJSON(t, out.Bytes(), source, pair, hashes)
					} else {
						assertSessionOutcomeText(t, out.String(), pair, hashes)
					}
				}
			}
		}
	}
}

func assertSessionOutcomeJSON(t *testing.T, data []byte, source string, pair, hashes bool) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	assertSessionOutcomeMetadata(t, report, source, pair)
	for index, window := range report.Windows {
		assertSessionOutcomeCohort(t, window.Cohort, index)
		assertSessionOutcomeWindowEvidence(t, window, hashes)
		assertSessionOutcomeRetries(t, window.Cohort.Retries, source)
	}
	if pair && report.Windows[0].Models[0].Hash != report.Windows[1].Models[0].Hash {
		t.Fatal("model hashes must stay stable across both windows")
	}
}

func assertSessionOutcomeMetadata(t *testing.T, report spend.SessionOutcomeReport, source string, pair bool) {
	t.Helper()
	windows := 1
	if pair {
		windows = 2
	}
	if report.Source != source || report.Schema != "fleetdiff-session-outcomes/v1" {
		t.Fatal("report source or schema changed")
	}
	if report.Grouping != "session_id_only" || report.ExportCompleteness != "unknown" {
		t.Fatal("report contract changed")
	}
	if len(report.Windows) != windows || report.Outcomes != 6 || report.UnmatchedOutcomes != 1 {
		t.Fatal("period or global outcome coverage changed")
	}
}

func assertSessionOutcomeCohort(t *testing.T, metrics spend.SessionOutcomeMetrics, index int) {
	t.Helper()
	if metrics.EligibleSessions != 2 || metrics.AcceptedSessions != 1 || metrics.RejectedSessions != 1 {
		t.Fatal("cost and acceptance must use the same eligible cohort")
	}
	if metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != 50 {
		t.Fatal("cost and acceptance must use the same eligible cohort")
	}
	if metrics.RecordedSpendUSD == nil || metrics.CostPerAcceptedSessionUSD == nil ||
		metrics.NeverAcceptedSpendUSD == nil {
		t.Fatal("eligible money missing")
	}
	if *metrics.RecordedSpendUSD != []string{"3", "6"}[index] {
		t.Fatal("rejected spend was lost from the numerator or retries multiplied cost")
	}
	if *metrics.CostPerAcceptedSessionUSD != []string{"3", "6"}[index] {
		t.Fatal("cost ratio lost rejected spend or multiplied retries")
	}
	if *metrics.NeverAcceptedSpendUSD != []string{"1", "2"}[index] {
		t.Fatal("rejected spend not reported separately")
	}
}

func assertSessionOutcomeWindowEvidence(t *testing.T, window spend.SessionOutcomeWindow, hashes bool) {
	t.Helper()
	coverage := window.Coverage
	if coverage.Sessions != 3 || coverage.ExcludedSessions != 1 || coverage.MissingOutcomes != 1 {
		t.Fatal("missing outcome was treated as rejected")
	}
	if len(window.Models) != 1 || window.Models[0].Alias != "model-1" || (window.Models[0].Hash != "") != hashes {
		t.Fatal("uniform-model aliases or explicit hash selection changed")
	}
}

func assertSessionOutcomeRetries(t *testing.T, retries spend.SessionOutcomeRetryCoverage, source string) {
	t.Helper()
	if source == "agentgateway" {
		if retries.KnownRows != 2 || retries.RecordedRetries == nil || *retries.RecordedRetries != 2 {
			t.Fatal("gateway retry counter not retained")
		}
	} else if retries.RecordedRetries != nil || retries.MissingRows != 2 {
		t.Fatal("LiteLLM fallback or gateway fields were inferred as retry evidence")
	}
}

func assertSessionOutcomeText(t *testing.T, text string, pair, hashes bool) {
	t.Helper()
	if !strings.HasPrefix(text, "Cost per accepted session\n") {
		t.Fatal("session metric must lead")
	}
	for _, want := range []string{
		"Cost per accepted session: $3.00", "Acceptance rate: 50.00% (1 accepted of 2 eligible sessions)",
		"same eligible cohort (accepted and rejected): $3.00", "Rejected (never accepted) spend: $1.00",
		"Missing outcomes: 1", "1 unmatched outcomes across all context", "Export completeness: unknown",
		"never a cost multiplier", "not a session timeout", "differences do not establish cause",
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("missing report line %q", want)
		}
	}
	if strings.Contains(text, "Hash:") != hashes || strings.Contains(text, "After:") != pair {
		t.Fatal("period or hash visibility changed")
	}
	if pair && !strings.Contains(text, "Cost per accepted session: $6.00") {
		t.Fatal("second-period numerator changed")
	}
}

func TestSessionOutcomeCLIZeroAccepted(t *testing.T) {
	path, outcomes, _, labels := sessionOutcomeCLIFixture(t)
	for _, label := range labels[1:] {
		label[1] = "rejected"
	}
	writeSessionOutcomeLabels(t, outcomes, labels)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, format := range []string{"text", "json"} {
			var out, errout bytes.Buffer
			if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, format, false, false), &out, &errout); code != 0 {
				t.Fatal(code, errout.String())
			}
			assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
			if format == "text" {
				if !strings.Contains(out.String(), "unavailable; no accepted sessions in the eligible cohort") {
					t.Fatal("zero acceptances must not produce a ratio")
				}
				if !strings.Contains(out.String(), "Acceptance rate: 0.00%") {
					t.Fatal("zero acceptances must not produce a ratio")
				}
			} else {
				var report spend.SessionOutcomeReport
				if err := json.Unmarshal(out.Bytes(), &report); err != nil {
					t.Fatal(err)
				}
				m := report.Windows[0].Cohort
				if m.CostPerAcceptedSessionUSD != nil || m.AcceptancePercent == nil || *m.AcceptancePercent != 0 {
					t.Fatal("zero accepted ratio or rate incorrect")
				}
			}
		}
	}
}
