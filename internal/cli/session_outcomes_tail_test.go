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

func TestSessionOutcomeCLITailWarningPreservesHeadline(t *testing.T) {
	path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
	rows[7]["startTime"], rows[7]["endTime"] = "2026-09-04T00:10:00Z", "2026-09-04T00:10:00Z"
	rows = append(rows, sessionOutcomeCLIRow(8, sessionOutcomeCanaries[0], "2026-09-03T23:40:00Z", "2"))
	writeSessionOutcomeRows(t, path, rows)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, format := range []string{"text", "json"} {
			for _, hashes := range []bool{false, true} {
				var out, errout bytes.Buffer
				if code := Run(sessionOutcomeCLIArgs(source, path, outcomes, format, true, hashes), &out, &errout); code != 0 || errout.Len() != 0 {
					t.Fatal(code, errout.String())
				}
				assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
				if format == "text" {
					for _, text := range []string{
						"Sessions near the export's last row: 1", "the cost may be low; export more later rows",
						"Cost per accepted session: $5.00", "Cost per accepted session: $6.00",
					} {
						if !strings.Contains(out.String(), text) {
							t.Fatalf("missing %q", text)
						}
					}
				} else {
					assertSessionOutcomeCLITailJSON(t, out.Bytes())
				}
			}
		}
	}
}

func assertSessionOutcomeCLITailJSON(t *testing.T, data []byte) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	before, after := report.Windows[0], report.Windows[1]
	if before.Coverage.NearExportEnd != 1 || before.Coverage.CrossesPeriodEnd != 1 ||
		before.Cohort.AcceptedSessions != 1 || before.Cohort.EligibleSessions != 2 || after.Coverage.NearExportEnd != 0 {
		t.Fatal("warning excluded or migrated a session", report.Windows)
	}
	assertSessionOutcomeMoneyValue(t, before.Cohort.CostPerAcceptedSessionUSD, "5")
	assertSessionOutcomeMoneyValue(t, after.Cohort.CostPerAcceptedSessionUSD, "6")
}
