// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func TestSessionOutcomeCLIExclusionsAndMixedModels(t *testing.T) {
	path, outcomes, rows, labels := sessionOutcomeCLIFixture(t)
	rows[1]["model"] = nil
	rows = append(rows,
		sessionOutcomeCLIRow(8, "private-missing", "2026-09-02T15:00:00Z", "1"),
		sessionOutcomeCLIRow(9, "private-missing", "2026-09-02T15:01:00Z", ""),
		sessionOutcomeCLIRow(10, "private-invalid", "2026-09-02T16:00:00Z", "1"),
		sessionOutcomeCLIRow(11, "private-invalid", "2026-09-02T16:01:00Z", "-1"),
		sessionOutcomeCLIRow(12, "private-clipped", "2026-09-02T17:00:00Z", "0"),
		sessionOutcomeCLIRow(13, "private-mixed", "2026-09-02T18:00:00Z", "0.5"),
		sessionOutcomeCLIRow(14, "private-mixed", "2026-09-02T18:01:00Z", "0.5"),
		sessionOutcomeCLIRow(15, sessionOutcomeCanaries[2], "2026-09-02T22:00:00Z", ""),
		sessionOutcomeCLIRow(16, sessionOutcomeCanaries[2], "2026-09-02T23:00:00Z", "-1"),
	)
	rows[12]["endTime"], rows[16]["endTime"] = "2026-09-03T01:00:00Z", "2026-09-03T01:00:00Z"
	rows[14]["model"] = "private-model-other"
	for _, id := range []string{"private-missing", "private-invalid", "private-clipped", "private-mixed"} {
		labels = append(labels, []string{id, "accepted"})
	}
	writeSessionOutcomeRows(t, path, rows)
	writeSessionOutcomeLabels(t, outcomes, labels)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, format := range []string{"text", "json"} {
			var out, errout bytes.Buffer
			if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, format, true, true), &out, &errout); code != 0 {
				t.Fatal(code, errout.String())
			}
			assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes,
				"private-missing", "private-invalid", "private-clipped", "private-mixed")
			if format == "json" {
				assertSessionOutcomeExclusions(t, out.Bytes())
			} else {
				for _, want := range []string{
					"mixed (including unknown model evidence)", "Missing recorded spend: 2", "Invalid recorded spend: 2",
					"Clipped sessions: 2", "Possibly clipped sessions: 0", "excluded sessions: 4 (each excluded once)",
					"Sessions with missing model evidence: 1", "Zero recorded spend rows, origin unknown: 1",
					"Exclusion counts can overlap", "Cost per accepted session: $2.00",
				} {
					if !strings.Contains(out.String(), want) {
						t.Fatalf("missing coverage or model line %q", want)
					}
				}
			}
		}
	}
}

func assertSessionOutcomeExclusions(t *testing.T, data []byte) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	window := report.Windows[0]
	c, m := window.Coverage, window.Cohort
	if c.Sessions != 7 || c.ExcludedSessions != 4 || c.MissingOutcomes != 1 {
		t.Fatalf("whole-session or overlapping exclusions changed: %+v", c)
	}
	if c.MissingSpend != 2 || c.InvalidSpend != 2 || c.Clipped != 2 {
		t.Fatalf("whole-session or overlapping exclusions changed: %+v", c)
	}
	if c.MissingModelSessions != 1 || c.ZeroSpendRows != 1 || m.EligibleSessions != 3 || m.AcceptedSessions != 2 {
		t.Fatal("missing model or explicit zero erased otherwise known spend")
	}
	if m.RecordedSpendUSD == nil || m.CostPerAcceptedSessionUSD == nil {
		t.Fatal("eligible cohort lost money")
	}
	if *m.RecordedSpendUSD != "4" || *m.CostPerAcceptedSessionUSD != "2" {
		t.Fatal("incomplete session subtotal entered headline")
	}
	if len(window.Models) != 2 || !window.Models[1].Mixed || window.Models[1].Alias != "mixed" {
		t.Fatal("nonuniform or missing models must stay in explicit mixed bucket")
	}
	if window.Models[1].Metrics.EligibleSessions != 2 {
		t.Fatal("nonuniform or missing models must stay in explicit mixed bucket")
	}
	if report.Windows[1].Coverage.Sessions != 3 {
		t.Fatal("cross-period session was counted again after its first call")
	}
}

func TestSessionOutcomeCLIBoundaryWindowIsDescriptive(t *testing.T) {
	path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
	rows = rows[1:3]
	rows[0]["startTime"], rows[0]["endTime"] = "2026-09-02T00:15:00Z", "2026-09-02T00:15:00Z"
	writeSessionOutcomeRows(t, path, rows)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, smallWindow := range []bool{false, true} {
			args := sessionOutcomeCLIArgs(source, path, outcomes, "json", false, false)
			if smallWindow {
				args = append(args, "--session-counter-window=5m")
			}
			var out, errout bytes.Buffer
			if code := Run(args, &out, &errout); code != 0 {
				t.Fatal(code, errout.String())
			}
			var report spend.SessionOutcomeReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.ExportCompleteness != "unknown" || (report.Windows[0].Coverage.PossiblyClipped == 0) != smallWindow {
				t.Fatal("edge warning must not establish export completeness")
			}
		}
	}
}

func TestSessionOutcomeEmptyCohortText(t *testing.T) {
	var out bytes.Buffer
	renderSessionOutcomeMetrics(&out, spend.SessionOutcomeMetrics{}, sessionOutcomeMoneyText{})
	for _, want := range []string{
		"no accepted sessions", "no eligible sessions", "spend: unavailable", "retries (known rows only): unavailable",
	} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("empty cohort must retain unknown values: %q", want)
		}
	}
	if strings.Contains(out.String(), "$0") || strings.Contains(out.String(), "0.00%") {
		t.Fatal("empty cohort was converted to zero cost or acceptance")
	}
}

func TestSessionOutcomeCLIPartialRetryCoverage(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
		rows[1]["gateway_retry_count"] = 3
		rows[2]["gateway_retry_count"] = nil
		if invalid {
			rows[2]["gateway_retry_count"] = sessionOutcomeCanaries[3]
		}
		rows[1]["prompt_tokens"], rows[1]["completion_tokens"], rows[1]["total_tokens"] = nil, nil, nil
		writeSessionOutcomeRows(t, path, rows)
		for _, format := range []string{"text", "json"} {
			var out, errout bytes.Buffer
			args := sessionOutcomeCLIArgs("agentgateway", path, outcomes, format, false, true)
			if code := Run(args, &out, &errout); code != 0 {
				t.Fatal(code, errout.String())
			}
			assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
			if format == "text" {
				if !strings.Contains(out.String(), "Recorded gateway retries (known rows only): 3; 1 known rows") {
					t.Fatal("partial retry sum must disclose coverage")
				}
				continue
			}
			var report spend.SessionOutcomeReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			metrics := report.Windows[0].Cohort
			retries := metrics.Retries
			if retries.KnownRows != 1 || retries.RecordedRetries == nil || *retries.RecordedRetries != 3 {
				t.Fatal("retry counter must remain a partial known sum")
			}
			if (retries.InvalidRows == 1) != invalid || (retries.MissingRows == 1) == invalid {
				t.Fatal("missing and invalid retries must remain separate")
			}
			if metrics.RecordedSpendUSD == nil || *metrics.RecordedSpendUSD != "3" || metrics.EligibleSessions != 2 {
				t.Fatal("missing tokens or retries must not erase known spend or multiply cost")
			}
		}
	}
}

func TestSessionOutcomeCLIUnownedClippingIsSeparate(t *testing.T) {
	path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
	rows = append(rows,
		sessionOutcomeCLIRow(8, "private-context-before", "2026-09-02T18:00:00Z", "100"),
		sessionOutcomeCLIRow(9, "private-context-before", "2026-09-02T19:00:00Z", "100"),
		sessionOutcomeCLIRow(10, "private-context-before", "2026-09-03T18:00:00Z", "100"),
	)
	writeSessionOutcomeRows(t, path, rows)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, pair := range []bool{false, true} {
			for _, format := range []string{"text", "json"} {
				var out, errout bytes.Buffer
				args := sessionOutcomeCLIArgs(source, path, outcomes, format, pair, true)
				if code := Run(args, &out, &errout); code != 0 || errout.Len() != 0 {
					t.Fatal(code, errout.String())
				}
				assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
				if format == "json" {
					assertSessionOutcomeJSON(t, out.Bytes(), source, pair, true)
					assertSessionOutcomeUnownedCoverage(t, out.Bytes())
					continue
				}
				assertSessionOutcomeText(t, out.String(), pair, true)
				windows := 1
				if pair {
					windows = 2
				}
				for _, want := range []string{
					"Owned sessions: 3; excluded sessions: 1 (each excluded once)",
					"Unowned clipped sessions: 1 (owned outside this period; outside owned counts and headline cohort)",
					"Clipped sessions: 0",
				} {
					if strings.Count(out.String(), want) != windows {
						t.Fatalf("unowned coverage changed owned counts or lost its separate line: %q", want)
					}
				}
			}
		}
	}
}

func assertSessionOutcomeUnownedCoverage(t *testing.T, data []byte) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	for _, window := range report.Windows {
		coverage := window.Coverage
		if coverage.UnownedClipped != 1 || coverage.Sessions != 3 || coverage.ExcludedSessions != 1 {
			t.Fatal("unowned intersecting session must count once and remain separate from owned sessions")
		}
		if coverage.Clipped != 0 || coverage.PossiblyClipped != 0 {
			t.Fatal("unowned clipping must not change owned clipping counts")
		}
	}
	if strings.Count(string(data), `"unowned_clipped": 1`) != len(report.Windows) {
		t.Fatal("JSON coverage must expose the separate unowned_clipped field")
	}
}
