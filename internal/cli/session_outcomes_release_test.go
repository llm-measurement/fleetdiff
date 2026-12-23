// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func TestReleaseBinarySessionOutcomes(t *testing.T) {
	binary := os.Getenv("FLEETDIFF_RELEASE_BINARY")
	if binary == "" {
		t.Skip("set FLEETDIFF_RELEASE_BINARY to test a packaged executable")
	}
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, format := range []string{"text", "json"} {
			for _, hashes := range []bool{false, true} {
				t.Run(source+"/"+format+"/hashes="+strconv.FormatBool(hashes), func(t *testing.T) {
					checkPackagedSessionOutcomes(t, binary, source, format, hashes)
				})
			}
		}
	}
}

func checkPackagedSessionOutcomes(t *testing.T, binary, source, format string, hashes bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"investigate", "--" + source + "-spend", "../../examples/session-outcomes/spend.csv",
		"--session-outcomes", "../../examples/session-outcomes/outcomes.csv",
		"--before-period", "2026-10-07", "--after-period", "2026-10-08", "--format", format}
	if hashes {
		args = append(args, "--show-hashes")
	}
	output, err := exec.CommandContext(ctx, binary, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("packaged session-outcomes report failed: %v\n%s", err, output)
	}
	if strings.Contains(string(output), "example-") {
		t.Fatal("packaged report exposed a raw fixture identity")
	}
	if format == "json" {
		assertPackagedSessionOutcomeJSON(t, output, source, hashes)
		return
	}
	if strings.Contains(string(output), "Hash:") != hashes {
		t.Fatal("packaged report changed opt-in hash disclosure")
	}
	for _, want := range []string{"Cost per accepted session: $3.00", "Cost per accepted session: $6.00",
		"Acceptance rate: 50.00%", "Rejected (never accepted) spend: $1.00",
		"Rejected (never accepted) spend: $2.00", "Missing outcomes: 1", "1 unmatched outcomes"} {
		if !strings.Contains(string(output), want) {
			t.Fatalf("packaged report lacks %q", want)
		}
	}
}

func assertPackagedSessionOutcomeJSON(t *testing.T, data []byte, source string, hashes bool) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Source != source || len(report.Windows) != 2 || report.UnmatchedOutcomes != 1 {
		t.Fatal("packaged source, periods or outcome coverage changed")
	}
	for i, window := range report.Windows {
		if len(window.Models) != 1 || (window.Models[0].Hash != "") != hashes {
			t.Fatal("packaged report changed opt-in model hash disclosure")
		}
		cohort := window.Cohort
		if cohort.AcceptedSessions != 1 || cohort.EligibleSessions != 2 || cohort.AcceptancePercent == nil ||
			*cohort.AcceptancePercent != 50 || cohort.CostPerAcceptedSessionUSD == nil ||
			*cohort.CostPerAcceptedSessionUSD != []string{"3", "6"}[i] ||
			cohort.NeverAcceptedSpendUSD == nil || *cohort.NeverAcceptedSpendUSD != []string{"1", "2"}[i] ||
			window.Coverage.MissingOutcomes != 1 {
			t.Fatal("packaged example changed its eligible-cohort arithmetic")
		}
		if source == "agentgateway" {
			if cohort.Retries.RecordedRetries == nil || *cohort.Retries.RecordedRetries != []uint64{2, 1}[i] {
				t.Fatal("packaged example lost gateway retry evidence")
			}
		} else if cohort.Retries.RecordedRetries != nil {
			t.Fatal("packaged example inferred LiteLLM retry evidence")
		}
	}
}
