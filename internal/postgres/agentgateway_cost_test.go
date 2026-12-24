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
		{"no-error", "200", "NULL", "NULL", "NULL", "NULL", "0", "0.0"},
		{"refused400", "400", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"refused429", "429", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"refused500", "500", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"below-2xx", "199", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"above-2xx", "300", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"unknown-status", "NULL", "'error'", "NULL", "NULL", "NULL", "0", "0.0"},
		{"input-only", "200", "'error'", "0", "NULL", "NULL", "0.125", "0.125"},
		{"output-only", "200", "'error'", "NULL", "0", "NULL", "0.125", "0.125"},
		{"total-only", "200", "'error'", "NULL", "NULL", "0", "0.125", "0.125"},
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
		})
	}
}
