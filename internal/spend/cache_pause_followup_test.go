// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package spend

import (
	"encoding/json"
	"testing"
)

func TestCachePausesEmptyListsEncodeAsArrays(t *testing.T) {
	for _, name := range []string{"session_start_only", "no_selected_rows"} {
		t.Run(name, func(t *testing.T) {
			var report *CachePauseReport
			if name == "no_selected_rows" {
				review, err := newPauseReview("5m")
				if err != nil {
					t.Fatal(err)
				}
				report = review.finish(20)
			} else {
				row := pauseFixture("a", "same", "2026-09-02T12:00:00Z", 400)
				report = pauseReviewRows(t, []map[string]string{row}, pauseOptions(t)).CachePauses
			}
			encoded, err := json.Marshal(report)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{
				"excluded_rows", "write_reporting_unavailable_by_provider", "skipped_predecessor_rows",
				"after_pauses_by_provider", "top_sessions_by_pause_write_tokens",
			} {
				if string(fields[field]) != "[]" {
					t.Errorf("%s = %s; want []", field, fields[field])
				}
			}
		})
	}
}
