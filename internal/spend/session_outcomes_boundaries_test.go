// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"fmt"
	"reflect"
	"testing"
)

func outcomeIntervalRow(id, session, start, end string) map[string]string {
	row := outcomeRow(id, session, start, "1", "model")
	row["endTime"] = end
	return row
}

func outcomeIntersectionRows() []map[string]string {
	return []map[string]string{
		outcomeRow("1", "prior-starts", "2026-09-01T12:00:00Z", "1", "model"),
		outcomeRow("2", "prior-starts", "2026-09-02T12:00:00Z", "1", "model"),
		outcomeRow("3", "prior-starts", "2026-09-02T13:00:00Z", "1", "model"),
		outcomeIntervalRow("4", "crosses-start", "2026-09-01T23:30:00Z", "2026-09-02T00:15:00Z"),
		outcomeIntervalRow("5", "touches-start", "2026-09-01T23:30:00Z", "2026-09-02T00:00:00Z"),
		outcomeRow("6", "gap-only", "2026-09-01T12:00:00Z", "1", "model"),
		outcomeRow("7", "gap-only", "2026-09-04T12:00:00Z", "1", "model"),
		outcomeRow("8", "cross-window", "2026-09-03T12:00:00Z", "1", "model"),
		outcomeRow("9", "cross-window", "2026-09-02T12:00:00Z", "1", "model"),
		outcomeIntervalRow("10", "spans-both", "2026-09-01T23:30:00Z", "2026-09-04T00:00:00Z"),
		outcomeRow("11", "prior-only", "2026-09-01T12:00:00Z", "1", "model"),
	}
}

func TestSessionOutcomesUnownedClippedIntersections(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, pair := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/pair=%t", source, pair), func(t *testing.T) {
				opts := outcomeOptions(t, source, "session_id,outcome\nprior-starts,accepted\ncrosses-start,accepted\n"+
					"touches-start,accepted\ngap-only,accepted\ncross-window,accepted\nspans-both,accepted\nprior-only,accepted\n")
				if pair {
					opts.Period, opts.BeforePeriod, opts.AfterPeriod = "", "2026-09-02", "2026-09-03"
				}
				report, err := ReviewSessionOutcomes(writeRows(t, outcomeIntersectionRows()), opts)
				if err != nil {
					t.Fatal(err)
				}
				want := []SessionOutcomeCoverage{{Sessions: 1, CrossesPeriodEnd: 1, UnownedClipped: 3}}
				if pair {
					want = append(want, SessionOutcomeCoverage{UnownedClipped: 2})
				}
				if len(report.Windows) != len(want) {
					t.Fatal("wrong period selection")
				}
				for index, window := range report.Windows {
					if window.Coverage != want[index] {
						t.Fatalf("coverage %+v, want %+v", window.Coverage, want[index])
					}
					if window.ExcludedOutcomes != (SessionOutcomePopulation{}) || window.AllOutcomesFloor != nil {
						t.Fatal("unowned costs entered outcome populations", window)
					}
					if index == 0 {
						metrics := window.Cohort
						if metrics.EligibleSessions != 1 || metrics.AcceptedSessions != 1 || metrics.RejectedSessions != 0 ||
							metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != 100 {
							t.Fatal("cross-period session with later context must remain eligible", metrics)
						}
						outcomeMoney(t, metrics.RecordedSpendUSD, "2")
						outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "0")
						outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "2")
						if len(window.Models) != 1 || window.Models[0].Mixed || !reflect.DeepEqual(window.Models[0].Metrics, metrics) {
							t.Fatal("model metrics must include only the owned session's entire known cost", window.Models)
						}
					} else {
						assertOutcomeEmptyCohort(t, window.Cohort)
						if len(window.Models) != 0 {
							t.Fatal("unowned costs entered model metrics")
						}
					}
				}
				if report.UnmatchedOutcomes != 0 {
					t.Fatal("context labels misclassified as unmatched")
				}
			})
		}
	}
}

func assertOutcomeEmptyCohort(t *testing.T, metrics SessionOutcomeMetrics) {
	t.Helper()
	if metrics.EligibleSessions != 0 || metrics.AcceptedSessions != 0 || metrics.RejectedSessions != 0 {
		t.Fatal("excluded/unowned session entered the eligible cohort", metrics)
	}
	if metrics.RecordedSpendUSD != nil || metrics.NeverAcceptedSpendUSD != nil ||
		metrics.CostPerAcceptedSessionUSD != nil || metrics.AcceptancePercent != nil {
		t.Fatal("empty cohort gained money or an acceptance rate", metrics)
	}
}

func TestSessionOutcomesNearEndClippingBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, laterContext := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/context=%t", source, laterContext), func(t *testing.T) {
				opts := outcomeOptions(t, source, "session_id,outcome\nnear-end,accepted\n")
				rows := []map[string]string{
					outcomeRow("before", "", "2026-09-01T12:00:00Z", "0", "model"),
					outcomeIntervalRow("near", "near-end", "2026-09-02T23:30:00Z", "2026-09-02T23:31:00Z"),
				}
				if laterContext {
					rows = append(rows, outcomeRow("after", "", "2026-09-03T12:00:00Z", "0", "model"))
				}
				report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
				if err != nil {
					t.Fatal(err)
				}
				assertOutcomeEndEdge(t, report, laterContext)
			})
		}
	}
}

func assertOutcomeEndEdge(t *testing.T, report SessionOutcomeReport, laterContext bool) {
	t.Helper()
	window := report.Windows[0]
	want := SessionOutcomeCoverage{Sessions: 1}
	if !laterContext {
		want.ExcludedSessions, want.PossiblyClipped = 1, 1
	}
	if window.Coverage != want {
		t.Fatalf("end-edge coverage %+v, want %+v", window.Coverage, want)
	}
	if report.ExportCompleteness != "unknown" {
		t.Fatal("later context certified completeness")
	}
	if window.AllOutcomesFloor != nil {
		t.Fatal("complete costs acquired a missing-cost floor")
	}
	if !laterContext {
		assertOutcomeEmptyCohort(t, window.Cohort)
		knownSpend := "1"
		wantPopulation := SessionOutcomePopulation{AcceptedSessions: 1, KnownSpendUSD: &knownSpend}
		if !reflect.DeepEqual(window.ExcludedOutcomes, wantPopulation) {
			t.Fatal("possibly clipped outcome lost its known cost", window.ExcludedOutcomes)
		}
		return
	}
	if window.ExcludedOutcomes != (SessionOutcomePopulation{}) {
		t.Fatal("eligible session entered excluded outcomes", window.ExcludedOutcomes)
	}
	metrics := window.Cohort
	if metrics.EligibleSessions != 1 || metrics.AcceptedSessions != 1 || metrics.RejectedSessions != 0 {
		t.Fatal(metrics)
	}
	outcomeMoney(t, metrics.RecordedSpendUSD, "1")
	outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "0")
	outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "1")
	if metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != 100 {
		t.Fatal(metrics)
	}
}
