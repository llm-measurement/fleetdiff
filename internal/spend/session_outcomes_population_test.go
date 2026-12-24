// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"fmt"
	"math/big"
	"reflect"
	"testing"
)

func TestSessionOutcomesCrossPeriodContext(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, later := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/context=%t", source, later), func(t *testing.T) {
				opts := outcomeOptions(t, source, "session_id,outcome\nlong,accepted\n")
				opts.Period, opts.BeforePeriod, opts.AfterPeriod = "", "2026-09-02", "2026-09-03"
				rows := []map[string]string{
					outcomeRow("context-before", "", "2026-09-01T12:00:00Z", "0", "model"),
					outcomeRow("first", "long", "2026-09-02T12:00:00Z", "2", "model"),
					outcomeIntervalRow("last", "long", "2026-09-03T12:00:00Z", "2026-09-04T12:00:00Z"),
				}
				if later {
					rows = append(rows, outcomeRow("context-after", "", "2026-09-05T12:00:00Z", "0", "model"))
				}
				report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
				if err != nil {
					t.Fatal(err)
				}
				before, after := report.Windows[0], report.Windows[1]
				want := SessionOutcomeCoverage{Sessions: 1, CrossesPeriodEnd: 1}
				if !later {
					want.NearExportEnd = 1
				}
				if before.Coverage != want || after.Coverage != (SessionOutcomeCoverage{UnownedClipped: 1}) {
					t.Fatal("first-call ownership or crossing coverage lost", report.Windows)
				}
				assertOutcomeEmptyCohort(t, after.Cohort)
				assertOutcomeAcceptedKnownCost(t, before.Cohort, "3")
				if len(before.Models) != 1 || before.Models[0].Mixed || !reflect.DeepEqual(before.Models[0].Metrics, before.Cohort) || len(after.Models) != 0 {
					t.Fatal("whole-session model costs must remain in the first-call period", report.Windows)
				}
				if before.ExcludedOutcomes != (SessionOutcomePopulation{}) || after.ExcludedOutcomes != (SessionOutcomePopulation{}) ||
					before.AllOutcomesFloor != nil || after.AllOutcomesFloor != nil {
					t.Fatal("tail warning or unowned context entered excluded populations or cost floors", report.Windows)
				}
			})
		}
	}
}

func TestSessionOutcomesExcludedPopulationAndFloor(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			opts := outcomeOptions(t, source, "session_id,outcome\na,accepted\nb,rejected\nc,accepted\nd,rejected\ne,accepted\nprior,accepted\nabsent,accepted\n")
			rows := []map[string]string{
				outcomeRow("ctx", "", "2026-09-01T12:00:00Z", "0", "model"),
				outcomeRow("a", "a", "2026-09-02T12:00:00Z", "1.5", "model"),
				outcomeRow("b", "b", "2026-09-02T12:01:00Z", "2", "model"),
				outcomeRow("c1", "c", "2026-09-02T12:02:00Z", "3", "model"),
				outcomeRow("c2", "c", "2026-09-02T12:03:00Z", "", "model"),
				outcomeRow("d1", "d", "2026-09-02T12:04:00Z", "4", "model"),
				outcomeRow("d2", "d", "2026-09-02T12:05:00Z", "invalid-private", "model"),
				outcomeRow("e1", "e", "2026-09-02T12:06:00Z", "2", "model"),
				outcomeRow("e2", "e", "2026-09-06T12:00:00Z", "3", "model"),
				outcomeRow("unlabeled", "no-label", "2026-09-02T12:07:00Z", "100", "model"),
				outcomeRow("prior1", "prior", "2026-09-01T12:01:00Z", "100", "model"),
				outcomeRow("prior2", "prior", "2026-09-02T12:08:00Z", "100", "model"),
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			window := report.Windows[0]
			if window.Coverage != (SessionOutcomeCoverage{
				Sessions: 6, ExcludedSessions: 3, MissingOutcomes: 1, MissingSpend: 1, InvalidSpend: 1,
				CrossesPeriodEnd: 1, NearExportEnd: 1, UnownedClipped: 1,
			}) {
				t.Fatal("tail warning must not exclude or migrate the crossing session", window.Coverage)
			}
			metrics := window.Cohort
			if metrics.EligibleSessions != 3 || metrics.AcceptedSessions != 2 || metrics.RejectedSessions != 1 ||
				metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != float64(200)/3 {
				t.Fatal("whole known crossing cost must enter the same accepted/rejected cohort", metrics)
			}
			outcomeMoney(t, metrics.RecordedSpendUSD, "8.5")
			outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "2")
			outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "4.25")
			excluded := window.ExcludedOutcomes
			if excluded.AcceptedSessions != 1 || excluded.RejectedSessions != 1 || excluded.MissingSpend != 1 || excluded.InvalidSpend != 1 {
				t.Fatal("excluded outcomes hidden or counted twice", excluded)
			}
			outcomeMoney(t, excluded.KnownSpendUSD, "7")
			floor := window.AllOutcomesFloor
			if floor == nil || floor.Population.AcceptedSessions != 3 || floor.Population.RejectedSessions != 2 ||
				floor.Population.MissingSpend != 1 || floor.Population.InvalidSpend != 1 {
				t.Fatal("floor denominator must include every owned accepted session", floor)
			}
			outcomeMoney(t, floor.Population.KnownSpendUSD, "15.5")
			outcomeMoney(t, floor.CostPerAcceptedAtLeastUSD, "5.1666666666666")
			if report.UnmatchedOutcomes != 1 {
				t.Fatal("unmatched outcome entered the denominator")
			}
		})
	}
}

func TestSessionOutcomeFloorNeverRoundsUp(t *testing.T) {
	for _, amount := range []string{"2", "0.00000000000000000002", "12345678901234567890.123456789"} {
		value, ok := new(big.Rat).SetString(amount)
		if !ok {
			t.Fatal(amount)
		}
		text := sessionOutcomeFloorText(value, 3)
		floor, ok := new(big.Rat).SetString(text)
		if !ok || floor.Sign() <= 0 || new(big.Rat).Mul(floor, big.NewRat(3, 1)).Cmp(value) > 0 {
			t.Fatalf("at least %s would overstate %s / 3", text, amount)
		}
	}
}

func TestSessionOutcomeFloorNoAcceptedOrKnownCosts(t *testing.T) {
	for _, label := range []string{"accepted", "rejected"} {
		t.Run(label, func(t *testing.T) {
			opts := outcomeOptions(t, "agentgateway", "session_id,outcome\nmissing,"+label+"\n")
			rows := []map[string]string{
				outcomeRow("before", "", "2026-09-01T12:00:00Z", "0", "model"),
				outcomeRow("missing", "missing", "2026-09-02T12:00:00Z", "", "model"),
				outcomeRow("after", "", "2026-09-04T12:00:00Z", "0", "model"),
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			floor := report.Windows[0].AllOutcomesFloor
			if floor == nil || floor.Population.MissingSpend != 1 {
				t.Fatal(floor)
			}
			outcomeMoney(t, floor.Population.KnownSpendUSD, "0")
			if label == "accepted" {
				outcomeMoney(t, floor.CostPerAcceptedAtLeastUSD, "0")
			} else if floor.CostPerAcceptedAtLeastUSD != nil {
				t.Fatal("zero acceptances produced a ratio")
			}
			assertOutcomeEmptyCohort(t, report.Windows[0].Cohort)
		})
	}
}
