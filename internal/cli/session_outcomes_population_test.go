// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"encoding/json"
	"math/big"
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
	renderSessionOutcomeFloor(&out, window.AllOutcomesFloor)
	renderSessionOutcomePopulation(&out, window)
	for _, text := range []string{
		"Excluded sessions with outcomes: 2 accepted; 1 rejected; known spend: $2.00",
		"All owned sessions with outcomes: 3 accepted; 2 rejected; known spend: $2.00",
		"at least $0.666666 (known spend", "missing spend is not zero", "not unseen requests",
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
	renderSessionOutcomeFloor(&out, &spend.SessionOutcomeCostFloor{})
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

func TestSessionOutcomeFloorUSDTruncatesDown(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"0", "$0.00"},
		{"1", "$1.000000"},
		{"0.013249999", "$0.013249"},
		{"0.0132499999999999997", "$0.013249"},
		{"0.666666666666", "$0.666666"},
		{"1.9999999999999999999", "$1.999999"},
		{"1000.0132499999999999997", "$1,000.013249"},
		{"0.0000019999999999999", "$0.000001"},
		{"0.000001", "$0.000001"},
		{"0.0000009999999999999", "$0.0000009"},
		{"1e-7", "$0.0000001"},
		{"3.456e-7", "$0.0000003"},
		{"0.00000001", "$0.00000001"},
		{"6.666666666666e-301", "$0." + strings.Repeat("0", 300) + "6"},
		{"1e-320", "$0." + strings.Repeat("0", 319) + "1"},
	} {
		t.Run(test.input, func(t *testing.T) {
			input := test.input
			got := sessionOutcomeFloorUSD(&input)
			if got != test.want {
				t.Fatalf("floor %s = %s, want %s", test.input, got, test.want)
			}
			assertSessionOutcomeFloorNotAboveInput(t, test.input, got)
			if input != test.input {
				t.Fatal("floor formatting changed the source value")
			}
		})
	}
}

func assertSessionOutcomeFloorNotAboveInput(t *testing.T, input, formatted string) {
	t.Helper()
	amount, ok := new(big.Rat).SetString(input)
	if !ok {
		t.Fatal("invalid test amount")
	}
	displayed, ok := new(big.Rat).SetString(strings.ReplaceAll(strings.TrimPrefix(formatted, "$"), ",", ""))
	if !ok || displayed.Cmp(amount) > 0 {
		t.Fatalf("displayed floor %s exceeds %s", formatted, input)
	}
	if amount.Sign() > 0 && displayed.Sign() <= 0 {
		t.Fatal("nonzero floor was hidden")
	}
}

func TestSessionOutcomeFloorUSDUnavailableAndInvalid(t *testing.T) {
	if got := sessionOutcomeFloorUSD(nil); got != "unavailable" {
		t.Fatal("nil floor became money", got)
	}
	for _, value := range []string{"", "invalid", "-1"} {
		if got := sessionOutcomeFloorUSD(&value); got != "unknown" {
			t.Fatal("invalid floor became money", got)
		}
	}
}

func TestSessionOutcomeCLIFloorTextKeepsJSONPrecision(t *testing.T) {
	for _, test := range []struct{ name, cost, known, floor, text string }{
		{"tail-digits", "0.0397499999999999991", "0.0397499999999999991", "0.0132499999999999997", "$0.013249"},
		{"repeating", "2", "2", "0.666666666666", "$0.666666"},
		{"tiny", "1e-320", "0." + strings.Repeat("0", 319) + "1", "0." + strings.Repeat("0", 320) + "333333333333", "$0." + strings.Repeat("0", 320) + "3"},
		{"zero", "0", "0", "0", "$0.00"},
	} {
		for _, source := range []string{"litellm", "agentgateway"} {
			t.Run(test.name+"/"+source, func(t *testing.T) {
				path, outcomes := sessionOutcomeFloorCLIFixture(t, test.cost)
				data := sessionOutcomePopulationCLIOutput(t, source, path, outcomes, "json")
				assertSessionOutcomeFloorJSONPrecision(t, data, test.known, test.floor)
				text := string(sessionOutcomePopulationCLIOutput(t, source, path, outcomes, "text"))
				if !strings.Contains(text, "including exclusions: at least "+test.text+" (known spend") {
					t.Fatal("full CLI did not use the downward floor formatter", text)
				}
				if !strings.Contains(text, "known spend: "+sessionOutcomeKnownUSD(&test.known)+".") {
					t.Fatal("known-spend text lost precision", text)
				}
			})
		}
	}
}

func sessionOutcomeFloorCLIFixture(t *testing.T, cost string) (string, string) {
	t.Helper()
	path, outcomes, rows, labels := sessionOutcomeCLIFixture(t)
	rows[1]["spend"], rows[2]["spend"], rows[3]["spend"] = cost, "0", "0"
	labels[2][1] = "accepted"
	labels = append(labels, []string{sessionOutcomeCanaries[2], "accepted"})
	rows = append(rows, sessionOutcomeCLIRow(8, sessionOutcomeCanaries[0], "2026-09-02T12:01:00Z", ""))
	writeSessionOutcomeRows(t, path, rows)
	writeSessionOutcomeLabels(t, outcomes, labels)
	return path, outcomes
}

func sessionOutcomePopulationCLIOutput(t *testing.T, source, path, outcomes, format string) []byte {
	t.Helper()
	var out, errout bytes.Buffer
	if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, format, false, false), &out, &errout); code != 0 || errout.Len() != 0 {
		t.Fatal(code, errout.String())
	}
	assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
	return out.Bytes()
}

func assertSessionOutcomeFloorJSONPrecision(t *testing.T, data []byte, known, floor string) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Windows) != 1 || report.Windows[0].AllOutcomesFloor == nil {
		t.Fatal("missing cost floor")
	}
	actual := report.Windows[0].AllOutcomesFloor
	if actual.Population.AcceptedSessions != 3 || actual.Population.MissingSpend != 1 {
		t.Fatal("unexpected floor population", actual.Population)
	}
	assertSessionOutcomeMoneyValue(t, actual.Population.KnownSpendUSD, known)
	assertSessionOutcomeMoneyValue(t, actual.CostPerAcceptedAtLeastUSD, floor)
}
