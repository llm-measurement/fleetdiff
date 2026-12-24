// SPDX-License-Identifier: Apache-2.0
// Code authors: Vijay and Codex

package postgres

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	process "os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/llm-measurement/fleetdiff/internal/exportdata"
	"github.com/llm-measurement/fleetdiff/internal/spend"
)

func gatewayOptions(t *testing.T, path string) exportdata.Options {
	t.Helper()
	return exportdata.Options{Source: "agentgateway", SQLitePath: path, Directory: privateOutputPath(t), Format: "csv", Routing: true, UsageDetails: true, Start: time.Date(2026, 10, 7, 0, 0, 0, 0, time.UTC), End: time.Date(2026, 10, 9, 0, 0, 0, 0, time.UTC)}
}

func sqliteFixture(t *testing.T) string {
	t.Helper()
	if _, err := process.LookPath("sqlite3"); err != nil {
		if os.Getenv("CI") == "true" || os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("CI must provide sqlite3 for the required agentgateway SQLite checks")
		}
		t.Skip("sqlite3 is required for SQLite integration checks")
	}
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(parent, "requests.db")
	sql := `CREATE TABLE request_logs (id TEXT PRIMARY KEY, started_at TEXT NOT NULL, completed_at TEXT NOT NULL, http_status INTEGER, error TEXT, gen_ai_operation_name TEXT, gen_ai_provider_name TEXT, gen_ai_request_model TEXT, gen_ai_response_model TEXT, input_tokens INTEGER, output_tokens INTEGER, total_tokens INTEGER, cost REAL, agentgateway_user TEXT, agentgateway_group TEXT, attributes_json TEXT NOT NULL, cache_read_input_tokens INTEGER, cache_creation_input_tokens INTEGER, reasoning_tokens INTEGER);
CREATE VIEW request_log_payloads AS SELECT json_extract('PAYLOAD_MUST_NOT_BE_READ','$');
INSERT INTO request_logs VALUES ('first','2026-10-07T01:00:00.000001+00:00','2026-10-07T01:00:01Z',200,NULL,'chat','openai','route-private','served-private',11,3,14,0.125,'USER_PRIVATE','TEAM_PRIVATE','{"agentgateway.session":"SESSION_PRIVATE","agw.ai.original_model":"ORIGINAL_PRIVATE","retry.attempt":2,"prompt":"PROMPT_MUST_NOT_LEAK"}',NULL,NULL,NULL);
INSERT INTO request_logs VALUES ('cut','2026-10-08T01:00:00Z','2026-10-08T01:00:01Z',200,'ERROR_MUST_NOT_LEAK','chat','openai','route-private','served-private',NULL,NULL,NULL,0,'USER_PRIVATE','TEAM_PRIVATE','{"agentgateway.session":"SESSION_PRIVATE"}',NULL,NULL,NULL);
INSERT INTO request_logs VALUES ('unknown','2026-10-08T02:00:00Z','2026-10-08T02:00:01Z',NULL,NULL,'chat','openai','route-private',NULL,NULL,NULL,NULL,NULL,NULL,NULL,'{"agentgateway.session":{},"agw.ai.original_model":[],"retry.attempt":false}',NULL,NULL,NULL);
`
	cmd := process.Command("sqlite3", "-batch", path)
	cmd.Stdin = strings.NewReader(sql)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create SQLite fixture: %v %s", err, output)
	}
	return path
}

func withoutGatewayEnvironment(t *testing.T) {
	t.Helper()
	t.Setenv("FLEETDIFF_AGENTGATEWAY_DATABASE_URL", "")
	if err := os.Unsetenv("FLEETDIFF_AGENTGATEWAY_DATABASE_URL"); err != nil {
		t.Fatal(err)
	}
}

func TestGatewaySQLiteProjectionAndReadOnly(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	o := gatewayOptions(t, path)
	r, err := Export(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 3 {
		t.Fatalf("stored requests are not provider sends: %d", r.Rows)
	}
	b, err := os.ReadFile(r.SpendPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"PROMPT_MUST_NOT_LEAK", "ERROR_MUST_NOT_LEAK", "PAYLOAD_MUST_NOT_BE_READ", "attributes_json", "attempted_fallbacks"} {
		if strings.Contains(string(b), s) {
			t.Fatalf("forbidden projection: %s", s)
		}
	}
	var rows []spend.Row
	if err := spend.ReadRouting(r.SpendPath, func(row spend.Row) error { rows = append(rows, row); return nil }); err != nil {
		t.Fatal(err)
	}
	if rows[0].Values["session_id"] != "SESSION_PRIVATE" || rows[0].Values["original_model_group"] != "ORIGINAL_PRIVATE" || rows[0].Values["spend"] != "0.125" {
		t.Fatalf("canonical mapping mismatch: %+v", rows[0])
	}
	if rows[1].Values["status"] != "failure" || rows[1].Values["prompt_tokens"] != "" || rows[1].Values["spend"] != "" {
		t.Fatalf("stream error/unknown usage changed: %+v", rows[1])
	}
	if rows[2].Values["status"] != "" || rows[2].Values["session_id"] != "" {
		t.Fatal("unknown status or wrong-shaped identity invented")
	}
	after, err := os.ReadFile(path)
	if err != nil || sha256.Sum256(before) != sha256.Sum256(after) {
		t.Fatal("source database changed")
	}
	for name, mode := range map[string]os.FileMode{o.Directory: 0700, r.SpendPath: 0600} {
		info, err := os.Stat(name)
		if err != nil || info.Mode().Perm() != mode {
			t.Fatal("export permissions", err)
		}
	}
}

func TestGatewaySQLiteRejectsViewsSymlinksAndMissingFiles(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	cmd := process.Command("sqlite3", path, "ALTER TABLE request_logs RENAME TO private_rows; CREATE VIEW request_logs AS SELECT * FROM private_rows;")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	for _, source := range []string{path, path + "-missing"} {
		if _, err := Export(context.Background(), gatewayOptions(t, source)); err == nil {
			t.Fatal("unsafe source accepted")
		}
	}
	link := path + "-link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Export(context.Background(), gatewayOptions(t, link)); err == nil {
		t.Fatal("symlink accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Export(ctx, gatewayOptions(t, path)); !errors.Is(err, exportdata.ErrInterrupted) {
		t.Fatalf("cancellation: %v", err)
	}
}

func TestGatewayProfilesShareCredentialsAndTLS(t *testing.T) {
	profile, err := profileFor("agentgateway")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(credentialEnv, "postgres://LITELLM_SECRET")
	t.Setenv(profile.env, "postgres://GATEWAY_SECRET")
	if value, err := sourceCredentials("", profile.env); err != nil || value != "postgres://GATEWAY_SECRET" {
		t.Fatal("source credential environment was not isolated")
	}
	path := filepath.Join(t.TempDir(), "url")
	if err := os.WriteFile(path, []byte("postgres://FILE_SECRET"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := sourceCredentials(path, profile.env); !errors.Is(err, exportdata.ErrCredentials) || strings.Contains(err.Error(), "SECRET") {
		t.Fatal("ambiguous credentials or leak")
	}
	for _, raw := range []string{"postgresql://u:SECRET@remote.example/db?sslmode=disable", "postgresql://u:SECRET@remote.example/db?sslmode=require"} {
		if _, err := connectionConfig(raw); !errors.Is(err, exportdata.ErrTransport) || strings.Contains(err.Error(), "SECRET") {
			t.Fatal("remote TLS policy changed")
		}
	}
	if _, err := connectionConfig("postgresql://u:SECRET@remote.example/db?sslmode=verify-full"); err != nil {
		t.Fatal(err)
	}
	for _, sqlite := range []bool{false, true} {
		q, err := gatewayQuery(gatewayOptions(t, ""), sqlite)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(q, "request_log_payloads") || strings.Contains(q, "SELECT *") || strings.Contains(q, "attributes_json AS") || strings.Contains(q, "error AS") || strings.Contains(q, "attempted_fallbacks") {
			t.Fatal("unsafe source projection")
		}
		if strings.Count(q, "agentgateway.session") != 2 || strings.Count(q, "agw.ai.original_model") != 2 || strings.Count(q, "retry.attempt") != 2 {
			t.Fatal("attribute allowlist changed")
		}
	}
}

func copyNativeSQLite(t *testing.T, env string) string {
	t.Helper()
	source := os.Getenv(env)
	if source == "" {
		t.Skip("native SQLite evidence not configured")
	}
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(parent, "requests.db")
	originals := map[string][32]byte{}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(source + suffix)
		if os.IsNotExist(err) && suffix != "" {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		originals[suffix] = sha256.Sum256(b)
		if err := os.WriteFile(copyPath+suffix, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for suffix, want := range originals {
			b, err := os.ReadFile(source + suffix)
			if err != nil || sha256.Sum256(b) != want {
				t.Error("original evidence changed")
			}
		}
	})
	// VACUUM INTO produces a consistent standalone snapshot, including live WAL.
	snapshot := filepath.Join(parent, "snapshot.db")
	if output, err := process.Command("sqlite3", "-readonly", copyPath, "VACUUM main INTO '"+strings.ReplaceAll(snapshot, "'", "''")+"';").CombinedOutput(); err != nil {
		t.Fatalf("snapshot native copy: %v %s", err, output)
	}
	return snapshot
}

func TestGatewayNativeSQLiteCopy(t *testing.T) {
	withoutGatewayEnvironment(t)
	copyPath := copyNativeSQLite(t, "FLEETDIFF_AGENTGATEWAY_NATIVE_SQLITE")
	o := gatewayOptions(t, copyPath)
	o.Start = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	o.End = o.Start.AddDate(0, 0, 1)
	r, err := Export(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 5 {
		t.Fatalf("native row count %d, expected five requests not eight sends", r.Rows)
	}
	failed, missing, sessions := 0, 0, 0
	if err := spend.ReadRouting(r.SpendPath, func(row spend.Row) error {
		if row.Values["status"] == "failure" {
			failed++
		}
		if row.Values["total_tokens"] == "" {
			missing++
		}
		if row.Values["session_id"] != "" {
			sessions++
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if failed != 1 || missing != 1 || sessions != 5 {
		t.Fatalf("native mapping: failed=%d missing=%d sessions=%d", failed, missing, sessions)
	}
	t.Log("native copy: 5 request rows, 1 failed cut stream, 1 missing usage, 5 mapped sessions; originals unchanged")
}

func TestGatewayNativeInclusiveCacheNormalization(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := copyNativeSQLite(t, "FLEETDIFF_AGENTGATEWAY_CACHE_SQLITE")
	o := gatewayOptions(t, path)
	o.Start = time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	o.End = o.Start.AddDate(0, 0, 1)
	r, err := Export(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	openai, anthropic, total := 0, 0, 0
	if err := spend.Read(r.SpendPath, func(row spend.Row) error {
		v := row.Values
		if v["status"] != "success" || v["spend"] != "" || v["output_tokens"] != "" {
			t.Fatal("native status/missing-price mapping changed")
		}
		if v["completion_tokens"] != "3" || v["cache_read_input_tokens"] != "5" {
			t.Fatal("native component changed")
		}
		switch v["custom_llm_provider"] {
		case "openai":
			openai++
			if v["prompt_tokens"] != "11" || v["total_tokens"] != "14" || v["cache_write_input_tokens"] != "" || v["reasoning_output_tokens"] != "1" {
				t.Fatal("OpenAI inclusive counts or absent creation changed")
			}
		case "anthropic":
			anthropic++
			if v["prompt_tokens"] != "18" || v["total_tokens"] != "21" || v["cache_write_input_tokens"] != "2" || v["reasoning_output_tokens"] != "" {
				t.Fatal("Messages inclusive counts changed")
			}
		default:
			t.Fatal("unexpected native provider")
		}
		n, err := strconv.Atoi(v["total_tokens"])
		if err != nil {
			t.Fatal(err)
		}
		total += n
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if r.Rows != 6 || openai != 4 || anthropic != 2 || total != 98 {
		t.Fatalf("native normalized rows=%d openai=%d anthropic=%d tokens=%d", r.Rows, openai, anthropic, total)
	}
	review, err := spend.ReviewSessions(r.SpendPath, spend.SessionOptions{Period: "2026-12-22", Now: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), Top: 10})
	if err != nil {
		t.Fatal(err)
	}
	if review.RecordedTokens != 98 || review.Quality.TotalMismatch != 0 || review.Quality.SpendMissing != 6 {
		t.Fatalf("shared pipeline changed inclusive usage or missing prices: %+v", review.Quality)
	}
	t.Log("native six cases: 98 total tokens, inclusive counts unchanged; six recorded costs missing, not zero")
}

func TestGatewaySQLiteExactHalfOpenTimestamp(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	o := gatewayOptions(t, path)
	o.Start = time.Date(2026, 10, 7, 1, 0, 0, 1000, time.UTC)
	o.End = o.Start.Add(time.Nanosecond)
	r, err := Export(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 1 {
		t.Fatalf("sub-millisecond start excluded: %d", r.Rows)
	}
	o.Directory = privateOutputPath(t)
	o.End = o.Start
	o.Start = o.Start.Add(-time.Nanosecond)
	r, err = Export(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rows != 0 {
		t.Fatalf("exclusive end included: %d", r.Rows)
	}
}

func gatewaySQLiteWrapper(t *testing.T, script string) string {
	t.Helper()
	real, err := process.LookPath("sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "sqlite3"), []byte("#!/bin/sh\nset -eu\n"+script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	return real
}

func gatewaySQLiteRows(t *testing.T, path string) map[string]map[string]string {
	t.Helper()
	r, err := Export(context.Background(), gatewayOptions(t, path))
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]map[string]string{}
	if err := spend.ReadRouting(r.SpendPath, func(row spend.Row) error {
		rows[row.Values["request_id"]] = row.Values
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestGatewaySQLiteSourceIdentityABA(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	alternate, saved := path+".alternate", path+".held"
	if err := os.WriteFile(alternate, before, 0600); err != nil {
		t.Fatal(err)
	}
	if err := process.Command("sqlite3", alternate, "UPDATE request_logs SET input_tokens=777,total_tokens=780 WHERE id='first';").Run(); err != nil {
		t.Fatal(err)
	}
	real, err := process.LookPath("sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	// Coordinate a real SQLite open between rebinding and restoring the name.
	gatewaySQLiteWrapper(t, fmt.Sprintf("/bin/mv %q %q\n/bin/mv %q %q\ntrap '/bin/mv %q %q; /bin/mv %q %q' EXIT\n%q \"$@\"\n", path, saved, alternate, path, path, alternate, saved, path, real))
	rows := gatewaySQLiteRows(t, path)
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatal("source was not restored")
	}
	if rows["first"]["prompt_tokens"] != "11" {
		t.Fatalf("rebound source read: got %s, want original 11", rows["first"]["prompt_tokens"])
	}
	t.Log("A->B->A real SQLite export read the held original, not replacement 777")
}

func TestGatewaySQLiteNumericRoundTrip(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy15=%t", legacy), func(t *testing.T) {
			withoutGatewayEnvironment(t)
			path := sqliteFixture(t)
			real, err := process.LookPath("sqlite3")
			if err != nil {
				t.Fatal(err)
			}
			if legacy {
				if err := process.Command(real, ":memory:", ".dbconfig fp_digits 15").Run(); err != nil {
					t.Skip("this CLI predates the optional legacy-format emulation; default mode is tested")
				}
				gatewaySQLiteWrapper(t, "{ printf '.dbconfig fp_digits 15\\n'; /bin/cat; } | "+strconv.Quote(real)+" \"$@\" | /usr/bin/sed '1d'\n")
			}
			for _, want := range []float64{0, 0.30000000000000004, math.Nextafter(1, 2), 1.2345678901234567e-20, math.SmallestNonzeroFloat64, math.MaxFloat64} {
				cost := strconv.FormatFloat(want, 'g', -1, 64)
				if err := process.Command(real, path, "UPDATE request_logs SET input_tokens=9007199254740993,total_tokens=9007199254740996,cost="+cost+" WHERE id='first';").Run(); err != nil {
					t.Fatal(err)
				}
				rows := gatewaySQLiteRows(t, path)
				row := rows["first"]
				got, err := strconv.ParseFloat(row["spend"], 64)
				if err != nil || math.Float64bits(got) != math.Float64bits(want) {
					t.Fatalf("cost round trip: got %q (%v), want %s", row["spend"], err, cost)
				}
				if row["prompt_tokens"] != "9007199254740993" || row["total_tokens"] != "9007199254740996" || rows["cut"]["spend"] != "" {
					t.Fatal("integer precision or NULL cost changed")
				}
			}
			t.Log("difficult REAL values, NULL cost and >2^53 integer tokens preserved")
		})
	}
	o := gatewayOptions(t, "")
	q, err := gatewayQuery(o, false)
	if err != nil || !strings.Contains(q, "ELSE cost END AS spend") || strings.Contains(q, "printf(") {
		t.Fatal("PostgreSQL cost projection changed")
	}
	for _, invalid := range []string{"'not-a-number'", "X'3132'"} {
		t.Run("invalid="+invalid, func(t *testing.T) {
			withoutGatewayEnvironment(t)
			path := sqliteFixture(t)
			if err := process.Command("sqlite3", path, "UPDATE request_logs SET cost="+invalid+" WHERE id='first';").Run(); err != nil {
				t.Fatal(err)
			}
			o := gatewayOptions(t, path)
			if _, err := Export(context.Background(), o); !errors.Is(err, exportdata.ErrDatabase) {
				t.Fatalf("invalid cost was coerced to a number: %v", err)
			}
			if _, err := os.Stat(o.Directory); !os.IsNotExist(err) {
				t.Fatal("invalid cost published output")
			}
		})
	}
}

func TestGatewaySQLiteLegacyLimitPreamble(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	real, err := process.LookPath("sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	output, err := process.Command(real, ":memory:", ".limit length 1048576").Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(output) == 0 {
		gatewaySQLiteWrapper(t, "printf '%20s %s\\n' length 1048576\nexec "+strconv.Quote(real)+" \"$@\"\n")
	}
	rows := gatewaySQLiteRows(t, path)
	if len(rows) != 3 || rows["first"]["prompt_tokens"] != "11" {
		t.Fatal("CLI limit status changed or hid request rows")
	}
}

func TestGatewaySQLiteStandaloneSnapshotOnly(t *testing.T) {
	for _, kind := range []string{"wal-mode", "-wal", "-shm", "-journal", "oversize"} {
		t.Run(kind, func(t *testing.T) {
			withoutGatewayEnvironment(t)
			path := sqliteFixture(t)
			switch kind {
			case "wal-mode":
				if err := process.Command("sqlite3", path, "PRAGMA journal_mode=WAL;").Run(); err != nil {
					t.Fatal(err)
				}
			case "oversize":
				if err := os.Truncate(path, (256<<20)+1); err != nil {
					t.Fatal(err)
				}
			default:
				if err := os.WriteFile(path+kind, nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			o := gatewayOptions(t, path)
			if _, err := Export(context.Background(), o); err == nil {
				t.Fatal("non-standalone snapshot accepted")
			}
			if _, err := os.Stat(o.Directory); !os.IsNotExist(err) {
				t.Fatal("failed export published output")
			}
		})
	}
}

func TestGatewaySQLiteSnapshotReadOnly(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	real, err := process.LookPath("sqlite3")
	if err != nil {
		t.Fatal(err)
	}
	// Inject a write after the export's query_only/BEGIN, on the actual connection.
	gatewaySQLiteWrapper(t, "/usr/bin/sed 's/BEGIN;/BEGIN; DELETE FROM main.request_logs;/' | "+strconv.Quote(real)+" \"$@\"\n")
	o := gatewayOptions(t, path)
	if _, err := Export(context.Background(), o); !errors.Is(err, exportdata.ErrDatabase) {
		t.Fatalf("query_only did not reject write: %v", err)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(before) != string(after) {
		t.Fatal("snapshot source changed")
	}
	if _, err := os.Stat(o.Directory); !os.IsNotExist(err) {
		t.Fatal("write attempt published output")
	}
}

func TestGatewaySourceErrorMessages(t *testing.T) {
	t.Setenv("FLEETDIFF_AGENTGATEWAY_DATABASE_URL", "")
	o := gatewayOptions(t, "")
	_, err := Export(context.Background(), o)
	if !errors.Is(err, exportdata.ErrCredentials) || strings.Contains(err.Error(), "LITELLM") || !strings.Contains(err.Error(), "FLEETDIFF_AGENTGATEWAY_DATABASE_URL") {
		t.Fatalf("wrong source credential remediation: %v", err)
	}
}

func TestGatewaySQLiteSnapshotIncludesCommittedWAL(t *testing.T) {
	withoutGatewayEnvironment(t)
	path := sqliteFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	writer := process.CommandContext(ctx, "sqlite3", "-batch", "-bail", path)
	in, err := writer.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := writer.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cancel(); writer.Wait() })
	if _, err := fmt.Fprint(in, "PRAGMA journal_mode=WAL;\nPRAGMA wal_autocheckpoint=0;\nUPDATE request_logs SET input_tokens=23,total_tokens=26 WHERE id='first';\nSELECT 'ready';\n"); err != nil {
		t.Fatal(err)
	}
	scanner := bufio.NewScanner(out)
	ready := false
	for scanner.Scan() {
		if scanner.Text() == "ready" {
			ready = true
			break
		}
	}
	if info, err := os.Stat(path + "-wal"); !ready || err != nil || info.Size() <= 32 {
		t.Fatal("writer did not commit into live WAL")
	}
	if _, err := Export(ctx, gatewayOptions(t, path)); !errors.Is(err, exportdata.ErrSQLiteSnapshot) {
		t.Fatalf("live WAL source not refused: %v", err)
	}
	snapshot := path + ".snapshot"
	if output, err := process.CommandContext(ctx, "sqlite3", "-readonly", path, "VACUUM main INTO '"+strings.ReplaceAll(snapshot, "'", "''")+"';").CombinedOutput(); err != nil {
		t.Fatalf("snapshot from live WAL: %v %s", err, output)
	}
	if got := gatewaySQLiteRows(t, snapshot)["first"]["prompt_tokens"]; got != "23" {
		t.Fatalf("committed WAL row lost: got %s, want 23", got)
	}
	t.Log("live WAL refused; SQLite snapshot preserved the committed WAL-only row")
}
