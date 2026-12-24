// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package postgres

import (
	"fmt"
	process "os/exec"
	"testing"
)

func TestGatewaySQLiteInterruptedCost(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	for _, tc := range []struct {
		name, status, errorSQL, input, output, total, cost, want string
	}{
		{"cut", "200", "'private error'", "NULL", "NULL", "NULL", "0", ""},
		{"empty-error", "204", "''", "NULL", "NULL", "NULL", "0", ""},
		{"last-2xx", "299", "'error'", "NULL", "NULL", "NULL", "0.125", ""},
		{"already-null", "200", "'error'", "NULL", "NULL", "NULL", "NULL", ""},
		{"no-error", "200", "NULL", "NULL", "NULL", "NULL", "0", ""},
		{"no-error-nonzero", "200", "NULL", "NULL", "NULL", "NULL", "0.125", ""},
		{"refused400", "400", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"refused429", "429", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"refused500", "500", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"below-2xx", "199", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"above-2xx", "300", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"unknown-status", "NULL", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"input-only", "200", "'error'", "0", "NULL", "NULL", "0.125", "0.125"},
		{"output-only", "200", "'error'", "NULL", "0", "NULL", "0.125", "0.125"},
		{"total-only", "200", "'error'", "NULL", "NULL", "0", "0.125", "0.125"},
		{"input-only-no-error", "200", "NULL", "0", "NULL", "NULL", "0.125", "0.125"},
		{"output-only-no-error", "200", "NULL", "NULL", "0", "NULL", "0.125", "0.125"},
		{"total-only-no-error", "200", "NULL", "NULL", "NULL", "0", "0.125", "0.125"},
		{"partial-message", "200", "NULL", "5000", "1", "5001", "0.125", "0.125"},
		{"zero-usage", "200", "'error'", "0", "0", "0", "0", "0.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sql := fmt.Sprintf("UPDATE request_logs SET http_status=%s,error=%s,input_tokens=%s,output_tokens=%s,total_tokens=%s,cost=%s WHERE id='cut';", tc.status, tc.errorSQL, tc.input, tc.output, tc.total, tc.cost)
			if output, err := process.Command("sqlite3", path, sql).CombinedOutput(); err != nil {
				t.Fatalf("update cost case: %v %s", err, output)
			}
			rows := gatewaySQLiteRows(t, path)
			if got := rows["cut"]["spend"]; got != tc.want {
				t.Fatalf("spend = %q, want %q", got, tc.want)
			}
			if tc.errorSQL != "NULL" && rows["cut"]["status"] != "failure" {
				t.Fatal("nonnull error lost failure precedence")
			}
			if tc.errorSQL == "NULL" && rows["cut"]["status"] != "success" {
				t.Fatal("missing usage changed the HTTP success status")
			}
		})
	}
}

func TestGatewaySQLiteMissingUsageModelOperations(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	for _, tc := range []struct {
		operation, want string
	}{
		{"'chat'", ""}, {"'text_completion'", ""}, {"'responses'", ""}, {"'messages'", ""},
		{"'count_tokens'", "0.0"}, {"'embeddings'", "0.0"}, {"'unknown'", "0.0"}, {"NULL", "0.0"},
	} {
		for _, errorSQL := range []string{"NULL", "'private error'"} {
			t.Run(tc.operation+"/"+errorSQL, func(t *testing.T) {
				sql := fmt.Sprintf("UPDATE request_logs SET gen_ai_operation_name=%s,http_status=200,error=%s,input_tokens=NULL,output_tokens=NULL,total_tokens=NULL,cost=0 WHERE id='cut';", tc.operation, errorSQL)
				if output, err := process.Command("sqlite3", path, sql).CombinedOutput(); err != nil {
					t.Fatalf("update operation case: %v %s", err, output)
				}
				rows := gatewaySQLiteRows(t, path)
				wantStatus := "success"
				if errorSQL != "NULL" {
					wantStatus = "failure"
				}
				if rows["cut"]["spend"] != tc.want || rows["cut"]["status"] != wantStatus {
					t.Fatalf("operation %s: spend=%q status=%q, want %q %q", tc.operation, rows["cut"]["spend"], rows["cut"]["status"], tc.want, wantStatus)
				}
			})
		}
	}
}
