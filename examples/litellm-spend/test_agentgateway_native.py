# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Real v1.8.1 writer + loopback mock provider; never insert native request rows.

FLEETDIFF_AGENTGATEWAY_NATIVE=1 enables BOTH database tests and makes missing
runtime/binaries fatal. CI saves raw native rows, client/provider observations,
and canonical exports under FLEETDIFF_AGENTGATEWAY_EVIDENCE, including on failure.
"""
from contextlib import closing, contextmanager
from datetime import datetime, timedelta, timezone
import csv
import hashlib
import http.client
import http.server
import io
import json
import os
from pathlib import Path
import shutil
import signal
import socket
import sqlite3
import struct
import subprocess
import threading
import time
import unittest
from unittest import mock

import test_spend as spend


ENABLED = os.environ.get("FLEETDIFF_AGENTGATEWAY_NATIVE") == "1"
GATEWAY_SHA256 = {
    "Linux": "69ed119d794b772eaeab84e7384043a8557c3b336c7a1988284ad682549bb191",
    "Darwin": "90351959e1d9ebf8f78eec915ea15100ef1d90eac2cbae5bb764e55aba5ce945",
}
CASES = ("finished", "stream-cut", "client-hangup", "refused400", "refused429",
         "refused500", "unknown-price")
USAGE = ("input_tokens", "output_tokens", "total_tokens")


def free_port():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return sock.getsockname()[1]


def save(path, value):
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n")


class Provider(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, *args):
        pass

    def do_POST(self):
        request = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
        case = request["messages"][0]["content"]
        observed = {"case": case, "model": request["model"], "chunks": 0,
                    "usage_sent": False, "peer_closed": False}
        self.server.observations.append(observed)
        if case.startswith("refused"):
            body = b'{"error":{"message":"synthetic refusal","type":"server_error"}}'
            self.send_response(int(case[-3:]))
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
            return
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Transfer-Encoding", "chunked")
        self.end_headers()
        chunk = {"id": "synthetic-stream", "object": "chat.completion.chunk",
                 "created": 1, "model": request["model"]}

        def send(value):
            data = ("data: " + (value if isinstance(value, str) else json.dumps(value)) + "\n\n").encode()
            self.wfile.write(b"%x\r\n" % len(data) + data + b"\r\n")
            self.wfile.flush()

        try:
            deadline = time.monotonic() + 15
            while True:
                send({**chunk, "choices": [{"index": 0, "delta": {"content": "a"},
                                           "finish_reason": None}]})
                observed["chunks"] += 1
                if case != "client-hangup" and observed["chunks"] == 3:
                    break
                if time.monotonic() > deadline:
                    observed["timeout"] = True
                    return
                time.sleep(.02)
            if case == "stream-cut":
                # Deliberately omit usage, [DONE], and the chunked terminator.
                observed["upstream_cut"] = True
                self.close_connection = True
                return
            send({**chunk, "choices": [], "usage": {
                "prompt_tokens": 5000, "completion_tokens": 700, "total_tokens": 5700}})
            observed["usage_sent"] = True
            send("[DONE]")
            self.wfile.write(b"0\r\n\r\n")
            self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            observed["peer_closed"] = True
            if case == "client-hangup":
                self.server.hangup_closed.set()
        finally:
            self.close_connection = True


def request_case(port, case):
    body = json.dumps({"model": "private-unpriced-model" if case == "unknown-price" else "gpt-4o",
                       "messages": [{"role": "user", "content": case}], "stream": True,
                       "stream_options": {"include_usage": True}}).encode()
    headers = {"Content-Type": "application/json", "agent-session-id": case}
    if case == "client-hangup":
        # Reset only after receiving a real response body. The provider keeps
        # streaming until gateway cancellation closes its upstream connection.
        with socket.create_connection(("127.0.0.1", port), timeout=10) as sock:
            wire = ("POST /v1/chat/completions HTTP/1.1\r\nHost: localhost\r\n" +
                    "".join(key + ": " + value + "\r\n" for key, value in headers.items()) +
                    f"Content-Length: {len(body)}\r\n\r\n").encode() + body
            sock.sendall(wire)
            received = b""
            while b"data: " not in received:
                data = sock.recv(4096)
                spend.require(data, "gateway closed before client hangup")
                received += data
            spend.require(received.startswith(b"HTTP/1.1 200"), "hangup did not start a 200 response")
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
        return {"case": case, "status": 200, "reset_after_body": True,
                "received_bytes": len(received)}
    with closing(http.client.HTTPConnection("127.0.0.1", port, timeout=10)) as connection:
        connection.request("POST", "/v1/chat/completions", body, headers)
        response = connection.getresponse()
        read_error = None
        try:
            data = response.read()
        except http.client.IncompleteRead as error:
            data, read_error = error.partial, "IncompleteRead"
        return {"case": case, "status": response.status, "read_error": read_error,
                "received_bytes": len(data)}


def capture(root, binary, database_url, read_rows):
    """Run the actual writer; persist observations before any field assertions."""
    port = free_port()
    server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Provider)
    server.daemon_threads = True
    server.observations = []
    server.hangup_closed = threading.Event()
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    config = {
        "config": {"adminAddr": "off", "statsAddr": "off", "readinessAddr": "off",
                   "session": {"key": "disabled"}, "connectionTerminationDeadline": "1s",
                   "logging": {"database": {"url": database_url}},
                   "standardAttributes": {"session": 'request.headers["agent-session-id"]'}},
        "frontendPolicies": {"accessLog": {"database": {"llm": "metadata"}}},
        "gateways": {"default": {"port": port, "bindAddress": "127.0.0.1"}},
        "routes": [{"backends": [{"ai": {
            "name": "mock", "provider": {"openAI": {}},
            "hostOverride": f"127.0.0.1:{server.server_port}",
            "pathOverride": "/v1/chat/completions"}}]}],
    }
    save(root / "config.json", config)
    clients = []
    try:
        with (root / "gateway.log").open("wb") as log:
            process = subprocess.Popen([str(binary), "-f", str(root / "config.json")],
                cwd=root, stdout=log, stderr=log,
                env={**os.environ, "TOKIO_WORKER_THREADS": "1", "RUST_LOG": "warn"})
            try:
                deadline = time.monotonic() + 15
                while True:
                    spend.require(process.poll() is None, "native gateway exited; inspect gateway.log")
                    try:
                        with socket.create_connection(("127.0.0.1", port), timeout=.2):
                            break
                    except OSError:
                        spend.require(time.monotonic() < deadline, "native gateway startup timed out")
                        time.sleep(.05)
                for case in CASES:
                    clients.append(request_case(port, case))
                deadline = time.monotonic() + 20
                while True:
                    rows = read_rows()
                    save(root / "native-records.json", rows)
                    if len(rows) == len(CASES):
                        break
                    spend.require(time.monotonic() < deadline,
                                  "native writer did not persist every case; inspect native-records.json")
                    time.sleep(.1)
                spend.require(server.hangup_closed.wait(timeout=5),
                              "client hangup did not cancel the live upstream")
            finally:
                if process.poll() is None:
                    process.send_signal(signal.SIGTERM)
                try:
                    process.wait(timeout=8)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait()
                    raise AssertionError("native gateway did not stop cleanly") from None
    finally:
        server.shutdown()
        server.server_close()
        thread.join(timeout=2)
        save(root / "client-observations.json", clients)
        save(root / "provider-observations.json", server.observations)
    return rows, clients, server.observations


@contextmanager
def postgres_database():
    # Reuse pinned DB lifecycle, readiness/version checks, and scoped cleanup.
    # Only the test socket is exposed, on an ephemeral loopback-only host port.
    original = spend.docker

    def published(*args, **kwargs):
        if args and args[0] == "run":
            args = tuple("--network=bridge" if arg == "--network=none" else
                         "listen_addresses=*" if arg == "listen_addresses=" else arg for arg in args)
            index = args.index(spend.PINS["postgres"])
            args = (*args[:index], "--publish", "127.0.0.1::5432", *args[index:])
        return original(*args, **kwargs)

    with mock.patch.object(spend, "docker", side_effect=published):
        with spend.database() as database:
            mapping = json.loads(original("inspect", database))[0]["NetworkSettings"]["Ports"]["5432/tcp"]
            spend.require(len(mapping) == 1 and mapping[0]["HostIp"] == "127.0.0.1",
                          "native Postgres must bind only loopback")
            yield database, mapping[0]["HostPort"]


class NativeHarnessContractTests(unittest.TestCase):
    def test_enabled_lane_fails_when_runtime_is_missing(self):
        with mock.patch("platform.system", return_value="Linux"), \
             mock.patch("platform.machine", return_value="x86_64"), \
             mock.patch.object(shutil, "which", return_value=None):
            with self.assertRaisesRegex(AssertionError, "enabled native lane requires sqlite3"):
                GatewayNativeTests.setUpClass()

    def test_hosted_pin_and_mandatory_source_and_package_hooks(self):
        root = Path(__file__).resolve().parents[2]
        script = (root / "scripts/check-agentgateway-native.sh").read_text()
        self.assertIn(GATEWAY_SHA256["Linux"], script)
        self.assertIn(spend.PINS["postgres"], script)
        self.assertIn("export FLEETDIFF_AGENTGATEWAY_NATIVE=1", script)
        self.assertNotIn("continue-on-error", script)
        for name in ("ci.yml", "release.yml"):
            workflow = (root / ".github/workflows" / name).read_text()
            self.assertIn("run: sh scripts/check-agentgateway-native.sh", workflow)
            self.assertIn("agentgateway-native-evidence", workflow)
        public = (root / ".github/workflows/public-install.yml").read_text()
        self.assertIn("if: hashFiles('source/scripts/check-agentgateway-native.sh') != ''", public)
        self.assertIn("steps.native-evidence.outputs.present == 'true'", public)


@unittest.skipUnless(ENABLED, "set FLEETDIFF_AGENTGATEWAY_NATIVE=1 for both real native writers")
class GatewayNativeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        import platform
        spend.require(platform.system() == "Linux" and platform.machine() == "x86_64",
                      "both-DB native lane requires Linux amd64")
        for command in ("sqlite3", "docker"):
            spend.require(shutil.which(command), "enabled native lane requires " + command)
        cls.binary = Path(os.environ.get("FLEETDIFF_AGENTGATEWAY_BIN", "missing-agentgateway")).resolve(strict=True)
        cls.cli = Path(os.environ.get("FLEETDIFF_RELEASE_BINARY") or
                       os.environ.get("FLEETDIFF_BIN", "missing-fleetdiff")).resolve(strict=True)
        spend.require(os.access(cls.binary, os.X_OK) and os.access(cls.cli, os.X_OK),
                      "enabled native lane requires executable gateway and fleetdiff binaries")
        with cls.binary.open("rb") as source:
            digest = hashlib.file_digest(source, "sha256").hexdigest()
        spend.require(digest == GATEWAY_SHA256["Linux"], "native v1.8.1 binary checksum differs")
        version = spend.run([str(cls.binary), "--version"])
        spend.require(version.returncode == 0 and b"1.8.1" in version.stdout, "native gateway version differs")
        evidence = os.environ.get("FLEETDIFF_AGENTGATEWAY_EVIDENCE")
        spend.require(evidence, "enabled native lane requires an evidence directory")
        cls.evidence = Path(evidence).resolve()
        cls.evidence.mkdir(parents=True, exist_ok=True)
        save(cls.evidence / "runtime.json", {"version": version.stdout.decode().strip(),
             "sha256": digest, "postgres_image": spend.PINS["postgres"], "fleetdiff": str(cls.cli)})
        spend.docker("image", "inspect", spend.PINS["postgres"])

    def assert_records(self, rows, clients, providers, exported):
        self.assertEqual(len(rows), len(CASES))
        by_case = {}
        for row in rows:
            attributes = row["attributes_json"]
            if isinstance(attributes, str):
                attributes = json.loads(attributes)
            by_case[attributes["agentgateway.session"]] = row
        self.assertEqual(set(by_case), set(CASES))
        self.assertEqual([item["case"] for item in providers], list(CASES))
        self.assertEqual([item["status"] for item in clients], [200, 200, 200, 400, 429, 500, 200])
        provider = {item["case"]: item for item in providers}
        self.assertTrue(provider["stream-cut"]["upstream_cut"])
        self.assertTrue(provider["client-hangup"]["peer_closed"], "client reset must cancel upstream")
        self.assertFalse(provider["client-hangup"].get("timeout", False))
        self.assertFalse(provider["client-hangup"]["usage_sent"])
        self.assertEqual(provider["stream-cut"]["chunks"], 3)
        for case, row in by_case.items():
            result = exported[row["id"]]
            with self.subTest(case=case):
                self.assertEqual(result["session_id"], case)
                self.assertEqual(result["status"], "success" if case in ("finished", "unknown-price", "client-hangup") else "failure")
                if case == "stream-cut":
                    self.assertEqual(row["http_status"], 200)
                    self.assertEqual(row["error"], "response body failed: error reading a body from connection")
                    self.assertEqual([row[field] for field in USAGE], [None] * 3)
                    self.assertEqual(row["cost"], 0)
                    self.assertIn(result["spend"], (None, ""))
                elif case == "client-hangup":
                    # Observed on the released v1.8.1 writer, not inferred from
                    # the reset: it records no error. The narrow rule must not
                    # fabricate one or turn this row's zero into unknown cost.
                    self.assertEqual(row["http_status"], 200)
                    self.assertIsNone(row["error"])
                    self.assertEqual([row[field] for field in USAGE], [None] * 3)
                    self.assertEqual(row["cost"], 0)
                    self.assertEqual(float(result["spend"]), 0)
                elif case.startswith("refused"):
                    self.assertEqual(row["http_status"], int(case[-3:]))
                    self.assertIsNone(row["error"])
                    self.assertEqual([row[field] for field in USAGE], [None] * 3)
                    self.assertEqual(row["cost"], 0)
                    self.assertEqual(float(result["spend"]), 0)
                else:
                    self.assertIsNone(row["error"])
                    self.assertEqual([row[field] for field in USAGE], [5000, 700, 5700])
                    if case == "unknown-price":
                        self.assertIsNone(row["cost"])
                        self.assertIn(result["spend"], (None, ""))
                    else:
                        self.assertAlmostEqual(row["cost"], .0195, places=12)
                        self.assertAlmostEqual(float(result["spend"]), row["cost"], places=16)
                for native_field, canonical in zip(USAGE, ("prompt_tokens", "completion_tokens", "total_tokens")):
                    actual = result[canonical]
                    self.assertEqual(None if actual in (None, "") else int(actual), row[native_field])

    def export(self, root, rows, *, snapshot=None, url=None, fmt="csv"):
        directory = root / ("export-" + fmt)
        start = datetime.now(timezone.utc).date() - timedelta(days=1)
        args = [str(self.cli), "export", "agentgateway", "--out", str(directory),
                "--from", str(start), "--to", datetime.now(timezone.utc).isoformat(), "--format", fmt]
        env = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(root)}
        if snapshot:
            args.extend(("--agentgateway-sqlite", str(snapshot)))
        else:
            env["FLEETDIFF_AGENTGATEWAY_DATABASE_URL"] = url
        result = spend.run(args, env=env)
        save(root / ("export-" + fmt + "-result.json"), {
            "command": args, "returncode": result.returncode,
            "stdout": result.stdout.decode(errors="replace"), "stderr": result.stderr.decode(errors="replace")})
        spend.require(result.returncode == 0, "native database export failed: " + result.stderr.decode(errors="replace"))
        text = (directory / ("spend." + fmt)).read_text()
        self.assertNotIn("synthetic refusal", text)
        for row in rows:
            if row["error"]:
                self.assertNotIn(row["error"], text)
        data = list(csv.DictReader(io.StringIO(text))) if fmt == "csv" else [json.loads(line) for line in text.splitlines()]
        self.assertEqual(len(data), len(CASES))
        return {row["request_id"]: row for row in data}

    def test_native_sqlite_cut_and_client_hangup(self):
        root = self.evidence / "sqlite"
        root.mkdir(mode=0o700)
        database = root / "requests.db"

        def read_rows():
            with closing(sqlite3.connect(database.as_uri() + "?mode=ro", uri=True)) as connection:
                connection.row_factory = sqlite3.Row
                return [dict(row) for row in connection.execute("SELECT * FROM request_logs ORDER BY started_at,id")]

        rows, clients, providers = capture(root, self.binary, str(database), read_rows)
        snapshot = root / "snapshot.db"
        with closing(sqlite3.connect(database)) as connection:
            connection.execute("VACUUM main INTO ?", (str(snapshot),))
        original = snapshot.read_bytes()
        self.assert_records(rows, clients, providers, self.export(root, rows, snapshot=snapshot))
        self.assertEqual(snapshot.read_bytes(), original)

    def test_native_postgres_cut_and_client_hangup(self):
        root = self.evidence / "postgres"
        root.mkdir(mode=0o700)
        with postgres_database() as (database, port):
            writer_url = f"postgres://postgres@127.0.0.1:{port}/fixture?sslmode=disable"

            def read_rows():
                data = spend.psql(database, "-At", "-c", "SELECT row_to_json(r) FROM request_logs r ORDER BY started_at,id")
                return [json.loads(line) for line in data.splitlines()]

            rows, clients, providers = capture(root, self.binary, writer_url, read_rows)
            spend.psql(database, data=b"""CREATE ROLE fixture_reader LOGIN;
                GRANT CONNECT ON DATABASE fixture TO fixture_reader;
                GRANT USAGE ON SCHEMA public TO fixture_reader;
                GRANT SELECT (id,started_at,completed_at,http_status,error,gen_ai_operation_name,
                  gen_ai_provider_name,gen_ai_request_model,gen_ai_response_model,input_tokens,
                  output_tokens,total_tokens,cost,agentgateway_user,agentgateway_group,attributes_json,
                  cache_read_input_tokens,cache_creation_input_tokens,reasoning_tokens)
                  ON request_logs TO fixture_reader;""")
            reader_url = writer_url.replace("postgres@", "fixture_reader@")
            for fmt in ("csv", "jsonl"):
                self.assert_records(rows, clients, providers, self.export(root, rows, url=reader_url, fmt=fmt))
            self.assertEqual(read_rows(), rows, "export must not change native records")


if __name__ == "__main__":
    unittest.main()
