// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"crypto/sha256"
	"encoding/json"
	"maps"
	"reflect"
	"strings"
	"testing"
)

func TestCachePausesMixedTTLsOverrideFallback(t *testing.T) {
	o := pauseOptions(t)
	o.CacheTTL = "1h"
	rows := []map[string]string{
		pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400),
		pauseFixture("b", "same", "2026-09-02T00:10:00Z", 400),
	}
	for _, row := range rows {
		row["cache_write_5m_input_tokens"], row["cache_write_1h_input_tokens"] = "100", "300"
	}
	r := pauseReviewRows(t, rows, o).CachePauses
	// At ten minutes only the 5m component follows a pause. Both rates enter
	// the full-cost denominator: each row costs .001 + .00001 + .00025 + .0012 + .0002.
	if r.SplitRows != 2 || r.FallbackRows != 0 || r.AfterPauses.WriteTokens != 100 || r.WithinTTL.WriteTokens != 300 || r.SessionStart.WriteTokens != 400 || r.AfterPauses.EstimatedUSD != "0.00025" || r.MatchedEstimate.TotalUSD != "0.00532" || *r.MatchedEstimate.SharePercent != "4.7" {
		t.Fatalf("mixed TTL: %+v", r)
	}
	if r.GapClasses[0].WriteTokens != 100 || r.GapClasses[4].WriteTokens != 0 {
		t.Fatal(r.GapClasses)
	}
	o.CacheTTL = "5m"
	other := pauseReviewRows(t, rows, o).CachePauses
	other.AssumedTTL = r.AssumedTTL
	if !reflect.DeepEqual(r, other) {
		t.Fatal("fallback changed known split")
	}
}

func TestCachePausesSplitValidationNeverFillsMissingWithZero(t *testing.T) {
	for _, c := range []struct{ five, hour string }{
		{"400", ""}, {"", "400"}, {"-1", "401"}, {"1.0", "399"},
		{"100", "299"}, {"100", "301"}, {"9223372036854775808", "0"},
	} {
		t.Run(c.five+"/"+c.hour, func(t *testing.T) {
			o := pauseOptions(t)
			row := pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400)
			row["cache_write_5m_input_tokens"], row["cache_write_1h_input_tokens"] = c.five, c.hour
			r := pauseReviewRows(t, []map[string]string{row}, o).CachePauses
			if r.InvalidSplitRows != 1 || r.FallbackRows != 0 || r.SessionStart.Rows != 0 || r.MatchedEstimate.Rows != 0 || len(r.Coverage) != 1 || r.Coverage[0].Name != "invalid_or_incomplete_ttl_split" {
				t.Fatalf("%+v", r)
			}
		})
	}
}

func TestCachePausesDefaultReaderIgnoresSplitProjection(t *testing.T) {
	row := pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400)
	row["cache_write_5m_input_tokens"], row["cache_write_1h_input_tokens"] = "100", "300"
	path := writeRows(t, []map[string]string{row})
	var standard, detailed Row
	if err := Read(path, func(r Row) error { standard = r; return nil }); err != nil {
		t.Fatal(err)
	}
	if err := ReadCachePauses(path, func(r Row) error { detailed = r; return nil }); err != nil {
		t.Fatal(err)
	}
	if standard.Values["cache_write_5m_input_tokens"] != "" || detailed.Values["cache_write_5m_input_tokens"] != "100" {
		t.Fatal("reader mode")
	}
	o := pauseOptions(t)
	o.CachePauses = false
	a := pauseReviewRows(t, []map[string]string{row}, o)
	delete(row, "cache_write_5m_input_tokens")
	delete(row, "cache_write_1h_input_tokens")
	b := pauseReviewRows(t, []map[string]string{row}, o)
	first, _ := json.Marshal(a)
	second, _ := json.Marshal(b)
	if string(first) != string(second) {
		t.Fatal("projection changed default JSON")
	}
}

func TestCachePausesMissingWritesStillEstablishPredecessor(t *testing.T) {
	o := pauseOptions(t)
	rows := []map[string]string{
		pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400),
		pauseFixture("b", "same", "2026-09-02T00:04:00Z", 400),
		pauseFixture("c", "same", "2026-09-02T00:08:00Z", 400),
	}
	delete(rows[1], "cache_write_input_tokens")
	r := pauseReviewRows(t, rows, o).CachePauses
	if r.AfterPauses.Rows != 0 || r.WithinTTL.WriteTokens != 400 || r.Denominators.MissingWriteRows != 1 {
		t.Fatalf("missing activity: %+v", r)
	}
}

func TestCachePausesBadTTLRefused(t *testing.T) {
	o := pauseOptions(t)
	o.CacheTTL = "300s"
	if _, err := ReviewSessions(writeRows(t, []map[string]string{pauseFixture("a", "same", "2026-09-02T00:00:00Z", 0)}), o); err == nil {
		t.Fatal("unsupported TTL accepted")
	}
}

func TestCachePausesTimestampTiesDoNotDependOnHashSecret(t *testing.T) {
	o := pauseOptions(t)
	rows := []map[string]string{
		pauseFixture("a", "same", "2026-09-02T00:00:00Z", 10),
		pauseFixture("b", "same", "2026-09-02T00:00:00Z", 20),
	}
	a := pauseReviewRows(t, rows, o).CachePauses
	t.Setenv(o.SecretEnv, "different-synthetic-cache-pause-key-32-bytes")
	b := pauseReviewRows(t, rows, o).CachePauses
	if !reflect.DeepEqual(a, b) || a.SessionStart.WriteTokens != 10 || a.WithinTTL.WriteTokens != 20 {
		t.Fatal("tie ordering depends on secret")
	}
}

func TestCachePausesZeroSplitUsesFallbackClock(t *testing.T) {
	o := pauseOptions(t)
	o.CacheTTL = "1h"
	rows := []map[string]string{pauseFixture("a", "same", "2026-09-02T00:00:00Z", 0), pauseFixture("b", "same", "2026-09-02T00:10:00Z", 0)}
	for _, row := range rows {
		row["cache_write_5m_input_tokens"], row["cache_write_1h_input_tokens"] = "0", "0"
	}
	r := pauseReviewRows(t, rows, o).CachePauses
	if r.AfterPauses.Rows != 0 || r.WithinTTL.Rows != 1 || r.SplitRows != 2 {
		t.Fatalf("zero lifetime invented: %+v", r)
	}
}

func TestCachePausesDetectsChangedTTLDetails(t *testing.T) {
	row := pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400)
	baseline := sha256.New()
	if err := json.NewEncoder(baseline).Encode(row); err != nil {
		t.Fatal(err)
	}
	row["cache_write_5m_input_tokens"], row["cache_write_1h_input_tokens"] = "400", "0"
	calls := 0
	read := func(visit func(Row) error) error {
		calls++
		v := maps.Clone(row)
		if calls == 2 {
			v["cache_write_5m_input_tokens"], v["cache_write_1h_input_tokens"] = "100", "300"
		}
		return visit(Row{Values: v, Number: 1})
	}
	p, _ := ParsePeriod("2026-09-02")
	_, err := reviewCachePauseSource(read, p, "5m", []byte("synthetic-cache-pause-test-key"), baseline.Sum(nil), nil, 20)
	if err == nil || !strings.Contains(err.Error(), "changed") || calls != 2 {
		t.Fatalf("TTL-only mutation unnoticed: %v %d", err, calls)
	}
}
