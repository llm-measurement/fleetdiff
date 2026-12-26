// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"encoding/json"
	"testing"
)

func TestSessionOutcomesUnlabeledSpendOwnershipBothSources(t *testing.T) {
	for _, source := range []string{"litellm", "agentgateway"} {
		t.Run(source, func(t *testing.T) {
			for _, test := range []struct {
				name             string
				rows             []map[string]string
				known            any
				sessions         uint64
				missing, invalid uint64
			}{
				{
					name: "owned-whole-sessions-and-overlapping-gaps",
					rows: []map[string]string{
						outcomeRow("u1", "unlabeled-a", "2026-09-02T12:00:00Z", "0.1", "model"),
						outcomeRow("u2", "unlabeled-a", "2026-09-02T12:01:00Z", "0.2", "model"),
						outcomeRow("u3", "unlabeled-a", "2026-09-02T12:02:00Z", "", "model"),
						outcomeRow("u4", "unlabeled-a", "2026-09-02T12:03:00Z", "", "model"),
						outcomeRow("u5", "unlabeled-a", "2026-09-02T12:04:00Z", "invalid", "model"),
						outcomeRow("u6", "unlabeled-a", "2026-09-02T12:05:00Z", "invalid", "model"),
						outcomeRow("u7", "unlabeled-b", "2026-09-02T13:00:00Z", "4", "model"),
						outcomeRow("u8", "unlabeled-b", "2026-09-02T13:01:00Z", "", "model"),
						outcomeRow("u9", "unlabeled-b", "2026-09-02T13:02:00Z", "invalid", "model"),
						outcomeRow("u10", "unlabeled-crossing", "2026-09-03T12:00:00Z", "1", "model"),
						outcomeRow("u11", "unlabeled-crossing", "2026-09-02T14:00:00Z", "0.5", "model"),
					},
					known: "5.8", sessions: 3, missing: 2, invalid: 2,
				},
				{
					name: "all-unknown-costs-retain-zero-known-subtotal",
					rows: []map[string]string{
						outcomeRow("u1", "unlabeled-a", "2026-09-02T12:00:00Z", "", "model"),
						outcomeRow("u2", "unlabeled-a", "2026-09-02T12:01:00Z", "", "model"),
						outcomeRow("u3", "unlabeled-b", "2026-09-02T13:00:00Z", "invalid", "model"),
						outcomeRow("u4", "unlabeled-b", "2026-09-02T13:01:00Z", "invalid", "model"),
						outcomeRow("u5", "unlabeled-c", "2026-09-02T14:00:00Z", "", "model"),
						outcomeRow("u6", "unlabeled-c", "2026-09-02T14:01:00Z", "invalid", "model"),
					},
					known: "0", sessions: 3, missing: 2, invalid: 2,
				},
				{name: "no-owned-unlabeled-sessions"},
			} {
				t.Run(test.name, func(t *testing.T) {
					opts := outcomeOptions(t, source, "session_id,outcome\naccepted,accepted\nrejected,rejected\nlabeled-gap,accepted\n")
					rows := []map[string]string{
						outcomeRow("context-before", "", "2026-09-01T00:00:00Z", "1000", "model"),
						outcomeRow("accepted", "accepted", "2026-09-02T10:00:00Z", "1", "model"),
						outcomeRow("rejected", "rejected", "2026-09-02T10:01:00Z", "2", "model"),
						outcomeRow("labeled-known", "labeled-gap", "2026-09-02T10:02:00Z", "3", "model"),
						outcomeRow("labeled-missing", "labeled-gap", "2026-09-02T10:03:00Z", "", "model"),
						outcomeRow("prior-first", "unowned", "2026-09-01T12:00:00Z", "100", "model"),
						outcomeRow("prior-inside", "unowned", "2026-09-02T11:00:00Z", "200", "model"),
						outcomeRow("prior-missing", "unowned", "2026-09-02T11:01:00Z", "", "model"),
						outcomeRow("prior-invalid", "unowned", "2026-09-02T11:02:00Z", "invalid", "model"),
						outcomeRow("later", "later-unlabeled", "2026-09-03T16:00:00Z", "400", "model"),
						outcomeRow("unattributed", "", "2026-09-02T16:00:00Z", "1000", "model"),
						outcomeRow("context-after", "", "2026-09-05T00:00:00Z", "1000", "model"),
					}
					report, err := ReviewSessionOutcomes(writeRows(t, append(rows, test.rows...)), opts)
					if err != nil {
						t.Fatal(err)
					}
					if len(report.Windows) != 1 {
						t.Fatal("expected one selected window")
					}
					window := report.Windows[0]
					if window.Coverage.MissingOutcomes != test.sessions || window.Coverage.UnownedClipped != 1 {
						t.Fatal("missing-outcome coverage must count only owned sessions")
					}
					// Decode the wire shape so absent additive fields fail without requiring new Go fields.
					data, err := json.Marshal(window)
					if err != nil {
						t.Fatal(err)
					}
					var decoded map[string]any
					if err := json.Unmarshal(data, &decoded); err != nil {
						t.Fatal(err)
					}
					for field, want := range map[string]any{
						"unlabeled_known_spend_usd":        test.known,
						"unlabeled_missing_spend_sessions": float64(test.missing),
						"unlabeled_invalid_spend_sessions": float64(test.invalid),
					} {
						if got, present := decoded[field]; !present || got != want {
							t.Errorf("%s = %v (present %v), want %v", field, got, present, want)
						}
					}
					if window.Cohort.EligibleSessions != 2 || window.Cohort.AcceptedSessions != 1 || window.Cohort.RejectedSessions != 1 {
						t.Fatal("unlabeled sessions entered the headline cohort")
					}
					outcomeMoney(t, window.Cohort.RecordedSpendUSD, "3")
					outcomeMoney(t, window.Cohort.CostPerAcceptedSessionUSD, "3")
					floor := window.AllOutcomesFloor
					if floor == nil || floor.Population.AcceptedSessions != 2 || floor.Population.RejectedSessions != 1 ||
						floor.Population.MissingSpend != 1 || floor.Population.InvalidSpend != 0 {
						t.Fatal("unlabeled sessions changed the labeled floor population")
					}
					outcomeMoney(t, floor.Population.KnownSpendUSD, "6")
					outcomeMoney(t, floor.CostPerAcceptedAtLeastUSD, "3")
				})
			}
		})
	}
}
