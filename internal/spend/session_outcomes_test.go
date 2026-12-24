// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func outcomeOptions(t *testing.T, source, labels string) SessionOutcomeOptions {
	t.Helper()
	t.Setenv("SESSION_OUTCOME_TEST_SECRET", "synthetic-session-outcome-test-secret")
	return SessionOutcomeOptions{
		OutcomesPath: writeOutcomeCSV(t, labels), Period: "2026-09-02", Source: source,
		SecretEnv: "SESSION_OUTCOME_TEST_SECRET", Now: time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
	}
}

func writeOutcomeCSV(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "outcomes.csv")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func outcomeRow(id, session, start, cost, model string) map[string]string {
	row := sessionRow(id, session, "2026-09-02", cost)
	row["startTime"], row["endTime"], row["model"] = start, start, model
	return row
}

func outcomeMoney(t *testing.T, value *string, want string) {
	t.Helper()
	if value == nil || *value != want {
		t.Fatalf("money = %v, want %s", value, want)
	}
}

func TestSessionOutcomesSameCohortBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			opts := outcomeOptions(t, source, "session_id,outcome\naccepted,accepted\nrejected,rejected\nmissing-money,accepted\n")
			rows := []map[string]string{
				outcomeRow("1", "accepted", "2026-09-02T10:00:00Z", "0.1", "private-model"),
				outcomeRow("2", "accepted", "2026-09-02T11:00:00Z", "0.2", "private-model"),
				outcomeRow("3", "rejected", "2026-09-02T12:00:00Z", "0.9", "private-model"),
				outcomeRow("4", "unknown-outcome", "2026-09-02T13:00:00Z", "9", "private-model"),
				outcomeRow("5", "missing-money", "2026-09-02T14:00:00Z", "", "private-model"),
			}
			// Usage absence must not erase known money; identities do not split sessions.
			rows[0]["prompt_tokens"], rows[0]["completion_tokens"], rows[0]["total_tokens"] = "", "", ""
			rows[1]["api_key"] = "different-private-key"
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			window := report.Windows[0]
			metrics := window.Cohort
			if metrics.EligibleSessions != 2 || metrics.AcceptedSessions != 1 || metrics.RejectedSessions != 1 {
				t.Fatalf("cohort: %+v", metrics)
			}
			outcomeMoney(t, metrics.RecordedSpendUSD, "1.2")
			outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "0.9")
			outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "1.2")
			if metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != 50 {
				t.Fatal(metrics.AcceptancePercent)
			}
			if window.Coverage != (SessionOutcomeCoverage{
				Sessions: 4, ExcludedSessions: 2, MissingOutcomes: 1, MissingSpend: 1, NearExportEnd: 2,
			}) {
				t.Fatal(window.Coverage)
			}
			excluded := window.ExcludedOutcomes
			if excluded.AcceptedSessions != 1 || excluded.RejectedSessions != 0 ||
				excluded.MissingSpend != 1 || excluded.InvalidSpend != 0 {
				t.Fatal(excluded)
			}
			outcomeMoney(t, excluded.KnownSpendUSD, "0")
			floor := window.AllOutcomesFloor
			if floor == nil || floor.Population.AcceptedSessions != 2 || floor.Population.RejectedSessions != 1 ||
				floor.Population.MissingSpend != 1 || floor.Population.InvalidSpend != 0 {
				t.Fatal(floor)
			}
			outcomeMoney(t, floor.Population.KnownSpendUSD, "1.2")
			outcomeMoney(t, floor.CostPerAcceptedAtLeastUSD, "0.6")
			if report.ExportCompleteness != "unknown" || report.BoundaryWindowSeconds != 3600 {
				t.Fatal(report)
			}
		})
	}
}

func TestSessionOutcomesZeroAcceptanceAndRecordedZero(t *testing.T) {
	for _, outcome := range []string{"accepted", "rejected"} {
		t.Run(outcome, func(t *testing.T) {
			opts := outcomeOptions(t, "litellm", "session_id,outcome\nzero,"+outcome+"\n")
			report, err := ReviewSessionOutcomes(writeRows(t, []map[string]string{
				outcomeRow("1", "zero", "2026-09-02T12:00:00Z", "0", "model"),
			}), opts)
			if err != nil {
				t.Fatal(err)
			}
			metrics := report.Windows[0].Cohort
			outcomeMoney(t, metrics.RecordedSpendUSD, "0")
			outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "0")
			if report.Windows[0].Coverage != (SessionOutcomeCoverage{Sessions: 1, NearExportEnd: 1, ZeroSpendRows: 1}) {
				t.Fatal(report.Windows[0].Coverage)
			}
			if outcome == "accepted" {
				outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "0")
			}
			if outcome == "rejected" && (metrics.CostPerAcceptedSessionUSD != nil || *metrics.AcceptancePercent != 0) {
				t.Fatal(metrics)
			}
		})
	}
}

func TestSessionOutcomesMarginalExclusions(t *testing.T) {
	cases := []struct {
		name                                                                   string
		missingOutcome, missingSpend, invalidSpend, crossesPeriodEnd, possible bool
	}{
		{name: "missing-outcome", missingOutcome: true},
		{name: "missing-spend", missingSpend: true},
		{name: "invalid-spend", invalidSpend: true},
		{name: "crossing-without-later-context", crossesPeriodEnd: true},
		{name: "crossing-near-start", crossesPeriodEnd: true, possible: true},
		{name: "possible-cut", possible: true},
		{name: "overlapping", missingOutcome: true, missingSpend: true, invalidSpend: true, crossesPeriodEnd: true},
		{name: "possible-overlap", missingOutcome: true, missingSpend: true, possible: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			labels := "session_id,outcome\n"
			if !test.missingOutcome {
				labels += "one,accepted\n"
			}
			opts := outcomeOptions(t, "agentgateway", labels)
			rows := []map[string]string{outcomeRow("1", "one", "2026-09-02T12:00:00Z", "4", "model")}
			if test.possible {
				rows[0]["startTime"], rows[0]["endTime"] = "2026-09-02T00:30:00Z", "2026-09-02T00:30:01Z"
			}
			if test.missingSpend {
				rows = append(rows, outcomeRow("2", "one", "2026-09-02T12:01:00Z", "", "model"))
			}
			if test.invalidSpend {
				rows = append(rows, outcomeRow("3", "one", "2026-09-02T12:02:00Z", "bad-private-cost", "model"))
			}
			if test.crossesPeriodEnd {
				rows = append(rows, outcomeRow("4", "one", "2026-09-03T12:00:00Z", "2", "model"))
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			want := SessionOutcomeCoverage{Sessions: 1, NearExportEnd: 1}
			if test.missingOutcome || test.missingSpend || test.invalidSpend || test.possible {
				want.ExcludedSessions = 1
			}
			if test.missingOutcome {
				want.MissingOutcomes = 1
			}
			if test.missingSpend {
				want.MissingSpend = 1
			}
			if test.invalidSpend {
				want.InvalidSpend = 1
			}
			if test.crossesPeriodEnd {
				want.CrossesPeriodEnd = 1
			}
			if test.possible {
				want.PossiblyClipped = 1
			}
			assertOutcomeMarginalExclusion(t, report.Windows[0], want)
		})
	}
}

func assertOutcomeMarginalExclusion(t *testing.T, window SessionOutcomeWindow, want SessionOutcomeCoverage) {
	t.Helper()
	if window.Coverage != want {
		t.Fatalf("coverage %+v, want %+v", window.Coverage, want)
	}
	knownSpend := "4"
	if want.CrossesPeriodEnd != 0 {
		knownSpend = "6"
	}
	if want.ExcludedSessions == 0 {
		assertOutcomeAcceptedKnownCost(t, window.Cohort, knownSpend)
		if len(window.Models) != 1 || window.Models[0].Mixed || !reflect.DeepEqual(window.Models[0].Metrics, window.Cohort) {
			t.Fatal("eligible crossing lost whole-session model metrics", window.Models)
		}
	} else {
		assertOutcomeEmptyCohort(t, window.Cohort)
		if len(window.Models) != 0 {
			t.Fatal("excluded session entered model metrics")
		}
	}
	wantPopulation := SessionOutcomePopulation{}
	if want.MissingOutcomes == 0 && want.ExcludedSessions != 0 {
		wantPopulation.AcceptedSessions, wantPopulation.KnownSpendUSD = 1, &knownSpend
		wantPopulation.MissingSpend, wantPopulation.InvalidSpend = want.MissingSpend, want.InvalidSpend
	}
	if !reflect.DeepEqual(window.ExcludedOutcomes, wantPopulation) {
		t.Fatalf("excluded outcomes %+v, want %+v", window.ExcludedOutcomes, wantPopulation)
	}
	var wantFloor *SessionOutcomeCostFloor
	if want.MissingOutcomes == 0 && (want.MissingSpend != 0 || want.InvalidSpend != 0) {
		wantFloor = &SessionOutcomeCostFloor{Population: wantPopulation, CostPerAcceptedAtLeastUSD: &knownSpend}
	}
	if !reflect.DeepEqual(window.AllOutcomesFloor, wantFloor) {
		t.Fatalf("all-outcomes floor %+v, want %+v", window.AllOutcomesFloor, wantFloor)
	}
}

func assertOutcomeAcceptedKnownCost(t *testing.T, metrics SessionOutcomeMetrics, want string) {
	t.Helper()
	if metrics.EligibleSessions != 1 || metrics.AcceptedSessions != 1 || metrics.RejectedSessions != 0 ||
		metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != 100 {
		t.Fatal("known accepted session must remain in the eligible cohort", metrics)
	}
	outcomeMoney(t, metrics.RecordedSpendUSD, want)
	outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "0")
	outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, want)
}

func TestSessionOutcomesGlobalOwnershipBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			opts := outcomeOptions(t, source, "session_id,outcome\ncross,accepted\nnew,rejected\nprior,accepted\nabsent,rejected\n")
			opts.Period, opts.BeforePeriod, opts.AfterPeriod = "", "2026-09-02", "2026-09-03"
			rows := []map[string]string{
				outcomeRow("1", "cross", "2026-09-03T12:00:00Z", "4", "model"),
				outcomeRow("2", "new", "2026-09-03T12:00:00Z", "2", "model"),
				outcomeRow("3", "prior", "2026-09-01T12:00:00Z", "1", "model"),
				outcomeRow("4", "prior", "2026-09-02T12:00:00Z", "3", "model"),
				outcomeRow("5", "cross", "2026-09-02T12:00:00Z", "5", "model"),
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			if report.UnmatchedOutcomes != 1 {
				t.Fatal(report)
			}
			before, after := report.Windows[0], report.Windows[1]
			if before.Coverage.UnownedClipped != 1 || after.Coverage.UnownedClipped != 1 {
				t.Fatal("intersecting unowned sessions disappeared", before.Coverage, after.Coverage)
			}
			if before.Coverage != (SessionOutcomeCoverage{
				Sessions: 1, CrossesPeriodEnd: 1, UnownedClipped: 1, NearExportEnd: 1,
			}) {
				t.Fatal(before)
			}
			assertOutcomeAcceptedKnownCost(t, before.Cohort, "9")
			if len(before.Models) != 1 || before.Models[0].Mixed || !reflect.DeepEqual(before.Models[0].Metrics, before.Cohort) {
				t.Fatal("cross-period model cost must stay in its first-call period", before.Models)
			}
			if before.ExcludedOutcomes != (SessionOutcomePopulation{}) || before.AllOutcomesFloor != nil {
				t.Fatal("tail warning must not exclude a known outcome", before)
			}
			if after.Coverage != (SessionOutcomeCoverage{Sessions: 1, UnownedClipped: 1, NearExportEnd: 1}) {
				t.Fatal(after)
			}
			if after.Cohort.EligibleSessions != 1 || after.Cohort.AcceptedSessions != 0 || after.Cohort.RejectedSessions != 1 ||
				after.Cohort.AcceptancePercent == nil || *after.Cohort.AcceptancePercent != 0 || after.Cohort.CostPerAcceptedSessionUSD != nil {
				t.Fatal("cross-period acceptance migrated into the later cohort", after.Cohort)
			}
			outcomeMoney(t, after.Cohort.RecordedSpendUSD, "2")
			outcomeMoney(t, after.Cohort.NeverAcceptedSpendUSD, "2")
		})
	}
}

func TestSessionOutcomesKnownEndCutAndContextHeuristic(t *testing.T) {
	for _, context := range []bool{false, true} {
		t.Run(fmt.Sprint(context), func(t *testing.T) {
			opts := outcomeOptions(t, "litellm", "session_id,outcome\nnear,accepted\nend,rejected\n")
			rows := []map[string]string{
				outcomeRow("1", "near", "2026-09-02T00:30:00Z", "1", "model"),
				outcomeRow("2", "end", "2026-09-02T23:00:00Z", "2", "model"),
			}
			rows[1]["endTime"] = "2026-09-03T00:00:01Z"
			if context {
				rows = append(rows, outcomeRow("3", "", "2026-09-01T12:00:00Z", "0", "model"))
				rows = append(rows, outcomeRow("4", "", "2026-09-03T12:00:00Z", "0", "model"))
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			window := report.Windows[0]
			want := SessionOutcomeCoverage{Sessions: 2, CrossesPeriodEnd: 1}
			wantPopulation := SessionOutcomePopulation{}
			wantEligible, wantAccepted := uint64(1), uint64(0)
			wantSpend, wantPercent, wantUnattributed := "2", float64(0), uint64(0)
			if !context {
				want.ExcludedSessions, want.PossiblyClipped, want.NearExportEnd = 1, 1, 1
				knownSpend := "1"
				wantPopulation = SessionOutcomePopulation{AcceptedSessions: 1, KnownSpendUSD: &knownSpend}
				if window.Cohort.CostPerAcceptedSessionUSD != nil {
					t.Fatal("rejected-only cohort acquired a cost-per-accepted ratio", window.Cohort)
				}
			} else {
				wantEligible, wantAccepted, wantSpend, wantPercent, wantUnattributed = 2, 1, "3", 50, 2
				outcomeMoney(t, window.Cohort.CostPerAcceptedSessionUSD, "3")
			}
			metrics := window.Cohort
			if metrics.EligibleSessions != wantEligible || metrics.AcceptedSessions != wantAccepted || metrics.RejectedSessions != 1 ||
				metrics.AcceptancePercent == nil || *metrics.AcceptancePercent != wantPercent {
				t.Fatal(metrics)
			}
			outcomeMoney(t, metrics.RecordedSpendUSD, wantSpend)
			outcomeMoney(t, metrics.NeverAcceptedSpendUSD, "2")
			if len(window.Models) != 1 || !reflect.DeepEqual(window.Models[0].Metrics, metrics) || report.UnattributedRows != wantUnattributed {
				t.Fatal(report)
			}
			if window.Coverage != want {
				t.Fatalf("coverage %+v, want %+v", window.Coverage, want)
			}
			if !reflect.DeepEqual(window.ExcludedOutcomes, wantPopulation) || window.AllOutcomesFloor != nil {
				t.Fatal("complete known costs must be retained without a missing-cost floor", window)
			}
			if report.ExportCompleteness != "unknown" {
				t.Fatal(report.ExportCompleteness)
			}
		})
	}
}

func TestSessionOutcomesModelBucketsAndStableAliases(t *testing.T) {
	opts := outcomeOptions(t, "agentgateway", "session_id,outcome\na,accepted\nb,accepted\nc,rejected\nd,accepted\ne,rejected\n")
	opts.Period, opts.BeforePeriod, opts.AfterPeriod, opts.ShowHashes = "", "2026-09-02", "2026-09-03", true
	rows := []map[string]string{
		outcomeRow("1", "a", "2026-09-02T12:00:00Z", "1", "MODEL_CANARY_A"),
		outcomeRow("2", "b", "2026-09-03T12:00:00Z", "2", "MODEL_CANARY_A"),
		outcomeRow("3", "c", "2026-09-02T12:00:00Z", "3", "MODEL_CANARY_A"),
		outcomeRow("4", "c", "2026-09-02T13:00:00Z", "4", "MODEL_CANARY_B"),
		outcomeRow("5", "d", "2026-09-02T12:00:00Z", "5", ""),
		outcomeRow("6", "e", "2026-09-02T12:00:00Z", "6", "MODEL_CANARY_A"),
		outcomeRow("7", "e", "2026-09-02T13:00:00Z", "7", ""),
	}
	path := writeRows(t, rows)
	report, err := ReviewSessionOutcomes(path, opts)
	if err != nil {
		t.Fatal(err)
	}
	before, after := report.Windows[0], report.Windows[1]
	if len(before.Models) != 2 || len(after.Models) != 1 {
		t.Fatal(report)
	}
	if before.Models[0].Alias != after.Models[0].Alias || before.Models[0].Hash != after.Models[0].Hash {
		t.Fatal(report)
	}
	if len(before.Models[0].Hash) != 64 {
		t.Fatal(before.Models[0])
	}
	mixed := before.Models[1]
	if !mixed.Mixed || mixed.Alias != "mixed" || mixed.Hash != "" || mixed.Metrics.EligibleSessions != 3 {
		t.Fatal(mixed)
	}
	if before.Coverage.MissingModelSessions != 2 {
		t.Fatal(before.Coverage)
	}
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), "CANARY") {
		t.Fatalf("raw model in JSON: %s", encoded)
	}
	repeated, err := ReviewSessionOutcomes(path, opts)
	if err != nil || !reflect.DeepEqual(report, repeated) {
		t.Fatalf("unstable aliases: %v", err)
	}
}

func TestSessionOutcomesGatewayRetryCoverageNotMultiplier(t *testing.T) {
	for _, source := range []string{"agentgateway", "litellm"} {
		t.Run(source, func(t *testing.T) {
			opts := outcomeOptions(t, source, "session_id,outcome\none,accepted\n")
			rows := []map[string]string{}
			for index, counter := range []string{"2", "0", "", "1.5"} {
				row := outcomeRow(fmt.Sprint(index), "one", "2026-09-02T12:00:00Z", "0.1", "model")
				row["gateway_retry_count"], row["attempted_fallbacks"] = counter, "999"
				rows = append(rows, row)
			}
			report, err := ReviewSessionOutcomes(writeRows(t, rows), opts)
			if err != nil {
				t.Fatal(err)
			}
			metrics := report.Windows[0].Cohort
			outcomeMoney(t, metrics.CostPerAcceptedSessionUSD, "0.4")
			retries := metrics.Retries
			if source == "agentgateway" && (retries.KnownRows != 2 || retries.MissingRows != 1 ||
				retries.InvalidRows != 1 || retries.RecordedRetries == nil || *retries.RecordedRetries != 2) {
				t.Fatal(retries)
			}
			if source == "litellm" && (retries.KnownRows != 0 || retries.MissingRows != 4 || retries.RecordedRetries != nil) {
				t.Fatal(retries)
			}
		})
	}
}
