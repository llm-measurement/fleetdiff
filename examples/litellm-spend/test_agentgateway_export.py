# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Linux-only real Postgres oracle, discovered by the existing pinned-image CI lane.

FLEETDIFF_SPEND_DOCKER=1 FLEETDIFF_LINUX_BIN=/absolute/linux/fleetdiff \
  python3 -B -m unittest discover -s examples/litellm-spend \
  -p test_agentgateway_export.py -v

No downloads or schema inference. Reuses the existing network-none, pinned
Postgres fixture and executable mount. Does not run an agentgateway/provider.
"""
import csv
import io
import json
import os
from pathlib import Path
import unittest

import test_native_export as native
import test_spend as spend


# Matches v1.8.1 postgres_migrations/0001 and /0002, including native nullability.
SCHEMA = """
CREATE TABLE request_logs (
 id TEXT PRIMARY KEY, started_at TIMESTAMPTZ NOT NULL,
 completed_at TIMESTAMPTZ NOT NULL, duration_ms BIGINT NOT NULL,
 trace_id TEXT, span_id TEXT, http_status INTEGER, error TEXT,
 gen_ai_operation_name TEXT, gen_ai_provider_name TEXT,
 gen_ai_request_model TEXT, gen_ai_response_model TEXT,
 input_tokens BIGINT, output_tokens BIGINT, total_tokens BIGINT,
 cost DOUBLE PRECISION, agentgateway_user TEXT, agentgateway_group TEXT,
 user_agent_name TEXT, has_payload BOOLEAN NOT NULL, attributes_json JSONB NOT NULL,
 cache_read_input_tokens BIGINT, cache_creation_input_tokens BIGINT,
 reasoning_tokens BIGINT, time_to_first_token_ms DOUBLE PRECISION,
 time_per_output_token_ms DOUBLE PRECISION);
CREATE TABLE request_log_payloads (
 log_id TEXT PRIMARY KEY REFERENCES request_logs(id) ON DELETE CASCADE,
 request_prompt_json JSONB, response_completion_json JSONB);
CREATE ROLE fixture_reader LOGIN;
GRANT CONNECT ON DATABASE fixture TO fixture_reader;
GRANT USAGE ON SCHEMA public TO fixture_reader;
GRANT SELECT (id,started_at,completed_at,http_status,error,gen_ai_operation_name,
 gen_ai_provider_name,gen_ai_request_model,gen_ai_response_model,input_tokens,
 output_tokens,total_tokens,cost,agentgateway_user,agentgateway_group,attributes_json,
 cache_read_input_tokens,cache_creation_input_tokens,reasoning_tokens)
 ON request_logs TO fixture_reader;
ALTER ROLE fixture_reader SET default_transaction_read_only=off;
ALTER ROLE fixture_reader SET default_transaction_isolation='read committed';
ALTER ROLE fixture_reader SET timezone='Pacific/Honolulu';
INSERT INTO request_logs (id,started_at,completed_at,duration_ms,http_status,error,
 gen_ai_operation_name,gen_ai_provider_name,gen_ai_request_model,gen_ai_response_model,
 input_tokens,output_tokens,total_tokens,cost,agentgateway_user,agentgateway_group,
 has_payload,attributes_json,cache_read_input_tokens,cache_creation_input_tokens,reasoning_tokens)
SELECT id,at,at+interval '1 second',1000,200,error,'chat',provider,
 'SENTINEL_SELECTED',model,input,3,total,cost,'SENTINEL_USER','SENTINEL_TEAM',true,
 jsonb_build_object('agentgateway.session','SENTINEL_SESSION',
 'agw.ai.original_model','SENTINEL_ROUTE','retry.attempt',retry,
 'prompt',repeat('SENTINEL_PROMPT',20000)),5,cache_write,reason
FROM (VALUES
 ('first','2026-10-07T01:00:00.000001Z'::timestamptz,NULL::text,'openai','claude-sonnet-5-5',11::bigint,14::bigint,0.125::float8,0,NULL::bigint,1::bigint),
 ('messages','2026-10-08T01:00:00Z',NULL,'anthropic','claude-sonnet-5-5',18,21,NULL,0,2,NULL),
 ('retry','2026-10-08T02:00:00Z',NULL,'openai','claude-sonnet-5-5',11,14,0.25,2,NULL,1),
 ('cut','2026-10-08T03:00:00Z','SENTINEL_ERROR','openai','claude-sonnet-5-5',NULL,NULL,0,0,NULL,NULL),
 ('no-served','2026-10-08T04:00:00Z',NULL,'openai',NULL,11,14,NULL,0,NULL,1)
) AS fixture(id,at,error,provider,model,input,total,cost,retry,cache_write,reason);
UPDATE request_logs SET output_tokens=NULL WHERE id='cut';
INSERT INTO request_log_payloads SELECT id,jsonb_build_object('payload','SENTINEL_PAYLOAD'),NULL FROM request_logs;
"""


@unittest.skipUnless(spend.DOCKER and native.LINUX_BIN,
                     "set FLEETDIFF_SPEND_DOCKER=1 and FLEETDIFF_LINUX_BIN")
class GatewayPostgresTests(unittest.TestCase):
    # Compose tested process synchronization/cleanup without inheriting its tests.
    destination = native.NativeExportTests.destination
    lock_gate = native.NativeExportTests.lock_gate
    active_export = native.NativeExportTests.active_export
    wait_blocked = native.NativeExportTests.wait_blocked

    @classmethod
    def setUpClass(cls):
        binary = Path(native.LINUX_BIN).resolve(strict=True)
        with binary.open("rb") as source:
            spend.require(source.read(4) == b"\x7fELF" and os.access(binary, os.X_OK),
                          "requires an executable Linux binary")
        inspected = json.loads(spend.docker("image", "inspect", spend.PINS["postgres"]))
        spend.require(any(ref.endswith(spend.PINS["postgres"].split("@", 1)[1])
                          for ref in inspected[0].get("RepoDigests", [])),
                      "local Postgres image digest differs")
        context = native.native_database(binary)
        cls.db = context.__enter__()
        cls.addClassCleanup(context.__exit__, None, None, None)

    def setUp(self):
        spend.psql(self.db, data=b"""DROP SCHEMA public CASCADE; CREATE SCHEMA public;
          DO $$ BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname='fixture_reader')
          THEN DROP OWNED BY fixture_reader; DROP ROLE fixture_reader; END IF; END $$;""")
        spend.psql(self.db, data=SCHEMA.encode())
        self.parent = "/tmp/gateway-" + native.uuid.uuid4().hex
        spend.docker("exec", self.db, "mkdir", "-m", "700", self.parent)
        self.addCleanup(spend.docker, "exec", self.db, "rm", "-rf", self.parent)

    def command(self, directory, *, fmt="csv", pid_file=None, credential=None, url=native.URL):
        env = {"PATH": "/usr/bin:/bin", "HOME": self.parent,
               "PGHOST": "SENTINEL_HOST", "PGOPTIONS": "-c default_transaction_read_only=off"}
        if url is not None:
            env["FLEETDIFF_AGENTGATEWAY_DATABASE_URL"] = url
        args = ["/native/fleetdiff", "export", "agentgateway", "--out", directory,
                "--from", native.START, "--to", native.END, "--format", fmt,
                "--routing-details"]
        if credential:
            args.extend(("--database-url-file", credential))
        script, shell_args = 'umask 000; exec "$@"', []
        if pid_file:
            script = 'umask 000; printf "%s\\n" "$$" > "$1"; shift; exec "$@"'
            shell_args.append(pid_file)
        return ["docker", "exec", self.db, "env", "-i",
                *(key + "=" + value for key, value in env.items()),
                "sh", "-c", script, "gateway-export", *shell_args, *args]

    def exported(self, fmt="csv", **options):
        directory = self.destination()
        result = spend.run(self.command(directory, fmt=fmt, **options))
        spend.assert_private(result)
        spend.require(result.returncode == 0, "real Postgres gateway export failed")
        data = spend.docker("exec", self.db, "cat", directory + "/spend." + fmt)
        spend.require(not any(value in data for value in
                             (b"SENTINEL_PROMPT", b"SENTINEL_PAYLOAD", b"SENTINEL_ERROR")),
                      "content crossed the SQL projection boundary")
        modes = spend.docker("exec", self.db, "stat", "-c", "%a", directory,
                             directory + "/spend." + fmt).splitlines()
        spend.require(modes == [b"700", b"600"], "private export modes differ")
        return data

    def test_actual_schema_projection_nulls_and_private_credentials(self):
        csv_rows = list(csv.DictReader(io.StringIO(self.exported().decode())))
        json_rows = [json.loads(line) for line in self.exported("jsonl").splitlines()]
        spend.require(len(csv_rows) == len(json_rows) == 5,
                      "stored requests were expanded into invented provider sends")
        by_id = {row["request_id"]: row for row in csv_rows}
        spend.require(by_id["first"]["prompt_tokens"] == "11" and
                      by_id["messages"]["prompt_tokens"] == "18" and
                      by_id["messages"]["cache_write_input_tokens"] == "2",
                      "inclusive native counts were recomposed")
        spend.require(by_id["first"]["cache_write_input_tokens"] == "" and
                      by_id["cut"]["status"] == "failure" and
                      by_id["cut"]["spend"] == "" and
                      by_id["cut"]["total_tokens"] == "" and
                      by_id["no-served"]["model"] == "" and
                      "api_key" not in by_id["first"] and
                      "attempted_fallbacks" not in by_id["retry"],
                      "missing fields, HTTP-error precedence, or retry semantics changed")
        credential = self.parent + "/credential"
        native.private_file(self.db, credential, native.URL.encode())
        self.exported(credential=credential, url=None)
        spend.docker("exec", self.db, "chmod", "644", credential)
        result = spend.run(self.command(self.destination(), credential=credential, url=None))
        spend.assert_private(result)
        spend.require(result.returncode != 0 and not result.stdout,
                      "unsafe credential file was accepted")

    def test_interrupted_cost_predicate_csv_and_jsonl(self):
        cases = [
            (200, "'error'", "NULL,NULL,NULL", "0", None),
            (204, "''", "NULL,NULL,NULL", "0", None),
            (299, "'error'", "NULL,NULL,NULL", "0.125", None),
            (200, "'error'", "NULL,NULL,NULL", "NULL", None),
            (200, "NULL", "NULL,NULL,NULL", "0", None),
            (200, "NULL", "NULL,NULL,NULL", "0.125", None),
            *[(status, "'error'", "NULL,NULL,NULL", "0", 0)
              for status in (199, 300, 400, 429, 500, "NULL")],
            *[(200, error, usage, "0.125", 0.125)
              for error in ("'error'", "NULL")
              for usage in ("0,NULL,NULL", "NULL,0,NULL", "NULL,NULL,0")],
            (200, "'error'", "0,0,0", "0", 0),
            (200, "NULL", "5000,1,5001", "0.125", 0.125),
        ]
        cases = [("'chat'", *case) for case in cases]
        cases.extend((operation, 200, error, "NULL,NULL,NULL", "0", expected)
                     for operation, expected in (("'text_completion'", None), ("'responses'", None),
                         ("'messages'", None), ("'count_tokens'", 0), ("'embeddings'", 0),
                         ("'unknown'", 0), ("NULL", 0))
                     for error in ("NULL", "'error'"))
        for operation, status, error, usage, cost, expected in cases:
            with self.subTest(operation=operation, status=status, error=error, usage=usage, cost=cost):
                spend.psql(self.db, data=(f"UPDATE request_logs SET http_status={status},"
                    f"gen_ai_operation_name={operation},error={error},"
                    f"(input_tokens,output_tokens,total_tokens)=({usage}),"
                    f"cost={cost} WHERE id='cut';").encode())
                for fmt in ("csv", "jsonl"):
                    data = self.exported(fmt)
                    rows = (list(csv.DictReader(io.StringIO(data.decode()))) if fmt == "csv"
                            else [json.loads(line) for line in data.splitlines()])
                    row = next(row for row in rows if row["request_id"] == "cut")
                    actual = row["spend"]
                    self.assertEqual(None if actual in (None, "") else float(actual), expected)
                    expected_status = ("failure" if error != "NULL" or status in (400, 429, 500)
                                       else "success" if status in (200, 204, 299) else "")
                    self.assertEqual(row["status"], expected_status)

    def test_repeatable_read_read_only_snapshot_during_mutation(self):
        key = 730019
        spend.psql(self.db, data=f"""CREATE FUNCTION public.gateway_gate() RETURNS boolean
          LANGUAGE plpgsql VOLATILE AS $$ BEGIN
          IF current_setting('transaction_read_only') <> 'on' OR
             current_setting('transaction_isolation') <> 'repeatable read' THEN
             RAISE EXCEPTION 'SENTINEL_TRANSACTION'; END IF;
          PERFORM pg_catalog.pg_advisory_xact_lock_shared({key}); RETURN true; END $$;
          ALTER TABLE request_logs ENABLE ROW LEVEL SECURITY;
          CREATE POLICY gateway_gate ON request_logs FOR SELECT TO fixture_reader
          USING (public.gateway_gate());""".encode())
        directory = self.destination()
        with self.lock_gate(key):
            with self.active_export(directory) as (process, _):
                self.wait_blocked(key, process)
                spend.psql(self.db, data=b"UPDATE request_logs SET input_tokens=999;")
                native.scalar(self.db, f"""SELECT pg_terminate_backend(a.pid)
                  FROM pg_stat_activity a JOIN pg_locks l USING(pid)
                  WHERE l.locktype='advisory' AND l.objid={key}
                  AND l.granted AND a.usename='postgres'""")
                result = native.finish(process)
                spend.assert_private(result)
                spend.require(result.returncode == 0, "snapshot export failed")
        data = spend.docker("exec", self.db, "cat", directory + "/spend.csv")
        rows = list(csv.DictReader(io.StringIO(data.decode())))
        spend.require(len(rows) == 5 and all(row["prompt_tokens"] != "999" for row in rows),
                      "concurrent mutation crossed the repeatable-read snapshot")

    def test_actual_postgres_report_paths_and_missing_identity(self):
        two = ["--before-period", "2026-10-07", "--after-period", "2026-10-08"]
        cases = {
            "sessions-by-period": ["investigate", *two, "--group-by", "session"],
            "routing": ["investigate", *two, "--routing-audit"],
            "session-review": ["investigate", "--period", "2026-10-08", "--session-budget-usd", "1"],
            "what-if": ["what-if", "--period", "2026-10-08", "--from", "claude-sonnet-5-5",
                        "--to", "gpt-6.1-sol", "--fraction", "0.5"],
        }
        for name, args in cases.items():
            with self.subTest(path=name):
                result = spend.run(["docker", "exec", self.db, "env", "-i",
                                    "PATH=/usr/bin:/bin", "HOME=" + self.parent,
                                    "FLEETDIFF_AGENTGATEWAY_DATABASE_URL=" + native.URL,
                                    "/native/fleetdiff", *args, "--agentgateway-db", "--format", "json"])
                spend.assert_private(result)
                spend.require(result.returncode == 0, "real Postgres report path failed")
                report = json.loads(result.stdout)
                spend.require(report["source_metadata"]["source"] == "agentgateway-request-logs",
                              "source/cost basis missing")
                if name == "sessions-by-period":
                    spend.require(report["before"]["recorded_tokens"] == 14 and
                                  report["after"]["recorded_tokens"] == 49 and
                                  report["before"]["quality"]["missing_group_identity"] == 0,
                                  "inclusive totals or key-free session namespace changed")
                if name == "routing":
                    fields = report["routing_audit"]["coverage"]["after"]
                    spend.require(fields["selected_model"]["known_rows"] == 4 and
                                  fields["recorded_response_model"]["known_rows"] == 3 and
                                  fields["deployment_id"]["missing_rows"] == 4,
                                  "selected, recorded response, and deployment were conflated")
