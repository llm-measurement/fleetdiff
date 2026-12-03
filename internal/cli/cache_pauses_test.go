// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/llm-measurement/fleetdiff/internal/exportdata"
	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func pauseCLIFile(t *testing.T) string {
	t.Helper()
	rows := []map[string]any{}
	for i, start := range []string{"2026-10-03T12:00:00Z", "2026-10-03T12:01:00Z", "2026-10-03T12:09:00Z"} {
		rows = append(rows, map[string]any{
			"request_id": "PRIVATE_REQUEST_" + string(rune('a'+i)), "call_type": "acompletion",
			"startTime": start, "endTime": start, "prompt_tokens": 200000,
			"completion_tokens": 10, "total_tokens": 200010, "spend": "0.5", "status": "success",
			"session_id": "PRIVATE_SESSION", "api_key": "PRIVATE_KEY", "team_id": "PRIVATE_TEAM",
			"agent_id": "PRIVATE_AGENT", "model": "claude-sonnet-5-5", "custom_llm_provider": "anthropic",
			"cache_read_input_tokens": 0, "cache_write_input_tokens": 180000, "rejection_kind": nil,
		})
	}
	rows = append(rows, map[string]any{
		"request_id": "PRIVATE_MISSING", "call_type": "acompletion", "startTime": "2026-10-03T12:10:00Z",
		"endTime": "2026-10-03T12:10:01Z", "prompt_tokens": 200, "completion_tokens": 10,
		"total_tokens": 210, "session_id": "PRIVATE_UNKNOWN_SESSION", "model": "PRIVATE_MODEL",
		"custom_llm_provider": "PRIVATE_PROVIDER", "spend": "0.1", "status": "success",
	})
	raw, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "PRIVATE_FILE.json")
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCachePauseCLIOptionalReportAndPrivacy(t *testing.T) {
	path := pauseCLIFile(t)
	t.Setenv("PAUSE_TEST_SECRET", "synthetic-cache-pause-secret-32-bytes")
	for _, format := range []string{"text", "json"} {
		for _, hashes := range []bool{false, true} {
			base := []string{"investigate", "--litellm-spend", path, "--period", "2026-10-03", "--format", format, "--hash-secret-env", "PAUSE_TEST_SECRET"}
			if hashes {
				base = append(base, "--show-hashes")
			}
			var before, after, errs bytes.Buffer
			if code := Run(base, &before, &errs); code != 0 {
				t.Fatal(code, errs.String())
			}
			if code := Run(append(append([]string{}, base...), "--cache-pauses"), &after, &errs); code != 0 {
				t.Fatal(code, errs.String())
			}
			if strings.Contains(after.String()+errs.String(), "PRIVATE_") || strings.Contains(after.String()+errs.String(), path) {
				t.Fatal("private identity or path leaked")
			}
			if format == "text" {
				if !strings.HasPrefix(after.String(), before.String()) {
					t.Fatal("base session text changed")
				}
				if strings.Contains(before.String(), "Cache writes after pauses") {
					t.Fatal("default gained optional text")
				}
				for _, text := range []string{"Cache writes after pauses", "% of estimated cost on 3 complete catalog-priced rows went to cache writes after pauses", "Session start", "Within per-row TTL", "After pauses", "After-pause gap classes", "After-pause providers", "Excluded rows", "Selected model-call denominators", "Top sessions by after-pause write tokens"} {
					if !strings.Contains(after.String(), text) {
						t.Fatal("missing renderer section", text)
					}
				}
			} else {
				var old, added map[string]json.RawMessage
				if err := json.Unmarshal(before.Bytes(), &old); err != nil {
					t.Fatal(err)
				}
				if err := json.Unmarshal(after.Bytes(), &added); err != nil {
					t.Fatal(err)
				}
				if _, exists := old["cache_pauses"]; exists {
					t.Fatal("default gained optional JSON")
				}
				if _, exists := added["cache_pauses"]; !exists {
					t.Fatal("optional JSON missing")
				}
				delete(added, "cache_pauses")
				a, _ := json.Marshal(old)
				b, _ := json.Marshal(added)
				if !bytes.Equal(a, b) {
					t.Fatal("base session JSON changed")
				}
			}
		}
	}
}

func TestCachePauseCLIImplicitPeriodAndTTL(t *testing.T) {
	path := pauseCLIFile(t)
	for _, ttl := range []string{"5m", "1h"} {
		var out, errs bytes.Buffer
		code := Run([]string{"investigate", "--litellm-spend", path, "--cache-pauses", "--cache-ttl", ttl, "--format", "json"}, &out, &errs)
		if code != 0 {
			t.Fatal(code, errs.String())
		}
		var result spend.SessionReport
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.CachePauses == nil || result.CachePauses.AssumedTTL != ttl || !result.AutomaticPeriod {
			t.Fatal("cache flag did not select automatic session review")
		}
	}
}

func TestCachePauseCLIFlagIsolationBeforeReadOrExport(t *testing.T) {
	for _, options := range [][]string{
		{"--cache-ttl", "5m"}, {"--cache-pauses=false", "--cache-ttl", "1h"},
		{"--cache-pauses", "--cache-ttl", ""}, {"--cache-pauses", "--cache-ttl", "PRIVATE_TTL"},
		{"--cache-pauses", "--cache-ttl", "300s"},
		{"--cache-pauses", "--before-period", "2026-10-01", "--after-period", "2026-10-02"},
		{"--cache-pauses", "--group-by", "key"}, {"--cache-pauses", "--routing-audit"},
		{"--cache-pauses", "--routing-by", "route"}, {"--cache-pauses", "--scope-agent", "PRIVATE_AGENT"},
		{"--cache-pauses", "--period", ""},
	} {
		args := append([]string{"investigate", "--litellm-spend", "PRIVATE_FILE.csv"}, options...)
		var out, errs bytes.Buffer
		if code := Run(args, &out, &errs); code != 2 || out.Len() != 0 || strings.Contains(errs.String(), "PRIVATE_") {
			t.Fatal("flag isolation/privacy failed", code)
		}
	}
	for _, source := range [][]string{{"--litellm-db"}, {"--langfuse-export", "PRIVATE_DIR"}} {
		var out, errs bytes.Buffer
		called := false
		args := append(append([]string{"investigate"}, source...), "--cache-pauses")
		code := RunWithExporter(context.Background(), args, strings.NewReader(""), &out, &errs, func(context.Context, exportdata.Options) (exportdata.Result, error) {
			called = true
			return exportdata.Result{}, nil
		})
		if code != 2 || called || out.Len() != 0 || strings.Contains(errs.String(), "PRIVATE_") {
			t.Fatal("unsupported source reached exporter", code)
		}
	}
}

func TestCachePauseRendererMatchedDenominatorAndMixedTTLs(t *testing.T) {
	share := "27.5"
	r := spend.CachePauseReport{AssumedTTL: "5m", SplitRows: 3, FallbackRows: 2, InvalidSplitRows: 1,
		MatchedEstimate:           spend.CachePauseEstimate{Rows: 2, SharePercent: &share, TotalUSD: "10", PauseWriteUSD: "2.75"},
		Denominators:              spend.CachePauseDenominators{Rows: 9, WriteTokens: 100, MissingWriteRows: 4, MissingSpendRows: 2, StoredZeroWriteRows: 1},
		WriteReportingUnavailable: []spend.CachePauseBucket{{Name: "anthropic", CachePauseAmount: spend.CachePauseAmount{Rows: 4, EstimatedUSD: "0"}}},
		GapClasses:                []spend.CachePauseBucket{{Name: "5m/(5m,10m]"}, {Name: "1h/(1h,2h]"}}}
	var out bytes.Buffer
	renderCachePauses(&out, r)
	for _, text := range []string{"27.5% of estimated cost on 2 complete catalog-priced rows went to cache writes after pauses", "2 of 9", "5m/", "1h/", "Split rows: 3; fallback rows: 2; invalid split rows: 1", "Recorded spend total: unavailable", "anthropic: rows: 4", "Stored zero-write rows: 1"} {
		if !strings.Contains(out.String(), text) {
			t.Fatal("missing denominator/TTL distinction", text)
		}
	}
	out.Reset()
	r.MatchedEstimate.SharePercent = nil
	r.MatchedEstimate.Rows = 0
	renderCachePauses(&out, r)
	if strings.Contains(out.String(), "0%") || !strings.Contains(out.String(), "unavailable on 0 complete") {
		t.Fatal("invented zero share")
	}
}

func TestCachePauseRendererMissingSessionWritesRemainVisible(t *testing.T) {
	var out bytes.Buffer
	renderCachePauseCoverage(&out, []spend.CachePauseBucket{
		{Name: "missing_session", CachePauseAmount: spend.CachePauseAmount{Rows: 2, KnownWriteRows: 1, WriteTokens: 42}},
		{Name: "missing_write_tokens", CachePauseAmount: spend.CachePauseAmount{Rows: 1}},
	})
	if !strings.Contains(out.String(), "missing_session: 2 rows; 42 known write tokens from 1 rows.") || !strings.Contains(out.String(), "missing_write_tokens: 1 rows; write count unavailable.") {
		t.Fatal(out.String())
	}
}

func TestCachePauseConcentrationUsesPricedFiveMinutePartsOnly(t *testing.T) {
	for _, tc := range []struct {
		name, short, hour, total string
		want                     bool
	}{
		{"majority", "3", "4", "10", true},
		{"equal_half", "2.5", "5", "10", false},
		{"mixed_longer_dominates", "3", "100", "106", false},
		{"unpriced_only", "0", "0", "0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := spend.CachePauseReport{AfterPauses: spend.CachePauseAmount{EstimatedUSD: tc.total}}
			for ttl, spans := range map[string][]string{
				"5m": {"(5m,10m]", "(10m,30m]", "(30m,60m]", ">60m"},
				"1h": {"(1h,2h]", "(2h,6h]", "(6h,12h]", ">12h"},
			} {
				for i, span := range spans {
					name, cost := ttl+"/"+span, "0"
					if ttl == "5m" && (span == "(5m,10m]" || span == "(10m,30m]") {
						cost = tc.short
					}
					if ttl == "1h" && i == 0 {
						cost = tc.hour
					}
					r.GapClasses = append(r.GapClasses, spend.CachePauseBucket{Name: name, CachePauseAmount: spend.CachePauseAmount{EstimatedUSD: cost}})
				}
			}
			var out bytes.Buffer
			renderCachePauseConcentration(&out, r)
			if (out.Len() > 0) != tc.want {
				t.Fatal("wrong short-gap concentration", out.String())
			}
		})
	}
}

func TestCachePauseFlagValidation(t *testing.T) {
	const ttlError = "cache-ttl must be 5m or 1h and requires cache-pauses"
	const databaseError = "cache-pauses requires a local litellm-spend file with predecessor context; database mode is not supported"
	for _, tc := range []struct {
		name             string
		enabled          bool
		ttl              string
		ttlSet, database bool
		want             string
	}{
		{"default_off", false, "5m", false, false, ""},
		{"default_on", true, "5m", false, false, ""},
		{"explicit_5m", true, "5m", true, false, ""},
		{"explicit_1h", true, "1h", true, false, ""},
		{"ttl_without_flag", false, "5m", true, false, ttlError},
		{"ttl_without_flag_1h", false, "1h", true, false, ttlError},
		{"empty_ttl", true, "", true, false, ttlError},
		{"invalid_ttl", true, "PRIVATE_TTL", true, false, ttlError},
		{"database_disabled_view", false, "5m", false, true, ""},
		{"database_default", true, "5m", false, true, databaseError},
		{"database_explicit", true, "1h", true, true, databaseError},
		{"ttl_error_first", true, "PRIVATE_TTL", true, true, ttlError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCachePauseFlags(tc.enabled, tc.ttl, tc.ttlSet, tc.database)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Fatalf("got %q; want %q", got, tc.want)
			}
		})
	}
}

func TestCachePauseSingletonWarning(t *testing.T) {
	const warning = "Most observed sessions contain one call; verify session propagation: docs/CACHE_PAUSES.md#verify-session-propagation.\n"
	r := spend.CachePauseReport{MatchedEstimate: spend.CachePauseEstimate{TotalUSD: "0", PauseWriteUSD: "0"}}
	var ordinary, singleton bytes.Buffer
	renderCachePauses(&ordinary, r)
	r.MostlySingletonSessions = true
	renderCachePauses(&singleton, r)
	if strings.Contains(ordinary.String(), "#verify-session-propagation") || strings.Count(singleton.String(), warning) != 1 {
		t.Fatal("singleton warning must appear exactly once and only when requested")
	}
	if strings.Replace(singleton.String(), warning, "", 1) != ordinary.String() {
		t.Fatal("singleton warning changed the rest of the optional view")
	}
}

func TestCachePauseSkippedPredecessorsByScope(t *testing.T) {
	r := spend.CachePauseReport{MatchedEstimate: spend.CachePauseEstimate{TotalUSD: "0", PauseWriteUSD: "0"}}
	for _, scope := range []string{"selected_period", "before_period"} {
		for _, reason := range []string{"failed_call", "unknown_status", "rejected_call", "non_model_call"} {
			r.SkippedPredecessors = append(r.SkippedPredecessors, spend.CachePauseBucket{
				Name: scope + "/" + reason, CachePauseAmount: spend.CachePauseAmount{Rows: 2},
			})
		}
	}
	var out bytes.Buffer
	renderCachePauses(&out, r)
	if strings.Count(out.String(), "Skipped predecessor rows by scope\n") != 1 {
		t.Fatal("scoped skipped-predecessor section missing or duplicated")
	}
	for _, row := range r.SkippedPredecessors {
		if strings.Count(out.String(), row.Name+": rows: 2.\n") != 1 {
			t.Fatal("skipped-predecessor count missing or merged across scopes", row.Name)
		}
	}
	r.SkippedPredecessors = nil
	out.Reset()
	renderCachePauses(&out, r)
	if !strings.Contains(out.String(), "Skipped predecessor rows by scope\n  None recorded.\n") {
		t.Fatal("empty skipped-predecessor section omitted")
	}
}

func TestCachePauseHelp(t *testing.T) {
	var out, errs bytes.Buffer
	if code := Run([]string{"investigate", "--help"}, &out, &errs); code != 0 {
		t.Fatal(code, errs.String())
	}
	for _, want := range []string{"--cache-pauses", "--cache-ttl 5m|1h", "Fallback lifetime", "requires --cache-pauses"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal("missing help", want)
		}
	}
}

func TestCachePauseSyntheticExample(t *testing.T) {
	var out, errs bytes.Buffer
	code := Run([]string{"investigate", "--litellm-spend", "../../examples/litellm-spend/cache-pauses.csv", "--cache-pauses", "--period", "2026-10-03", "--format", "json"}, &out, &errs)
	if code != 0 {
		t.Fatal(code, errs.String())
	}
	var result spend.SessionReport
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	r := result.CachePauses
	if r == nil {
		t.Fatal("optional report missing")
	}
	if r.Denominators.Rows != 7 || r.SplitRows != 5 || r.FallbackRows != 1 || r.Denominators.StoredZeroWriteRows != 1 || r.Denominators.MissingWriteRows != 1 || r.MatchedEstimate.Rows != 6 || len(r.GapClasses) != 8 || r.AfterPauses.WriteTokens != 2600000 || r.SessionStart.WriteTokens != 1000000 || r.WithinTTL.WriteTokens != 1400000 {
		t.Fatalf("unexpected synthetic example: %+v", r)
	}
	if r.MatchedEstimate.SharePercent == nil || *r.MatchedEstimate.SharePercent != "24.1" || r.Denominators.RecordedSpendUSD == nil || *r.Denominators.RecordedSpendUSD != "70" {
		t.Fatal("scaled fixture changed percentage or recorded spend", r.MatchedEstimate)
	}
	if len(r.WriteReportingUnavailable) != 1 || r.WriteReportingUnavailable[0].Name != "anthropic" || r.WriteReportingUnavailable[0].Rows != 1 {
		t.Fatal("missing-count provider coverage changed")
	}
}
