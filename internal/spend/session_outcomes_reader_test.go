// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestSessionOutcomesRetryReaderIsOptInAcrossFormats(t *testing.T) {
	row := sample("request", "2026-09-02", "key", 1, 2)
	row["gateway_retry_count"] = "2"
	row["attempted_fallbacks"] = "99"
	object, err := json.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ ext, body string }{
		{".json", "[" + string(object) + "]"},
		{".jsonl", string(object) + "\n"},
		{".csv", "request_id,call_type,startTime,prompt_tokens,completion_tokens,total_tokens,gateway_retry_count,attempted_fallbacks\nr,completion,2026-09-02T12:00:00Z,1,2,3,2,99\n"},
	}
	for _, test := range cases {
		t.Run(test.ext, func(t *testing.T) {
			read := func(opts spendReadOptions) map[string]string {
				var values map[string]string
				err := readSpendStreamOptions(strings.NewReader(test.body), test.ext, MaxFileBytes, func(row Row) error {
					values = row.Values
					return nil
				}, opts)
				if err != nil {
					t.Fatal(err)
				}
				return values
			}
			baseline := read(spendReadOptions{})
			routing := read(spendReadOptions{routing: true})
			cache := read(spendReadOptions{cachePauses: true})
			outcomes := read(spendReadOptions{sessionOutcomes: true})
			for _, values := range []map[string]string{baseline, routing, cache} {
				if _, present := values["gateway_retry_count"]; present {
					t.Fatal("changed existing reader defaults")
				}
			}
			if outcomes["gateway_retry_count"] != "2" {
				t.Fatal("lost explicit gateway counter")
			}
			if _, present := outcomes["attempted_fallbacks"]; present {
				t.Fatal("fallback alias retained")
			}
			delete(outcomes, "gateway_retry_count")
			if !reflect.DeepEqual(baseline, outcomes) {
				t.Fatal("opt-in changed non-retry projection")
			}
		})
	}
}

func TestSessionOutcomesRetryMissingAndZeroRemainDistinct(t *testing.T) {
	for _, test := range []struct {
		text                    string
		known, missing, invalid uint64
	}{
		{"", 0, 1, 0}, {"0", 1, 0, 0}, {"2", 1, 0, 0}, {"-1", 0, 0, 1},
		{"1.0", 0, 0, 1}, {"1e2", 0, 0, 1}, {"RETRY_CANARY", 0, 0, 1},
	} {
		var state sessionOutcomeState
		if err := state.addRetry(test.text, "agentgateway"); err != nil {
			t.Fatal(err)
		}
		got := state.retries
		if got.KnownRows != test.known || got.MissingRows != test.missing || got.InvalidRows != test.invalid {
			t.Fatal(got)
		}
		if (got.RecordedRetries == nil) != (test.known == 0) {
			t.Fatal(got)
		}
	}
}
