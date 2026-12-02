# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Actual SQL export on synthetic metadata, not native-writer qualification."""

import csv
import io
import json
import os
from pathlib import Path
import re
import unittest
from unittest import mock

import test_spend as spend

PAUSE_COLUMNS = ("cache_write_5m_input_tokens", "cache_write_1h_input_tokens")
DETAIL_KEYS = ("ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens")
PREFIX = "additional_usage_values,prompt_tokens_details,cache_creation_token_details,"
RAW_MARKERS = (b"SENTINEL_PAUSE_RAW", b"SENTINEL_PAUSE_OBJECT", b"SENTINEL_PAUSE_ARRAY",
               b"SENTINEL_PROMPT", b"SENTINEL_RESPONSE", b"SENTINEL_CODE", b"SENTINEL_PATH")


def nested_metadata(details):
    return {"additional_usage_values": {
        "cache_read_input_tokens": 100, "cache_creation_input_tokens": 400,
        "completion_tokens_details": {"reasoning_tokens": 0},
        "prompt_tokens_details": {"cache_creation_token_details": details}},
        "ignored_private_metadata": "SENTINEL_PAUSE_RAW"}


def synthetic_cases():
    """Expected SQL text values are explicit, independently of SQL path traversal."""
    cases = []
    for label, five, hour, expected in (
        ("five-only", 400, 0, ("400", "0")),
        ("hour-only", 0, 400, ("0", "400")),
        ("mixed", 100, 300, ("100", "300")),
        ("both-zero", 0, 0, ("0", "0")),
        ("partial-null", None, 400, (None, "400")),
        ("malformed-text", "not-an-integer", "1.0", ("not-an-integer", "1.0")),
        ("negative-fractional", -1, 1.25, ("-1", "1.25")),
        ("overflow", 9223372036854775808, 0, ("9223372036854775808", "0")),
        ("leaf-object", {"private": "SENTINEL_PAUSE_OBJECT"}, 400, (None, "400")),
        ("leaf-array", ["SENTINEL_PAUSE_ARRAY"], 0, (None, "0")),
        ("leaf-boolean", True, False, (None, None)),
    ):
        metadata = nested_metadata(dict(zip(DETAIL_KEYS, (five, hour), strict=True)))
        cases.append((label, metadata, expected))
    cases.extend((
        ("both-absent", nested_metadata({}), (None, None)),
        ("partial-absent", nested_metadata({DETAIL_KEYS[0]: 400}), ("400", None)),
        ("details-object-absent", {"additional_usage_values": {
            "prompt_tokens_details": {}}}, (None, None)),
        ("details-object-array", nested_metadata(["SENTINEL_PAUSE_ARRAY"]), (None, None)),
        ("details-object-scalar", nested_metadata(123), (None, None)),
        ("prompt-details-array", {"additional_usage_values": {
            "prompt_tokens_details": ["SENTINEL_PAUSE_ARRAY"]}}, (None, None)),
        ("additional-usage-array", {"additional_usage_values": ["SENTINEL_PAUSE_ARRAY"]},
         (None, None)),
        ("metadata-array", ["SENTINEL_PAUSE_ARRAY"], (None, None)),
        ("metadata-null", None, (None, None)),
    ))
    base = next(spend.rows(1))
    records, expected = [], {}
    for label, metadata, pair in cases:
        identity = "synthetic-pause-" + label
        row = dict(base, request_id=identity, prompt_tokens=1000, completion_tokens=20,
                   total_tokens=1020, metadata=metadata)
        records.append(row)
        expected[identity] = pair
    return records, expected


class CachePauseProjectionTests(unittest.TestCase):
    def test_sql_default_false_exact_two_scalar_paths_and_no_casts(self):
        sql = (spend.ROOT / "export.sql").read_text()
        self.assertRegex(sql, r"\\if :\{\?cache_pause_details\}\s*\\else\s*"
                              r"\\set cache_pause_details false\s*\\endif")
        fragment = sql.split("THEN $pause$", 1)[1].split("$pause$ ELSE", 1)[0]
        self.assertEqual(tuple(re.findall(r"\bAS\s+(\w+)", fragment)), PAUSE_COLUMNS)
        expected_paths = [PREFIX + key for key in DETAIL_KEYS]
        self.assertEqual(re.findall(r"metadata\s*#>>\s*'\{([^}]+)\}'", fragment),
                         expected_paths)
        self.assertEqual(re.findall(r"metadata\s*#>\s*'\{([^}]+)\}'", fragment),
                         expected_paths)
        self.assertEqual(fragment.count("jsonb_typeof("), 2)
        self.assertEqual(fragment.count("IN ('number', 'string')"), 2)
        for forbidden in ("::", "COALESCE", "SELECT *", "AS metadata", "row_to_json",
                          "jsonb_build_object"):
            self.assertNotIn(forbidden.lower(), fragment.lower())
        self.assertIn(":'detail_projection' || :'pause_projection' || :'routing_projection'",
                      sql)

    def test_export_helper_leaves_unset_or_passes_exact_boolean(self):
        def fake_docker(*arguments, **_kwargs):
            if arguments[2] == "ls":
                return b"spend.csv\n" if fake_docker.csv else b"spend.jsonl\n"
            if arguments[2] == "cat":
                return (b"request_id\nsynthetic\n" if fake_docker.csv
                        else b'{"request_id":"synthetic"}\n')
            fake_docker.csv = not getattr(fake_docker, "csv", False)
            return b""

        for selected in (None, False, True):
            with self.subTest(selected=selected):
                fake_docker.csv = False
                with (mock.patch.object(spend, "docker", side_effect=fake_docker),
                      mock.patch.object(spend, "psql", return_value=b"") as psql):
                    exports = spend.export_database("synthetic-container", cache_pauses=selected)
                self.assertEqual(set(exports), set(spend.FORMATS))
                self.assertEqual(psql.call_count, 2)
                for call in psql.call_args_list:
                    actual = [arg for arg in call.args
                              if isinstance(arg, str) and arg.startswith("cache_pause_details=")]
                    self.assertEqual(actual, [] if selected is None else
                                     ["cache_pause_details=" + str(selected).lower()])


@unittest.skipUnless(spend.DOCKER, "set FLEETDIFF_SPEND_DOCKER=1 for actual SQL on synthetic rows")
class CachePauseSQLDatabaseTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.records, cls.expected = synthetic_cases()
        context = spend.database()
        cls.db = context.__enter__()
        cls.addClassCleanup(context.__exit__, None, None, None)
        spend.seed_database(cls.db, cls.records)
        cls.exports = {(details, pauses): spend.export_database(
            cls.db, details=details, cache_pauses=pauses)
            for details in (None, False, True) for pauses in (None, False, True)}
        cls.inspection = json.loads(spend.docker("inspect", cls.db))[0]
        output = os.environ.get("FLEETDIFF_CACHE_PAUSES_OUTPUT")
        if output:
            destination = Path(output)
            destination.mkdir(mode=0o700, parents=False, exist_ok=False)
            evidence = {"synthetic-metadata.json": json.dumps(cls.records).encode(),
                        "database-inspect.json": json.dumps(cls.inspection).encode()}
            for (details, pauses), exports in cls.exports.items():
                for fmt, blob in exports.items():
                    evidence[f"details-{details}-pauses-{pauses}.{fmt}"] = blob
            for name, blob in evidence.items():
                flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL
                with os.fdopen(os.open(destination / name, flags, 0o600), "wb") as stream:
                    stream.write(blob)

    def test_actual_sql_uses_retained_pinned_offline_postgres(self):
        self.assertEqual(self.inspection["Config"]["Image"], spend.PINS["postgres"])
        self.assertEqual(self.inspection["HostConfig"]["NetworkMode"], "none")
        self.assertTrue(self.inspection["HostConfig"]["ReadonlyRootfs"])

    def test_actual_sql_default_false_is_byte_identical_to_unset(self):
        for details in (None, False, True):
            with self.subTest(details=details):
                self.assertEqual(self.exports[details, None], self.exports[details, False])
        self.assertEqual(self.exports[None, True], self.exports[True, True])

    def test_actual_sql_stripping_split_leaves_all_main_columns_unchanged(self):
        for details in (None, False, True):
            for fmt in spend.FORMATS:
                with self.subTest(details=details, fmt=fmt):
                    original = spend.decode(self.exports[details, None][fmt], fmt)
                    enabled = spend.decode(self.exports[details, True][fmt], fmt)
                    self.assertEqual(len(enabled), len(self.records))
                    stripped = [{k: v for k, v in row.items() if k not in PAUSE_COLUMNS}
                                for row in enabled]
                    self.assertEqual(stripped, original)
                    for index, row in enumerate(enabled):
                        self.assertEqual(set(row) - set(original[index]), set(PAUSE_COLUMNS))
                    header = next(csv.reader(io.StringIO(
                        self.exports[details, True]["csv"].decode())))
                    self.assertEqual(tuple(header[-2:]), PAUSE_COLUMNS)

    def test_actual_sql_jsonl_csv_keep_null_zero_and_malformed_scalar_text(self):
        for details in (None, False, True):
            exports = self.exports[details, True]
            json_rows = [json.loads(line) for line in exports["jsonl"].splitlines()]
            csv_rows = list(csv.DictReader(io.StringIO(exports["csv"].decode())))
            self.assertEqual({row["request_id"] for row in json_rows}, set(self.expected))
            self.assertEqual({row["request_id"] for row in csv_rows}, set(self.expected))
            for row in json_rows:
                with self.subTest(details=details, fmt="jsonl", case=row["request_id"]):
                    self.assertEqual(tuple(row[name] for name in PAUSE_COLUMNS),
                                     self.expected[row["request_id"]])
            for row in csv_rows:
                with self.subTest(details=details, fmt="csv", case=row["request_id"]):
                    expected = self.expected[row["request_id"]]
                    self.assertEqual(tuple(row[name] for name in PAUSE_COLUMNS),
                                     tuple("" if value is None else value for value in expected))
            for fmt, blob in exports.items():
                for marker in RAW_MARKERS:
                    self.assertNotIn(marker, blob, fmt)


if __name__ == "__main__":
    unittest.main()
