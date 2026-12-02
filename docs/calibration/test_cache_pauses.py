# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex

"""Synthetic controls for offline cache-pause attribution; no trace download needed."""

from collections import Counter
from contextlib import redirect_stdout
from fractions import Fraction
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import cache_pauses as pauses

HERE = Path(__file__).resolve().parent
PRICES = HERE / "cache_pauses_prices.json"
MODEL = "example-model"
RATES = {MODEL: {"read": Fraction(1), "write5m": Fraction(2), "out": Fraction(3)}}


def request(at, blocks=("a",), duration=0, inputs=None):
    return {"type": "s", "t": at, "api_time": duration, "model": MODEL,
            "hash_ids": list(blocks), "in": len(blocks) * 64 if inputs is None else inputs,
            "out": 0}


def replay(rows, anchor="start"):
    result = pauses.Replay(RATES, anchor)
    result.trace(rows, 64)
    return result


class CachePauseTests(unittest.TestCase):
    def test_exact_300_is_warm_and_not_a_proxy_pause(self):
        result = replay([request(0), request(300)])
        self.assertEqual(result.totals["read_tokens"], 64)
        self.assertEqual(result.totals["write_tokens"], 64)
        self.assertEqual(result.counts["proxy_requests"], 0)
        self.assertEqual(result.counts["exact_session_boundary"], 1)
        self.assertEqual(result.counts["exact_boundary_read_blocks"], 1)

    def test_just_over_300_expires_and_counts_a_proxy_pause(self):
        result = replay([request(0), request(300.000001)])
        self.assertEqual(result.totals["read_tokens"], 0)
        self.assertEqual(result.totals["seen_rebuild_tokens"], 64)
        self.assertEqual(result.counts["proxy_requests"], 1)
        self.assertEqual(result.totals["proxy_seen_overlap"], 128)

    def test_seen_tail_can_include_warm_blocks_but_is_reported_separately(self):
        row = request(301, ("a", "b", "c"))
        part = pauses.partition(row, {"a": 0, "b": 100, "c": 0}, 64)
        self.assertEqual((part.seen, part.expired, part.contiguous_expired), (192, 128, 64))
        result = replay([request(0, ("a", "b")), request(100, ("b",)),
                         request(301, ("a", "b"))])
        self.assertEqual(result.counts["events_with_warm_seen_tail"], 1)
        self.assertEqual(result.report()["totals"]["seen_minus_expired_cost"], 128)

    def test_rebuild_run_stops_at_unseen_and_clips_partial_final_block(self):
        part = pauses.partition(request(301, ("a", "new", "b")), {"a": 0, "b": 0}, 64)
        self.assertEqual((part.seen, part.expired), (64, 64))
        part = pauses.partition(request(301, ("a", "b"), inputs=65), {"a": 0, "b": 0}, 64)
        self.assertEqual((part.seen, part.expired, part.write), (65, 65, 65))

    def test_recursive_flatten_is_complete_and_preserves_equal_time_order(self):
        first, second, third = request(0), request(0), request(1)
        nested = [{"type": "subagent", "requests": [second,
                   {"type": "subagent", "requests": [third]}]}]
        coverage = Counter()
        rows = list(pauses.flatten([first, *nested], coverage))
        self.assertEqual(rows, [first, second, third])
        self.assertIs(sorted(rows, key=lambda row: row["t"])[0], first)
        self.assertEqual(dict(coverage), {"main_requests": 1, "subagent_wrappers": 2,
                                        "max_wrapper_depth": 2, "subagent_requests": 2})

    def test_unknown_wrapper_and_excess_nesting_refuse_instead_of_omitting_rows(self):
        with self.assertRaisesRegex(ValueError, "unrecognized wrapper"):
            list(pauses.flatten([{"type": "other", "requests": []}], Counter()))
        with self.assertRaisesRegex(ValueError, "nesting"):
            list(pauses.flatten([], Counter(), pauses.MAX_WRAPPER_DEPTH + 1))

    def test_end_anchor_uses_durations_and_counts_exact_end_gap_boundary(self):
        rows = [request(0, duration=100), request(400)]
        start, end = replay(rows), replay(rows, "completion")
        self.assertEqual(start.totals["seen_rebuild_tokens"], 64)
        self.assertEqual(end.totals["seen_rebuild_tokens"], 0)
        self.assertEqual(end.totals["read_tokens"], 64)
        self.assertEqual(end.counts["exact_session_boundary"], 1)
        self.assertEqual(end.counts["exact_boundary_read_blocks"], 1)
        self.assertEqual(end.counts["proxy_requests"], 0)

    def test_pending_completion_cannot_warm_an_overlapping_request(self):
        rows = [request(0, duration=100), request(10, duration=10), request(21)]
        start, end = replay(rows), replay(rows, "completion")
        self.assertEqual(start.totals["read_tokens"], 128)
        self.assertEqual(end.totals["read_tokens"], 64)
        self.assertEqual(end.totals["write_tokens"], 128)
        self.assertEqual(end.counts["overlapping_previous_request"], 1)

    def test_out_of_order_completions_refresh_in_completion_order(self):
        rows = [request(0, duration=200), request(10, duration=10), request(400)]
        end = replay(rows, "completion")
        self.assertEqual(end.totals["read_tokens"], 64)
        self.assertEqual(end.totals["seen_rebuild_tokens"], 0)

    def test_proxy_prices_writes_not_all_input_and_models_are_separate(self):
        row = request(301, ("b",))
        row["model"] = "second-model"
        result = pauses.Replay({**RATES, "second-model": RATES[MODEL]}, "start")
        result.trace([request(0), row], 64)
        self.assertEqual(result.counts["proxy_requests"], 0)
        result = replay([request(0), request(301, ("a", "b"))])
        self.assertEqual(result.totals["proxy_cost"], 256)
        self.assertEqual(result.totals["proxy_seen_overlap"], 128)
        self.assertEqual(result.report()["totals"]["seen_precision"], Fraction(1, 2))

    def test_cache_and_previous_start_reset_between_traces(self):
        result = pauses.Replay(RATES, "start")
        result.trace([request(0)], 64)
        result.trace([request(301)], 64)
        self.assertEqual(result.totals["seen_rebuild_tokens"], 0)
        self.assertEqual(result.counts["proxy_requests"], 0)

    def test_calibration_price_aliases_are_explicit_and_scoped(self):
        rates = pauses.load_prices(PRICES)
        self.assertEqual(rates["claude-opus-4-7"], rates["claude-opus-4-8"])
        self.assertEqual(rates["claude-sonnet-4-5"], rates["claude-sonnet-4-6"])
        document = json.loads(PRICES.read_text())
        self.assertEqual(document["SPDX-License-Identifier"], "Apache-2.0")
        self.assertEqual(document["SPDX-FileCopyrightText"], "2026 Vijay and Codex")
        document["scope"] = "product"
        with (patch.object(Path, "read_text", return_value=json.dumps(document)),
              self.assertRaisesRegex(ValueError, "calibration_only")):
            pauses.load_prices(PRICES)
        with self.assertRaises(KeyError):
            replay([{**request(0), "model": "not-an-exact-known-id"}])

    def test_invalid_fields_refuse_and_empty_denominators_remain_unknown(self):
        for delta in ({"api_time": -1}, {"t": float("nan")}, {"in": True},
                      {"hash_ids": []}, {"hash_ids": [{}]}):
            with self.subTest(delta=delta), self.assertRaises(ValueError):
                pauses.validate_row({**request(0), **delta}, 64)
        self.assertIsNone(replay([]).report()["totals"]["seen_precision"])

    def test_cli_hash_check_exact_serialization_and_aggregate_only_output(self):
        with tempfile.TemporaryDirectory() as temporary:
            path = Path(temporary) / "traces.jsonl"
            row = {**request(0), "model": "claude-opus-4-8"}
            path.write_text(json.dumps({"block_size": 64, "requests": [row]}) + "\n")
            args = ["--traces", str(path), "--prices", str(PRICES), "--trace-sha256",
                    pauses.sha256(path), "--prices-sha256", pauses.sha256(PRICES)]
            with redirect_stdout(io.StringIO()) as output:
                pauses.main(args)
            result = json.loads(output.getvalue())
            self.assertEqual(result["start"]["totals"]["cost"],
                             {"numerator": 1, "denominator": 2500})
            self.assertNotIn(str(path), output.getvalue())
            self.assertNotIn("hash_ids", output.getvalue())
            with self.assertRaisesRegex(ValueError, "trace SHA256 mismatch"):
                pauses.main([*args[:-4], "--trace-sha256", "0" * 64])


if __name__ == "__main__":
    unittest.main()
