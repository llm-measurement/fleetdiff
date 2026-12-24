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

func TestSessionOutcomePopulationText(t *testing.T) {
	known, floor := "2", "0.666666666666"
	window := spend.SessionOutcomeWindow{
		ExcludedOutcomes: spend.SessionOutcomePopulation{AcceptedSessions: 2, RejectedSessions: 1, KnownSpendUSD: &known},
		AllOutcomesFloor: &spend.SessionOutcomeCostFloor{
			Population:                spend.SessionOutcomePopulation{AcceptedSessions: 3, RejectedSessions: 2, KnownSpendUSD: &known, MissingSpend: 1},
			CostPerAcceptedAtLeastUSD: &floor,
		},
	}
	var out bytes.Buffer
	renderSessionOutcomePopulation(&out, window)
	for _, text := range []string{
		"Excluded sessions with outcomes: 2 accepted; 1 rejected; known spend: $2.00",
		"All owned sessions with outcomes: 3 accepted; 2 rejected; known spend: $2.00",
		"at least $0.666666666666", "missing spend is not zero", "not unseen requests",
	} {
		if !strings.Contains(out.String(), text) {
			t.Fatalf("missing %q in %s", text, out.String())
		}
	}
	if strings.Contains(out.String(), "$0.67") {
		t.Fatal("lower bound rounded upward")
	}
}

func TestSessionOutcomePopulationEmptyAndNoAcceptedText(t *testing.T) {
	var out bytes.Buffer
	renderSessionOutcomePopulation(&out, spend.SessionOutcomeWindow{})
	if !strings.Contains(out.String(), "0 accepted; 0 rejected; known spend: unavailable") || strings.Contains(out.String(), "at least") {
		t.Fatal(out.String())
	}
	out.Reset()
	renderSessionOutcomePopulation(&out, spend.SessionOutcomeWindow{AllOutcomesFloor: &spend.SessionOutcomeCostFloor{}})
	if !strings.Contains(out.String(), "Cost floor: unavailable; no accepted sessions") {
		t.Fatal(out.String())
	}
}

func TestSessionOutcomeCLIPartialSpendDisclosure(t *testing.T) {
	path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
	rows = append(rows, sessionOutcomeCLIRow(8, sessionOutcomeCanaries[0], "2026-09-02T12:01:00Z", ""))
	writeSessionOutcomeRows(t, path, rows)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, hashes := range []bool{false, true} {
			for _, format := range []string{"text", "json"} {
				var out, errout bytes.Buffer
				if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, format, false, hashes), &out, &errout); code != 0 || errout.Len() != 0 {
					t.Fatal(code, errout.String())
				}
				assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
				if format == "text" {
					for _, text := range []string{
						"Excluded sessions with outcomes: 1 accepted; 0 rejected; known spend: $2.00",
						"All owned sessions with outcomes: 1 accepted; 1 rejected; known spend: $3.00",
						"at least $3.00", "no accepted sessions in the eligible cohort",
					} {
						if !strings.Contains(out.String(), text) {
							t.Fatalf("missing %q", text)
						}
					}
				} else {
					assertSessionOutcomePartialJSON(t, out.Bytes())
				}
			}
		}
	}
}

func assertSessionOutcomePartialJSON(t *testing.T, data []byte) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	window := report.Windows[0]
	if window.Cohort.CostPerAcceptedSessionUSD != nil || window.Cohort.RejectedSessions != 1 || window.ExcludedOutcomes.AcceptedSessions != 1 {
		t.Fatal("headline and excluded populations were mixed", window)
	}
	floor := window.AllOutcomesFloor
	if floor == nil || floor.Population.AcceptedSessions != 1 || floor.Population.RejectedSessions != 1 {
		t.Fatal("missing floor population", floor)
	}
	assertSessionOutcomeMoneyValue(t, window.ExcludedOutcomes.KnownSpendUSD, "2")
	assertSessionOutcomeMoneyValue(t, floor.Population.KnownSpendUSD, "3")
	assertSessionOutcomeMoneyValue(t, floor.CostPerAcceptedAtLeastUSD, "3")
}
