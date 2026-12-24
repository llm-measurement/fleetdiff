// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func TestSessionOutcomeCLITinyMoneyComparisonBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
		rows[1]["spend"], rows[2]["spend"] = "0.001", "0.002"
		rows[4]["spend"], rows[5]["spend"] = "0.004", "0.005"
		writeSessionOutcomeRows(t, path, rows)
		var out, errout bytes.Buffer
		if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, "text", true, false), &out, &errout); code != 0 {
			t.Fatal(code, errout.String())
		}
		for _, want := range []string{
			"Cost per accepted session: $0.003.", "Cost per accepted session: $0.009.",
			"same eligible cohort (accepted and rejected): $0.003.",
			"same eligible cohort (accepted and rejected): $0.009.",
			"Rejected (never accepted) spend: $0.002.", "Rejected (never accepted) spend: $0.005.",
		} {
			if strings.Count(out.String(), want) != 2 {
				t.Fatalf("cohort and uniform-model comparison must both retain tiny differences: %q", want)
			}
		}
	}
}

func TestSessionOutcomeCLIUniformModelTinyCostsRemainDistinct(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		path, outcomes, rows, labels := sessionOutcomeCLIFixture(t)
		rows[1]["spend"], rows[2]["spend"] = "0.001", "0.009"
		rows[2]["model"] = "private-model-other"
		labels[2][1] = "accepted"
		writeSessionOutcomeRows(t, path, rows)
		writeSessionOutcomeLabels(t, outcomes, labels)
		var out, errout bytes.Buffer
		if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, "text", false, false), &out, &errout); code != 0 {
			t.Fatal(code, errout.String())
		}
		for _, want := range []string{
			"Cost per accepted session: $0.001.", "Cost per accepted session: $0.009.",
			"same eligible cohort (accepted and rejected): $0.001.",
			"same eligible cohort (accepted and rejected): $0.009.",
		} {
			if !strings.Contains(out.String(), want) {
				t.Fatalf("different recorded-model costs must stay distinguishable: %q", want)
			}
		}
		assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
	}
}

func TestSessionOutcomeComparedMoneyPreservesNil(t *testing.T) {
	small, larger := "0.001", "0.009"
	metrics := []spend.SessionOutcomeMetrics{
		{}, {RecordedSpendUSD: &small, CostPerAcceptedSessionUSD: &small},
		{RecordedSpendUSD: &larger, CostPerAcceptedSessionUSD: &larger},
	}
	formatted := sessionOutcomeComparedMoney(metrics)
	if formatted[0] != (sessionOutcomeMoneyText{}) {
		t.Fatal("nil amounts were converted into money")
	}
	if formatted[1].recordedSpend != "$0.001" || formatted[2].recordedSpend != "$0.009" {
		t.Fatal("non-nil values were not compared together")
	}
	var out bytes.Buffer
	renderSessionOutcomeMetrics(&out, metrics[0], formatted[0])
	if strings.Contains(out.String(), "$0") || strings.Contains(out.String(), "unknown") {
		t.Fatal("nil money must remain explicitly unavailable")
	}
}

func TestSessionOutcomeAcceptanceBoundaryText(t *testing.T) {
	for _, test := range []struct {
		value    float64
		accepted uint64
		want     string
	}{
		{0, 0, "0.00%"}, {100, 250_000, "100.00%"},
		{0.0004, 1, "<0.01%"}, {99.9996, 249_999, ">99.99%"}, {50, 125_000, "50.00%"},
	} {
		metrics := spend.SessionOutcomeMetrics{
			EligibleSessions: 250_000, AcceptedSessions: test.accepted, AcceptancePercent: &test.value,
		}
		var out bytes.Buffer
		renderSessionOutcomeMetrics(&out, metrics, sessionOutcomeMoneyText{})
		if !strings.Contains(out.String(), "Acceptance rate: "+test.want+" (") {
			t.Fatalf("acceptance display crossed a true boundary: %s", out.String())
		}
	}
}
