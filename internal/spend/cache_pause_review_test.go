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

func pauseBucketRows(buckets []CachePauseBucket, name string) uint64 {
	for _, bucket := range buckets {
		if bucket.Name == name {
			return bucket.Rows
		}
	}
	return 0
}

func pauseUnprocessed(id, kind string) map[string]string {
	row := pauseFixture(id, "same", "2026-09-02T12:20:00Z", 0)
	row["prompt_tokens"], row["completion_tokens"], row["total_tokens"] = "0", "0", "0"
	row["cache_read_input_tokens"], row["spend"] = "0", "0"
	switch kind {
	case "rejected_call":
		row["status"], row["rejection_kind"] = "failure", "session_budget"
	case "unknown_status":
		delete(row, "status")
	case "unrecognized_status":
		row["status"] = "SENTINEL_PRIVATE_STATUS"
	case "failed_partial":
		row["status"], row["prompt_tokens"], row["cache_write_input_tokens"], row["total_tokens"] = "failure", "100", "100", "100"
	default:
		row["status"] = "failure"
	}
	return row
}

func TestCachePausesUnprocessedRowsNeverHideRetryPause(t *testing.T) {
	for _, kind := range []string{"failed_call", "rejected_call", "unknown_status", "unrecognized_status", "failed_partial"} {
		t.Run(kind, func(t *testing.T) {
			opts := pauseOptions(t)
			first := pauseFixture("a", "same", "2026-09-02T12:00:00Z", 400)
			retry := pauseFixture("c", "same", "2026-09-02T12:20:05Z", 900)
			baseline := pauseReviewRows(t, []map[string]string{first, retry}, opts).CachePauses
			r := pauseReviewRows(t, []map[string]string{first, pauseUnprocessed("b", kind), retry}, opts).CachePauses
			if !reflect.DeepEqual(baseline.AfterPauses, r.AfterPauses) || !reflect.DeepEqual(baseline.MatchedEstimate, r.MatchedEstimate) || r.AfterPauses.WriteTokens != 900 || *r.MatchedEstimate.SharePercent != "48.2" {
				t.Fatalf("retry pause hidden: %+v", r)
			}
			if kind == "failed_partial" {
				kind = "failed_call"
			}
			if kind == "unrecognized_status" {
				kind = "unknown_status"
			}
			if pauseBucketRows(r.SkippedPredecessors, "selected_period/"+kind) != 1 {
				t.Fatal(r.SkippedPredecessors)
			}
			if kind != "rejected_call" && pauseBucketRows(r.Coverage, kind) != 1 {
				t.Fatal(r.Coverage)
			}
		})
	}
}

func TestCachePausesPreperiodUnprocessedRowsNeverRefreshClock(t *testing.T) {
	for _, kind := range []string{"failed_call", "rejected_call", "unknown_status", "unrecognized_status", "failed_partial"} {
		t.Run(kind, func(t *testing.T) {
			opts := pauseOptions(t)
			opts.Period = "2026-09-02T12:20:02Z/2026-09-02T13:00:00Z"
			first := pauseFixture("a", "same", "2026-09-02T12:00:00Z", 400)
			retry := pauseFixture("c", "same", "2026-09-02T12:20:05Z", 900)
			r := pauseReviewRows(t, []map[string]string{first, pauseUnprocessed("b", kind), retry}, opts).CachePauses
			if r.AfterPauses.WriteTokens != 900 || r.SessionStart.Rows != 0 || r.Denominators.Rows != 1 {
				t.Fatalf("context refreshed: %+v", r)
			}
			if kind == "failed_partial" {
				kind = "failed_call"
			}
			if kind == "unrecognized_status" {
				kind = "unknown_status"
			}
			if pauseBucketRows(r.SkippedPredecessors, "before_period/"+kind) != 1 {
				t.Fatal(r.SkippedPredecessors)
			}
			withoutSuccess := pauseReviewRows(t, []map[string]string{pauseUnprocessed("b", kind), retry}, opts).CachePauses
			if withoutSuccess.SessionStart.WriteTokens != 900 || withoutSuccess.AfterPauses.Rows != 0 {
				t.Fatalf("invented predecessor: %+v", withoutSuccess)
			}
		})
	}
}

func TestCachePausesFirstPassDigestPinsBaseRows(t *testing.T) {
	row := pauseFixture("a", "same", "2026-09-02T00:00:00Z", 400)
	expected := sha256.New()
	if err := json.NewEncoder(expected).Encode(row); err != nil {
		t.Fatal(err)
	}
	changed := maps.Clone(row)
	changed["spend"] = "0.2"
	calls := 0
	read := func(visit func(Row) error) error { calls++; return visit(Row{Values: maps.Clone(changed), Number: 1}) }
	p, _ := ParsePeriod("2026-09-02")
	_, err := reviewCachePauseSource(read, p, "5m", []byte("synthetic-cache-pause-key"), expected.Sum(nil), nil, 20)
	if err == nil || !strings.Contains(err.Error(), "spend file changed while reading;") || calls != 1 {
		t.Fatalf("base mutation escaped: %v, calls=%d", err, calls)
	}
}

func TestCachePausesSpecificExclusionLabels(t *testing.T) {
	for _, reason := range []string{"missing_write_tokens", "invalid_write_subset"} {
		t.Run(reason, func(t *testing.T) {
			row := pauseFixture("a", "same", "2026-09-02T12:00:00Z", 400)
			if reason == "missing_write_tokens" {
				delete(row, "cache_write_input_tokens")
			} else {
				row["cache_write_input_tokens"] = "1001"
			}
			r := pauseReviewRows(t, []map[string]string{row}, pauseOptions(t)).CachePauses
			if len(r.Coverage) != 1 || r.Coverage[0].Name != reason || r.SessionStart.Rows != 0 {
				t.Fatalf("wrong reason: %+v", r)
			}
		})
	}
}

func TestCachePausesInjectableRowAndContextCaps(t *testing.T) {
	period, _ := ParsePeriod("2026-09-02")
	key := []byte("synthetic-cache-pause-cap-key")
	r, err := newPauseReview("5m")
	if err != nil {
		t.Fatal(err)
	}
	r.maxRows, r.maxContextGroups = 1, 1
	row := pauseFixture("a", "same", "2026-09-02T12:00:00Z", 400)
	if err := r.collect(Row{Values: row, Number: 1}, period, key); err != nil {
		t.Fatal(err)
	}
	if err := r.collect(Row{Values: row, Number: 2}, period, key); err == nil || len(r.rows) != 1 {
		t.Fatal("selected row cap removed")
	}
	context := pauseFixture("b", "same", "2026-09-01T12:00:00Z", 400)
	if err := r.collect(Row{Values: context, Number: 3}, period, key); err != nil {
		t.Fatal(err)
	}
	context["startTime"] = "2026-09-01T12:01:00Z"
	if err := r.collect(Row{Values: context, Number: 4}, period, key); err != nil {
		t.Fatal("existing context group rejected", err)
	}
	context["session_id"] = "different"
	if err := r.collect(Row{Values: context, Number: 5}, period, key); err == nil || len(r.before) != 1 {
		t.Fatal("context cap removed")
	}
}

func TestCachePausesRowsShareImmutablePrices(t *testing.T) {
	r, err := newPauseReview("5m")
	if err != nil {
		t.Fatal(err)
	}
	model := r.prices["claude-sonnet-5-5"]
	first := r.quote(model, 1000, "5m")
	for input := uint64(1); input < 1000; input++ {
		if r.quote(model, input, "5m") != first {
			t.Fatal("duplicated same-tier quote")
		}
	}
	hour := r.quote(model, 1000, "1h")
	if first == hour || first.CacheWrite != "2.50" || hour.CacheWrite != "4" || len(r.quotes) != 2 {
		t.Fatal("lifetime quotes mixed")
	}
	haiku := r.prices["claude-haiku-5-5"]
	low, high := r.quote(haiku, 100000, "5m"), r.quote(haiku, 100001, "5m")
	if low == high || low.CacheWrite != "0.125" || high.CacheWrite != "0.625" || len(r.quotes) != 4 {
		t.Fatal("prompt-tier quotes mixed")
	}
	if size := reflect.TypeOf(pauseRow{}).Size(); size > 256 {
		t.Fatalf("row retained full price: %d bytes", size)
	} else {
		t.Logf("pauseRow: %d bytes", size)
	}
}
