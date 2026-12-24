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

func TestSessionOutcomeCLISharedIdentityDoesNotMigrate(t *testing.T) {
	path, outcomes, rows, _ := sessionOutcomeCLIFixture(t)
	rows = append(rows,
		sessionOutcomeCLIRow(8, sessionOutcomeCanaries[0], "2026-09-03T19:00:00Z", "100"),
		sessionOutcomeCLIRow(9, "private-context-before", "2026-09-02T18:00:00Z", "100"),
		sessionOutcomeCLIRow(10, "private-context-before", "2026-09-03T18:00:00Z", "100"),
	)
	writeSessionOutcomeRows(t, path, rows)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, format := range []string{"text", "json"} {
			var out, errout bytes.Buffer
			args := sessionOutcomeCLIArgs(source, path, outcomes, format, true, true)
			if code := Run(args, &out, &errout); code != 0 || errout.Len() != 0 {
				t.Fatal(code, errout.String())
			}
			assertSessionOutcomeCLIPrivacy(t, out.String()+errout.String(), path, outcomes)
			if format == "json" {
				assertSessionOutcomeSharedIdentityJSON(t, out.Bytes())
			} else {
				assertSessionOutcomeSharedIdentityText(t, out.String())
			}
		}
	}
}

func assertSessionOutcomeSharedIdentityJSON(t *testing.T, data []byte) {
	t.Helper()
	var report spend.SessionOutcomeReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Windows) != 2 {
		t.Fatal("two windows required")
	}
	for index, want := range []spend.SessionOutcomeCoverage{
		{Sessions: 3, ExcludedSessions: 2, MissingOutcomes: 1, Clipped: 1, UnownedClipped: 1},
		{Sessions: 3, ExcludedSessions: 1, MissingOutcomes: 1, UnownedClipped: 2},
	} {
		window := report.Windows[index]
		if window.Coverage != want {
			t.Fatalf("shared identity migrated or vanished from coverage: %+v", window.Coverage)
		}
		metrics := window.Cohort
		if metrics.EligibleSessions != uint64(index+1) || metrics.AcceptedSessions != uint64(index) {
			t.Fatal("cross-period spend or acceptance entered a later cohort")
		}
		assertSessionOutcomeMoneyValue(t, metrics.RecordedSpendUSD, []string{"1", "6"}[index])
		assertSessionOutcomeMoneyValue(t, metrics.NeverAcceptedSpendUSD, []string{"1", "2"}[index])
		if index == 0 && metrics.CostPerAcceptedSessionUSD != nil {
			t.Fatal("clipped acceptance must not produce a ratio")
		}
		if index == 1 {
			assertSessionOutcomeMoneyValue(t, metrics.CostPerAcceptedSessionUSD, "6")
		}
	}
}

func assertSessionOutcomeMoneyValue(t *testing.T, amount *string, want string) {
	t.Helper()
	if amount == nil || *amount != want {
		t.Fatalf("unexpected recorded money; want %s", want)
	}
}

func assertSessionOutcomeSharedIdentityText(t *testing.T, text string) {
	t.Helper()
	before, after, ok := strings.Cut(text, "\nAfter:")
	if !ok {
		t.Fatal("missing after window")
	}
	for _, test := range []struct {
		text string
		want []string
	}{
		{before, []string{"no accepted sessions", "Acceptance rate: 0.00% (0 accepted of 1 eligible sessions)",
			"Owned sessions: 3; excluded sessions: 2", "Unowned clipped sessions: 1", "Clipped sessions: 1"}},
		{after, []string{"Cost per accepted session: $6.00.", "Acceptance rate: 50.00% (1 accepted of 2 eligible sessions)",
			"Owned sessions: 3; excluded sessions: 1", "Unowned clipped sessions: 2", "Clipped sessions: 0"}},
	} {
		for _, want := range test.want {
			if !strings.Contains(test.text, want) {
				t.Fatalf("ownership text lost its separation: %q", want)
			}
		}
	}
}
