// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"fmt"
	"testing"
	"time"
)

func TestSessionOutcomesTailWarningsInformational(t *testing.T) {
	tail := time.Date(2026, 9, 3, 0, 10, 0, 0, time.UTC)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, gap := range []time.Duration{0, 30 * time.Minute, time.Hour, time.Hour + time.Nanosecond, 6 * time.Hour} {
			t.Run(fmt.Sprintf("%s/%s", source, gap), func(t *testing.T) {
				opts := outcomeOptions(t, source, "session_id,outcome\nlong,accepted\n")
				opts.Period, opts.BeforePeriod, opts.AfterPeriod = "", "2026-09-02", "2026-09-03"
				rows := []map[string]string{
					outcomeRow("later", "", tail.Add(gap).Format(time.RFC3339Nano), "0", "model"),
					outcomeRow("before", "", "2026-09-01T12:00:00Z", "0", "model"),
					outcomeRow("first", "long", "2026-09-02T12:00:00Z", "1", "model"),
					outcomeRow("last", "long", tail.Format(time.RFC3339Nano), "2", "model"),
				}
				report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
				if err != nil {
					t.Fatal(err)
				}
				window := report.Windows[0]
				want := SessionOutcomeCoverage{Sessions: 1, CrossesPeriodEnd: 1}
				if gap <= time.Hour {
					want.NearExportEnd = 1
				}
				if window.Coverage != want {
					t.Fatalf("coverage %+v, want %+v", window.Coverage, want)
				}
				if window.Cohort.EligibleSessions != 1 || window.Cohort.AcceptedSessions != 1 {
					t.Fatal(window.Cohort)
				}
				outcomeMoney(t, window.Cohort.RecordedSpendUSD, "3")
				outcomeMoney(t, window.Cohort.CostPerAcceptedSessionUSD, "3")
				if report.Windows[1].Coverage != (SessionOutcomeCoverage{UnownedClipped: 1}) {
					t.Fatal("warning or spend moved into a later owner", report.Windows[1])
				}
				assertOutcomeEmptyCohort(t, report.Windows[1].Cohort)
			})
		}
	}
}

func TestSessionOutcomesTailWarningPopulation(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			opts := outcomeOptions(t, source, "session_id,outcome\na,accepted\nb,rejected\nd,accepted\nprior,accepted\n")
			rows := []map[string]string{
				outcomeRow("prior-first", "prior", "2026-09-01T12:00:00Z", "100", "model"),
				outcomeRow("a-first", "a", "2026-09-02T12:00:00Z", "2", "model"),
				outcomeRow("a-last", "a", "2026-09-03T00:10:00Z", "2", "model"),
				outcomeRow("b", "b", "2026-09-02T23:35:00Z", "1", "model"),
				outcomeRow("c", "c", "2026-09-02T23:50:00Z", "5", "model"),
				outcomeRow("d", "d", "2026-09-02T23:55:00Z", "", "model"),
				outcomeRow("prior-last", "prior", "2026-09-02T23:58:00Z", "100", "model"),
				outcomeRow("later", "", "2026-09-03T00:20:00Z", "0", "model"),
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			window := report.Windows[0]
			if window.Coverage != (SessionOutcomeCoverage{
				Sessions: 4, ExcludedSessions: 2, MissingOutcomes: 1, MissingSpend: 1,
				CrossesPeriodEnd: 1, NearExportEnd: 4, UnownedClipped: 1,
			}) {
				t.Fatal(window.Coverage)
			}
			if window.Cohort.AcceptedSessions != 1 || window.Cohort.RejectedSessions != 1 {
				t.Fatal(window.Cohort)
			}
			outcomeMoney(t, window.Cohort.CostPerAcceptedSessionUSD, "5")
			if window.AllOutcomesFloor == nil || window.AllOutcomesFloor.Population.AcceptedSessions != 2 {
				t.Fatal("tail warning changed the all-outcomes denominator", window.AllOutcomesFloor)
			}
			outcomeMoney(t, window.AllOutcomesFloor.CostPerAcceptedAtLeastUSD, "2.5")
		})
	}
}
