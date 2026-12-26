// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func runSessionOutcomes(args []string, out, errout io.Writer) int {
	fail := func(code int, message string) int { fmt.Fprintln(errout, message); return code }
	config, err := parseSessionOutcomeFlags(args, time.Now().UTC())
	if errors.Is(err, flag.ErrHelp) {
		if written, err := io.WriteString(out, sessionOutcomesHelp); err != nil || written != len(sessionOutcomesHelp) {
			return fail(1, "cannot write session outcomes help")
		}
		return 0
	}
	if err != nil {
		return fail(2, err.Error())
	}
	report, err := spend.ReviewSessionOutcomes(config.path, config.options)
	if err != nil {
		return fail(1, err.Error())
	}
	var buffer bytes.Buffer
	if config.format == "json" {
		encoder := json.NewEncoder(&buffer)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(report); err != nil {
			return fail(1, "cannot encode session outcomes report")
		}
	} else {
		renderSessionOutcomes(&buffer, report)
	}
	if _, err := io.Copy(out, &buffer); err != nil {
		return fail(1, "cannot write session outcomes report")
	}
	return 0
}

func renderSessionOutcomes(out io.Writer, report spend.SessionOutcomeReport) {
	fmt.Fprintln(out, "Cost per accepted session")
	fmt.Fprintf(out, "Source: %s; session ID alone within this export. Export completeness: %s.\n",
		report.Source, report.ExportCompleteness)
	cohortMoney := sessionOutcomeCohortMoney(report.Windows)
	modelMoney := sessionOutcomeModelMoney(report.Windows)
	for i, window := range report.Windows {
		label := "Period"
		if len(report.Windows) == 2 {
			label = []string{"Before", "After"}[i]
		}
		fmt.Fprintf(out, "\n%s: %s to %s (end exclusive).\n", label,
			window.Period.Start.Format(time.RFC3339Nano), window.Period.End.Format(time.RFC3339Nano))
		renderSessionOutcomeMetricsWithFloor(out, window.Cohort, cohortMoney[i], window.AllOutcomesFloor)
		renderSessionOutcomeCoverage(out, window.Coverage)
		renderSessionOutcomePopulation(out, window)
		fmt.Fprintln(out, "By uniform recorded model")
		for _, model := range window.Models {
			name := model.Alias
			if model.Mixed {
				name = "mixed (including unknown model evidence)"
			}
			fmt.Fprintln(out, name)
			if model.Hash != "" {
				fmt.Fprintf(out, "  Hash: %s.\n", model.Hash)
			}
			renderSessionOutcomeMetrics(out, model.Metrics, modelMoney[model.Alias][i])
		}
	}
	fmt.Fprintf(out, "\nInput coverage: %s rows; %s unique outcomes; "+
		"%s unmatched outcomes across all context; %s rows without session IDs.\n",
		spendNumber(report.Rows), spendNumber(report.Outcomes),
		spendNumber(report.UnmatchedOutcomes), spendNumber(report.UnattributedRows))
	fmt.Fprintf(out, "Possible file-edge clipping uses a %g-second warning window, "+
		"not a session timeout or proof of complete history.\n", report.BoundaryWindowSeconds)
	fmt.Fprintln(out, "Period ownership follows the first observed call. "+
		"Missing outcomes, spend and retries are not inferred. Recorded spend is not an invoice.")
	if report.Source == "agentgateway" {
		fmt.Fprintln(out, "agentgateway cost is a gateway-recorded floating-point value. "+
			"One stored row is one gateway request, not one provider send.")
	}
	fmt.Fprintln(out, "Models are recorded labels, not independent provider confirmation. "+
		"Outcomes are the team's labels; differences do not establish cause.")
}

func renderSessionOutcomeMetrics(out io.Writer, metrics spend.SessionOutcomeMetrics, money sessionOutcomeMoneyText) {
	renderSessionOutcomeMetricsWithFloor(out, metrics, money, nil)
}

func renderSessionOutcomeMetricsWithFloor(out io.Writer, metrics spend.SessionOutcomeMetrics, money sessionOutcomeMoneyText, floor *spend.SessionOutcomeCostFloor) {
	if metrics.CostPerAcceptedSessionUSD == nil {
		fmt.Fprintln(out, "  Cost per accepted session: unavailable; no accepted sessions in the eligible cohort.")
	} else {
		fmt.Fprintf(out, "  Cost per accepted session: %s.\n", money.costPerAccepted)
	}
	renderSessionOutcomeFloor(out, floor)
	if metrics.AcceptancePercent == nil {
		fmt.Fprintln(out, "  Acceptance rate: unavailable; no eligible sessions.")
	} else {
		fmt.Fprintf(out, "  Acceptance rate: %s (%s accepted of %s eligible sessions).\n",
			sessionOutcomePercent(*metrics.AcceptancePercent),
			spendNumber(metrics.AcceptedSessions), spendNumber(metrics.EligibleSessions))
	}
	fmt.Fprintf(out, "  Eligible cohort: %s accepted; %s rejected.\n",
		spendNumber(metrics.AcceptedSessions), spendNumber(metrics.RejectedSessions))
	if metrics.RecordedSpendUSD == nil {
		fmt.Fprintln(out, "  Recorded spend on the same eligible cohort: unavailable.")
	} else {
		fmt.Fprintf(out, "  Recorded spend on the same eligible cohort (accepted and rejected): %s.\n",
			money.recordedSpend)
	}
	if metrics.NeverAcceptedSpendUSD == nil {
		fmt.Fprintln(out, "  Rejected (never accepted) spend: unavailable.")
	} else {
		fmt.Fprintf(out, "  Rejected (never accepted) spend: %s.\n", money.neverAccepted)
	}
	retries := metrics.Retries
	if retries.RecordedRetries == nil {
		fmt.Fprint(out, "  Recorded gateway retries (known rows only): unavailable")
	} else {
		fmt.Fprintf(out, "  Recorded gateway retries (known rows only): %s", spendNumber(*retries.RecordedRetries))
	}
	fmt.Fprintf(out, "; %s known rows; %s missing rows; %s invalid rows "+
		"(eligible cohort only; never a cost multiplier).\n",
		spendNumber(retries.KnownRows), spendNumber(retries.MissingRows), spendNumber(retries.InvalidRows))
}

func sessionOutcomePercent(value float64) string {
	text := fmt.Sprintf("%.2f%%", value)
	if value > 0 && text == "0.00%" {
		return spendPercent(value)
	}
	if value < 100 && text == "100.00%" {
		return ">99.99%"
	}
	return text
}

func renderSessionOutcomeCoverage(out io.Writer, coverage spend.SessionOutcomeCoverage) {
	fmt.Fprintln(out, "Coverage and exclusions")
	fmt.Fprintf(out, "  Owned sessions: %s; excluded sessions: %s (each excluded once).\n",
		spendNumber(coverage.Sessions), spendNumber(coverage.ExcludedSessions))
	fmt.Fprintf(out, "  Unowned clipped sessions: %s "+
		"(owned outside this period; outside owned counts and headline cohort).\n", spendNumber(coverage.UnownedClipped))
	fmt.Fprintf(out, "  Sessions near the export's last row: %s "+
		"(not excluded for this warning; the cost may be low; export more later rows).\n", spendNumber(coverage.NearExportEnd))
	for _, row := range []struct {
		label string
		n     uint64
	}{
		{"Missing outcomes", coverage.MissingOutcomes}, {"Missing recorded spend", coverage.MissingSpend},
		{"Invalid recorded spend", coverage.InvalidSpend}, {"Cross-period sessions (not excluded for crossing alone)", coverage.CrossesPeriodEnd},
		{"Possibly clipped sessions", coverage.PossiblyClipped},
		{"Sessions with missing model evidence", coverage.MissingModelSessions},
		{"Zero recorded spend rows, origin unknown", coverage.ZeroSpendRows},
	} {
		fmt.Fprintf(out, "  %s: %s.\n", row.label, spendNumber(row.n))
	}
	fmt.Fprintln(out, "  Exclusion counts can overlap; missing model evidence alone does not exclude a session.")
	fmt.Fprintln(out, "  Possible-clipping exclusions concern the export's start; tail warnings do not exclude.")
}
