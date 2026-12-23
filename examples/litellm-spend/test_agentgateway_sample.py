# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Tiny synthetic SQLite and documentation checks, plus opt-in real CLI regressions."""

from contextlib import closing
import csv
from decimal import Decimal
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import sqlite3
import sys
import tempfile
import unittest
from urllib.parse import unquote, urlsplit

from test_docs import anchors
import test_spend as spend


ROOT = Path(__file__).resolve().parents[2]
EXAMPLE = ROOT / "examples/agentgateway"
RELEASE_BINARY = os.environ.get("FLEETDIFF_RELEASE_BINARY")
CLI = RELEASE_BINARY or spend.CLI
# Ordered values pin every column, including NULLs and the exact binary64 costs.
ROWS_SHA256 = "efee971959e2b5cec8a085fe61352a1ebc66be549398fa5b39e5836ff4675caa"


class SampleFixtureTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        if (RELEASE_BINARY or os.environ.get("CI")) and not shutil.which("sqlite3"):
            raise AssertionError("hosted/release checks must provide sqlite3; skips do not qualify the sample")

    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="fleetdiff-agw-sample-")
        self.addCleanup(temporary.cleanup)
        # The reader rejects symlink parents, including the macOS temporary alias.
        self.root = Path(temporary.name).resolve()
        self.fixture = self.root / "requests.db"
        result = spend.run([sys.executable, "-B", str(EXAMPLE / "make_fixture.py"), str(self.fixture)])
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertEqual(result.stdout, b"")

    def snapshot(self, *, readonly=False):
        destination = self.root / "snapshot.db"
        command = ["sqlite3", *(["-readonly"] if readonly else []), str(self.fixture),
                   "VACUUM main INTO '" + str(destination).replace("'", "''") + "';"]
        result = spend.run(command)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertEqual(result.stdout, b"")
        self.assertFalse(any(Path(str(destination) + suffix).exists()
                             for suffix in ("-wal", "-shm", "-journal")))
        return destination

    def recorded_costs(self, snapshot):
        # SQLite versions can spell the same binary64 cost differently. Obtain
        # an independent per-row reference from the CLI that reads the fixture,
        # not from the importer or an aggregate rounded by the database.
        result = spend.run([
            "sqlite3", "-readonly", "-json", str(snapshot),
            "SELECT substr(started_at,1,10) AS day, printf('%!.17g',cost) AS cost "
            "FROM request_logs WHERE cost IS NOT NULL ORDER BY rowid;",
        ])
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        totals = {}
        for row in json.loads(result.stdout):
            totals[row["day"]] = totals.get(row["day"], Decimal(0)) + Decimal(row["cost"])
        return totals

    def test_exact_thirty_rows_nulls_and_retry_markers(self):
        with closing(sqlite3.connect(self.fixture)) as database:
            rows = database.execute("SELECT * FROM request_logs ORDER BY rowid").fetchall()
            self.assertEqual(database.execute(
                "SELECT name FROM sqlite_schema WHERE type='table'").fetchall(), [("request_logs",)])
        self.assertEqual(len(rows), 30)
        digest = hashlib.sha256(json.dumps(rows, separators=(",", ":")).encode()).hexdigest()
        self.assertEqual(digest, ROWS_SHA256)
        self.assertEqual([(row[0], json.loads(row[20])["retry.attempt"]) for row in rows
                          if "retry.attempt" in json.loads(row[20])], [("r15", 1), ("r19", 1), ("r23", 1)])
        self.assertEqual(rows[-1][6:8], (200, "stream ended early"))
        self.assertEqual(rows[-1][12:16], (None, None, None, None))
        self.assertEqual(sum(row[14] or 0 for row in rows[:10]), 10000)
        self.assertEqual(sum(row[14] or 0 for row in rows[10:]), 25000)

    def test_generator_refuses_existing_fixture_without_changing_it(self):
        original = self.fixture.read_bytes()
        result = spend.run([sys.executable, "-B", str(EXAMPLE / "make_fixture.py"), str(self.fixture)])
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(self.fixture.read_bytes(), original)

    @unittest.skipUnless(shutil.which("sqlite3"), "sqlite3 is required for the documented snapshot recipes")
    def test_stopped_wal_snapshot_without_readonly(self):
        with closing(sqlite3.connect(self.fixture)) as database:
            self.assertEqual(database.execute("PRAGMA journal_mode=WAL").fetchone(), ("wal",))
        self.assertFalse(Path(str(self.fixture) + "-wal").exists())
        self.assertFalse(Path(str(self.fixture) + "-shm").exists())
        snapshot = self.snapshot()
        with closing(sqlite3.connect(snapshot)) as database:
            self.assertEqual(database.execute("SELECT count(*) FROM request_logs").fetchone(), (30,))

    @unittest.skipUnless(shutil.which("sqlite3"), "sqlite3 is required for the documented snapshot recipes")
    def test_running_wal_readonly_snapshot_keeps_committed_data(self):
        with closing(sqlite3.connect(self.fixture)) as database:
            database.execute("PRAGMA journal_mode=WAL")
            database.execute("UPDATE request_logs SET cost=0.125 WHERE id='r1'")
            database.commit()
            self.assertGreater(Path(str(self.fixture) + "-wal").stat().st_size, 0)
            snapshot = self.snapshot(readonly=True)
            with closing(sqlite3.connect(snapshot)) as backup:
                self.assertEqual(backup.execute("SELECT cost FROM request_logs WHERE id='r1'").fetchone(),
                                 (0.125,))
                self.assertEqual(backup.execute("SELECT count(*) FROM request_logs").fetchone(), (30,))

    @unittest.skipUnless(CLI, "set FLEETDIFF_BIN or FLEETDIFF_RELEASE_BINARY")
    def test_readme_sample_commands_execute_unchanged(self):
        readme = (ROOT / "README.md").read_text().split("## Try One Example\n", 1)[1]
        script = re.search(r"```sh\n(.*?)```", readme, re.S).group(1)
        directory = self.root / "readme"
        generator = directory / "examples/agentgateway/make_fixture.py"
        generator.parent.mkdir(parents=True)
        shutil.copyfile(EXAMPLE / "make_fixture.py", generator)
        installed = directory / "fleetdiff-install/fleetdiff"
        installed.parent.mkdir()
        installed.symlink_to(Path(CLI).resolve(strict=True))
        environment = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(directory),
                       "PYTHONDONTWRITEBYTECODE": "1"}
        result = spend.run(["sh", "-eu", "-c", 'cd "$1"; ' + script, "sample", str(directory)],
                           env=environment)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertEqual(result.stderr, b"")
        self.assertEqual(result.stdout, (EXAMPLE / "expected-user.txt").read_bytes())

    @unittest.skipUnless(CLI, "set FLEETDIFF_BIN or FLEETDIFF_RELEASE_BINARY")
    def test_canonical_projection_keeps_retry_counts_and_nulls(self):
        snapshot = self.snapshot()
        destination = self.root / "projection"
        environment = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(self.root)}
        result = spend.run([
            CLI, "export", "agentgateway", "--agentgateway-sqlite", str(snapshot),
            "--out", str(destination), "--from", "2026-10-07", "--to", "2026-10-09", "--routing-details",
        ], env=environment)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertEqual(result.stderr, b"")
        with (destination / "spend.csv").open(newline="") as source:
            rows = list(csv.DictReader(source))
        self.assertEqual(len(rows), 30)
        self.assertEqual([(row["request_id"], row["gateway_retry_count"]) for row in rows
                          if row["gateway_retry_count"]], [("r15", "1"), ("r19", "1"), ("r23", "1")])
        cut = next(row for row in rows if row["request_id"] == "r30")
        self.assertEqual(cut["status"], "failure")
        for field in ("prompt_tokens", "completion_tokens", "total_tokens", "spend"):
            self.assertEqual(cut[field], "")
        self.assertNotIn("api_key", cut)
        self.assertNotIn("agent_id", cut)
        self.assertNotIn("attempted_fallbacks", cut)

    @unittest.skipUnless(CLI, "set FLEETDIFF_BIN or FLEETDIFF_RELEASE_BINARY")
    def test_user_report_matches_expected_output_and_json_accounting(self):
        snapshot = self.snapshot()
        recorded_costs = self.recorded_costs(snapshot)
        original = snapshot.read_bytes()
        command = [CLI, "investigate", "--agentgateway-sqlite", str(snapshot),
                   "--before-period", "2026-10-07", "--after-period", "2026-10-08", "--group-by", "user"]
        environment = {"PATH": os.environ.get("PATH", os.defpath), "HOME": str(self.root)}
        result = spend.run(command, env=environment)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertEqual(result.stderr, b"")
        self.assertEqual(result.stdout, (EXAMPLE / "expected-user.txt").read_bytes())
        result = spend.run([*command, "--format", "json"], env=environment)
        self.assertEqual(result.returncode, 0, result.stderr.decode())
        self.assertEqual(result.stderr, b"")
        report = json.loads(result.stdout)
        self.assertEqual((report["input_rows"], report["group_by"]), (30, "user"))
        for side, requests, tokens, cost, missing in (
                ("before", 10, 10000, "0.042", 0), ("after", 20, 25000, "0.0978", 1)):
            with self.subTest(period=side):
                window = report[side]
                self.assertEqual(window["logged_model_requests"], requests)
                self.assertEqual(window["recorded_tokens"], tokens)
                actual = Decimal(window["recorded_spend_usd"])
                self.assertEqual(actual, recorded_costs["2026-10-" + ("07" if side == "before" else "08")])
                self.assertLess(abs(actual - Decimal(cost)), Decimal("0.00000000000000001"))
                for field in ("missing_token_fields", "missing_recorded_spend", "failed_records"):
                    self.assertEqual(window["quality"][field], missing)
                self.assertEqual(window["quality"]["zero_only_origin_unknown"], 0)
        leading = report["rankings"]["tracked_movers"][0]
        self.assertEqual(leading["item"], "user-1")
        self.assertEqual(leading["delta"], {"lower": 15000, "upper": 15000})
        self.assertEqual(report["source_metadata"]["source"], "agentgateway-request-logs")
        spend.assert_private(result, paths=(snapshot,))
        self.assertNotRegex(result.stdout.decode(), r'"(?:ana|ben|chen|search|billing|s[1-6])"')
        self.assertEqual(snapshot.read_bytes(), original)
        self.assertFalse(any(Path(str(snapshot) + suffix).exists()
                             for suffix in ("-wal", "-shm", "-journal")))


class SampleDocumentationTests(unittest.TestCase):
    def test_demo_commands_and_selected_output(self):
        expected = (EXAMPLE / "expected-user.txt").read_text()
        for path in (ROOT / "README.md", EXAMPLE / "README.md"):
            with self.subTest(document=path):
                text = path.read_text()
                for phrase in ("v0.16.0", "make_fixture.py requests.db",
                               'sqlite3 requests.db "VACUUM main INTO',
                               "--agentgateway-sqlite snapshot.db", "--before-period 2026-10-07",
                               "--after-period 2026-10-08 --group-by user"):
                    self.assertIn(phrase, text)
                for selected in re.findall(r"```text\n(.*?)```", text, re.S):
                    self.assertTrue(all(line in expected.splitlines() for line in selected.splitlines()))

    def test_snapshot_trust_and_release_wording(self):
        guide = (ROOT / "docs/AGENTGATEWAY.md").read_text()
        for phrase in ("requires **fleetdiff v0.16.0**", "Copy while agentgateway is running",
                       'sqlite3 -readonly "$live_db"', 'sqlite3 "$live_db"',
                       "omit `-readonly`", "file (14)", "trusted preparer", "read-only contract"):
            self.assertIn(phrase, guide)
        for name in ("README.md", "docs/AGENTGATEWAY.md", "docs/ROUTING.md"):
            self.assertNotIn("unreleased", (ROOT / name).read_text().lower())

    def test_sample_document_links(self):
        for path in (EXAMPLE / "README.md", ROOT / "docs/AGENTGATEWAY.md"):
            for link in re.findall(r"\]\(([^)\s]+)\)", path.read_text()):
                parsed = urlsplit(link)
                if parsed.scheme:
                    continue
                target = (path.parent / unquote(parsed.path)).resolve() if parsed.path else path
                with self.subTest(document=path.name, link=link):
                    self.assertTrue(target.exists())
                    if parsed.fragment and target.suffix == ".md":
                        self.assertIn(unquote(parsed.fragment), anchors(target.read_text()))


if __name__ == "__main__":
    unittest.main()
