// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/exportdata"
)

func TestSessionOutcomeFlagSelection(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, source := range []string{"litellm", "agentgateway"} {
		for _, pair := range []bool{false, true} {
			args := []string{"investigate", "--session-outcomes=outcomes.csv", "--" + source + "-spend", "spend.csv",
				"--format=json", "--hash-secret-env=SESSION_TEST_SECRET", "--show-hashes", "--session-counter-window=5m"}
			if pair {
				args = append(args, "--before-period=2026-09-02", "--after-period=2026-09-03")
			} else {
				args = append(args, "--period=2026-09-02")
			}
			c, err := parseSessionOutcomeFlags(args, now)
			if err != nil {
				t.Fatal(err)
			}
			o := c.options
			if c.path != "spend.csv" || c.format != "json" || o.Source != source || o.OutcomesPath != "outcomes.csv" {
				t.Fatal("source or output selection lost")
			}
			if o.SecretEnv != "SESSION_TEST_SECRET" || !o.ShowHashes || o.BoundaryWindow != 5*time.Minute || !o.Now.Equal(now) {
				t.Fatal("explicit options lost")
			}
			if pair != (o.BeforePeriod != "" && o.AfterPeriod != "") || pair == (o.Period != "") {
				t.Fatal("period form changed")
			}
		}
	}
	c, err := parseSessionOutcomeFlags([]string{"investigate", "--session-outcomes", "outcomes.csv",
		"--litellm-spend", "spend.csv", "--period", "2026-12-22T12:00:00Z/2026-12-23T12:00:00Z"}, now)
	if err != nil || c.format != "text" || c.options.BoundaryWindow != time.Hour || c.options.ShowHashes {
		t.Fatal("completed-at-now or defaults changed", err)
	}
}

func TestSessionOutcomeInvalidFlagsRefuseBeforeExport(t *testing.T) {
	base := []string{"investigate", "--session-outcomes", "private-outcomes.csv", "--litellm-spend", "private-spend.csv"}
	cases := [][]string{
		nil, {"--before-period=2026-09-02"}, {"--after-period=2026-09-03"},
		{"--period="}, {"--period=private-invalid-period"}, {"--period=2199-01-01"},
		{"--period=2026-09-02", "--before-period=2026-09-01", "--after-period=2026-09-03"},
		{"--before-period=2026-09-02", "--after-period=2026-09-02"},
		{"--before-period=2026-09-03", "--after-period=2026-09-02"},
		{"--before-period=2026-09-02", "--after-period=2026-09-03T00:00:00Z/2026-09-05T00:00:00Z"},
		{"--before-period=2026-09-02", "--after-period=2199-01-01"},
		{"--period=2026-09-02", "--format=private-format"},
		{"--period=2026-09-02", "--format="},
		{"--period=2026-09-02", "--session-counter-window=0s"},
		{"--period=2026-09-02", "--session-counter-window=1ms"},
		{"--period=2026-09-02", "--session-counter-window=8761h"},
		{"--period=2026-09-02", "--session-counter-window=private-window"},
		{"--period=2026-09-02", "--show-hashes=private-boolean"},
		{"--period=2026-09-02", "--hash-secret-env="},
		{"--period=2026-09-02", "--hash-secret-env"},
		{"--period=2026-09-02", "--hash-secret-env", "--show-hashes"},
		{"--period=2026-09-02", "--format", "--show-hashes"},
		{"--period=2026-09-02", "--session-counter-window"},
		{"--period=2026-09-02", "--session-outcomes=private-other.csv"},
		{"--period=2026-09-02", "--litellm-spend=private-other.csv"},
		{"--period=2026-09-02", "--period=2026-09-03"},
		{"--period=2026-09-02", "--agentgateway-spend=private-other.csv"},
		{"--period=2026-09-02", "private-positional"},
		{"--period=2026-09-02", "--", "--litellm-db"},
	}
	for _, option := range []string{
		"--litellm-db", "--litellm-db=false", "--agentgateway-db", "--agentgateway-db=false",
		"--agentgateway-sqlite=private.sqlite", "--database-url-file=private-url", "--database-url=private-url",
		"--keep-export=private-export", "--daily", "--routing-details", "--usage-details=false", "--request-tags",
		"--before=private-before", "--after=private-after", "--expected", "--before-window", "--after-window",
		"--group-by=session", "--top=20", "--allow-partial", "--flag-share=0.25", "--langfuse-export=private-dir",
		"--litellm-daily-spend=private-daily", "--provider-daily-counts=private-daily", "--provider-model-map=private-map",
		"--provider-counts-contract=private-contract", "--agent-source=agent_id", "--agent-tag-prefix=private-tag",
		"--rank-by=recorded-spend-change", "--routing-audit", "--routing-by=route", "--show-labels",
		"--acknowledge-sensitive-labels", "--scope-route=private-route", "--scope-agent=private-agent",
		"--session-budget-usd=1", "--cache-pauses", "--cache-ttl=5m", "--unknown=private-value",
	} {
		cases = append(cases, []string{"--period=2026-09-02", option})
	}
	for _, source := range []string{"litellm", "agentgateway"} {
		prefix := append([]string{}, base...)
		prefix[3] = "--" + source + "-spend"
		for _, extra := range cases {
			assertSessionOutcomeOptionsRefused(t, append(append([]string{}, prefix...), extra...))
		}
	}
	for _, args := range [][]string{
		{"investigate", "--session-outcomes=private.csv", "--period=2026-09-02"},
		{"investigate", "--session-outcomes=", "--litellm-spend=private.csv", "--period=2026-09-02"},
		{"investigate", "--session-outcomes=private.csv", "--litellm-spend=", "--period=2026-09-02"},
		{"compare", "--session-outcomes=private.csv", "--litellm-spend=private.csv", "--period=2026-09-02"},
		{"export", "agentgateway", "--session-outcomes=private.csv", "--agentgateway-sqlite=private.sqlite"},
		{"what-if", "--session-outcomes=private.csv", "--litellm-db"},
	} {
		assertSessionOutcomeOptionsRefused(t, args)
	}
}

func assertSessionOutcomeOptionsRefused(t *testing.T, args []string) {
	t.Helper()
	calls := 0
	code, out, errout := databaseRun(args, func(context.Context, exportdata.Options) (exportdata.Result, error) {
		calls++
		return exportdata.Result{}, errors.New("private-exporter-must-not-run")
	})
	if code != 2 || calls != 0 || out != "" || errout == "" || strings.Contains(errout, "private-") {
		t.Fatalf("options not refused before export: exit=%d calls=%d stdout=%q stderr=%q", code, calls, out, errout)
	}
}

func TestSessionOutcomeEarlyDetectionAndHelp(t *testing.T) {
	for _, option := range []string{"--session-outcomes", "--session-outcomes=x.csv", "-session-outcomes=x.csv"} {
		if !sessionOutcomesCommand([]string{"investigate", "--agentgateway-db", option}) {
			t.Fatal("outcome flag not detected before gateway dispatch")
		}
	}
	for _, args := range [][]string{
		nil, {"--help"}, {"investigate", "--litellm-spend=x.csv"}, {"investigate", "--session-outcomes-extra=x"},
		{"inspect", "--", "--session-outcomes"}, {"compare", "--session-outcomes=x.csv"},
		{"investigate", "--", "--session-outcomes=x.csv"},
		{"investigate", "positional", "--session-outcomes=x.csv"},
		{"investigate", "--litellm-spend", "--session-outcomes"},
		{"investigate", "--agentgateway-spend", "--session-outcomes"},
		{"investigate", "--format", "--session-outcomes", "--period=2026-09-02"},
	} {
		if sessionOutcomesCommand(args) {
			t.Fatal("default command was captured")
		}
	}
	_, err := parseSessionOutcomeFlags([]string{"investigate", "--session-outcomes=x.csv", "--help"}, time.Now())
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatal("dedicated help not selected")
	}
	args := []string{"investigate", "--session-outcomes=x.csv", "--agentgateway-spend=x.csv", "--help"}
	code, out, errout := databaseRun(args, nil)
	if code != 0 || errout != "" || !strings.Contains(out, "Export completeness remains unknown") {
		t.Fatal("outcomes help was replaced by gateway translation", code, out, errout)
	}
	if strings.Contains(out, "request_logs through") {
		t.Fatal("outcomes help was replaced by gateway translation", code, out, errout)
	}
}

func TestSessionOutcomeDispatchPreservesLiteralInspectFilename(t *testing.T) {
	data, err := os.ReadFile("../../testdata/inspect-contract/v1/litellm-normal-no-usage-stock.json")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "--session-outcomes"), data, 0600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	var out, errout bytes.Buffer
	args := []string{"inspect", "--input-format=json", "--format=json", "--", "--session-outcomes"}
	if code := Run(args, &out, &errout); code != 0 || errout.Len() != 0 {
		t.Fatal("literal capture filename was intercepted by outcomes dispatch", code, errout.String())
	}
	if !strings.Contains(out.String(), `"schema": "fleetdiff-inspect/v1"`) {
		t.Fatal("literal capture did not reach the existing inspect path")
	}
}
