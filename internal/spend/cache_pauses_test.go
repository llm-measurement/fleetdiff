// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func pauseOptions(t *testing.T) SessionOptions {
	t.Helper()
	o := sessionOptions()
	o.SecretEnv = options(t).SecretEnv
	o.CachePauses = true
	return o
}

func pauseFixture(id, session, start string, write int) map[string]string {
	r := sessionRow(id, session, "2026-09-02", "0.1")
	r["startTime"], r["endTime"] = start, ""
	r["model"], r["custom_llm_provider"] = "claude-sonnet-5-5", "anthropic"
	r["prompt_tokens"], r["completion_tokens"], r["total_tokens"] = "1000", "20", "1020"
	r["cache_write_input_tokens"], r["cache_read_input_tokens"] = fmt.Sprint(write), "100"
	return r
}

func pauseReviewRows(t *testing.T, rows []map[string]string, opts SessionOptions) SessionReport {
	t.Helper()
	r, err := ReviewSessions(writeRows(t, rows), opts)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCachePausesStrictTTLAndGapClasses(t *testing.T) {
	for _, ttl := range []string{"5m", "1h"} {
		t.Run(ttl, func(t *testing.T) {
			o := pauseOptions(t)
			o.CacheTTL = ttl
			d, _ := time.ParseDuration(ttl)
			base := time.Date(2026, 9, 2, 0, 0, 0, 0, time.UTC)
			gaps := []time.Duration{0, d, d + time.Nanosecond, 2 * d, 2*d + time.Nanosecond, 6 * d, 6*d + time.Nanosecond, 12 * d, 12*d + time.Nanosecond}
			var rows []map[string]string
			for i, gap := range gaps {
				s := fmt.Sprint(i)
				rows = append(rows, pauseFixture("a"+s, s, base.Format(time.RFC3339Nano), 10))
				rows = append(rows, pauseFixture("b"+s, s, base.Add(gap).Format(time.RFC3339Nano), 20))
			}
			r := pauseReviewRows(t, rows, o).CachePauses
			if r.AfterPauses.Rows != 7 || r.AfterPauses.WriteTokens != 140 || r.WithinTTL.Rows != 2 {
				t.Fatalf("boundary: %+v", r)
			}
			for i, want := range []uint64{2, 2, 2, 1} {
				if ttl == "1h" {
					i += 4
				}
				if r.GapClasses[i].Rows != want {
					t.Fatalf("gap %d: %+v", i, r.GapClasses)
				}
			}
		})
	}
}

func TestCachePausesOrderingPredecessorsAndExactGroups(t *testing.T) {
	o := pauseOptions(t)
	o.Period = "2026-09-02"
	rows := []map[string]string{
		pauseFixture("a", "shared", "2026-09-01T23:59:00Z", 100),
		pauseFixture("b", "shared", "2026-09-02T00:04:00Z", 20),
		pauseFixture("c", "shared", "2026-09-02T00:06:00Z", 30),
		pauseFixture("d", "shared", "2026-09-02T00:10:00Z", 40),
		pauseFixture("e", "shared", "2026-09-02T00:15:00.000000001Z", 50),
		pauseFixture("f", "shared", "2026-09-02T00:11:00Z", 60),
	}
	rows[2]["model"] = "claude-haiku-5-5"
	rows[5]["custom_llm_provider"] = "bedrock"
	a := pauseReviewRows(t, rows, o).CachePauses
	if a.SessionStart.Rows != 2 || a.SessionStart.WriteTokens != 90 || a.AfterPauses.WriteTokens != 90 || a.WithinTTL.WriteTokens != 20 {
		t.Fatalf("groups: %+v", a)
	}
	slices.Reverse(rows)
	b := pauseReviewRows(t, rows, o).CachePauses
	if !reflect.DeepEqual(a, b) {
		t.Fatalf("out of order changed report:\n%+v\n%+v", a, b)
	}
	rows = append(rows, rows[0])
	if _, err := ReviewSessions(writeRows(t, rows), o); err == nil {
		t.Fatal("duplicate accepted")
	}
}

func TestCachePausesCoverageAndDenominators(t *testing.T) {
	o := pauseOptions(t)
	rows := []map[string]string{
		pauseFixture("a", "", "2026-09-02T00:00:00Z", 10),
		pauseFixture("b", "missing", "2026-09-02T00:00:00Z", 20),
		pauseFixture("c", "unsupported-provider", "2026-09-02T00:00:00Z", 0),
		pauseFixture("d", "private", "2026-09-02T00:00:00Z", 40),
		pauseFixture("e", "private", "2026-09-02T00:10:00Z", 50),
	}
	delete(rows[1], "cache_write_input_tokens")
	rows[2]["custom_llm_provider"] = "gemini"
	delete(rows[2], "cache_write_input_tokens")
	rows[3]["model"], rows[4]["model"] = "private-model-sentinel", "private-model-sentinel"
	delete(rows[4], "spend")
	r := pauseReviewRows(t, rows, o).CachePauses
	if r.Denominators.WriteTokens != 100 || r.Denominators.InputTokens != 5000 || r.Denominators.MissingWriteRows != 2 || r.Denominators.RecordedSpendUSD != nil || r.Denominators.MissingSpendRows != 1 {
		t.Fatalf("denominators: %+v", r.Denominators)
	}
	if len(r.Coverage) != 2 || len(r.WriteReportingUnavailable) != 2 || r.AfterPauses.WriteTokens != 50 || r.AfterPauses.UnpricedTokens != 50 || r.AfterPauses.UnpricedRows != 1 || r.MatchedEstimate.Rows != 0 || r.UnpricedModels != 1 {
		t.Fatalf("coverage: %+v", r)
	}
}

func TestCachePausesExactPricesAndMatchedShare(t *testing.T) {
	o := pauseOptions(t)
	rows := []map[string]string{
		pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400),
		pauseFixture("b", "same", "2026-09-02T00:10:00Z", 400),
	}
	r := pauseReviewRows(t, rows, o).CachePauses
	// Each row: 500 uncached*2 + 100 read*.1 + 400 writes*2.5 + 20 output*10.
	if r.AfterPauses.EstimatedUSD != "0.001" || r.MatchedEstimate.TotalUSD != "0.00442" || r.MatchedEstimate.PauseWriteUSD != "0.001" || *r.MatchedEstimate.SharePercent != "22.6" || *r.Denominators.RecordedSpendUSD != "0.2" {
		t.Fatalf("prices: %+v", r)
	}
	o.CacheTTL = "1h"
	rows[1]["startTime"] = "2026-09-02T01:00:00.000000001Z"
	r = pauseReviewRows(t, rows, o).CachePauses
	if r.AfterPauses.EstimatedUSD != "0.0016" || r.MatchedEstimate.TotalUSD != "0.00562" {
		t.Fatalf("1h price: %+v", r)
	}
	delete(rows[1], "cache_read_input_tokens")
	r = pauseReviewRows(t, rows, o).CachePauses
	if r.MatchedEstimate.Rows != 1 || r.MatchedEstimate.PauseWriteUSD != "0" || r.AfterPauses.EstimatedUSD != "0.0016" {
		t.Fatalf("cohort: %+v", r)
	}
}

func TestCachePausesPrivacyAndDisabledBytes(t *testing.T) {
	o := pauseOptions(t)
	rows := []map[string]string{pauseFixture("request-secret", "session-secret", "2026-09-02T00:00:00Z", 10), pauseFixture("request2-secret", "session-secret", "2026-09-02T00:10:00Z", 20)}
	rows[0]["model"], rows[1]["model"] = "private-model-secret", "private-model-secret"
	rows[0]["custom_llm_provider"], rows[1]["custom_llm_provider"] = "provider-secret", "provider-secret"
	r := pauseReviewRows(t, rows, o)
	encoded, _ := json.Marshal(r)
	for _, secret := range []string{"request-secret", "session-secret", "private-model-secret", "provider-secret", "sensitive-key", "sentinel-team-private", "sentinel-agent-private"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("leaked %s", secret)
		}
	}
	r.CachePauses = nil
	enabled, _ := json.Marshal(r)
	o.CachePauses = false
	disabled, _ := json.Marshal(pauseReviewRows(t, rows, o))
	if string(enabled) != string(disabled) {
		t.Fatal("opt-in changed default report")
	}
}
