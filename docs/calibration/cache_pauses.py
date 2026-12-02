# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex

"""Offline, exact-price calibration of a timestamp-based cache-pause diagnostic."""

import argparse
from collections import Counter, defaultdict
from dataclasses import dataclass
from fractions import Fraction
import hashlib
import heapq
import json
import math
from pathlib import Path
import platform
import sys

TTL_SECONDS = 300
MAX_WRAPPER_DEPTH = 64
RATE_KINDS = ("read", "write5m", "out")


def sha256(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def load_prices(path):
    """Accept the original catalog or a calibration-only reduced catalog."""
    document = json.loads(path.read_text(encoding="utf-8"))
    aliases = document.get("calibration_aliases", {})
    if aliases and document.get("scope") != "calibration_only":
        raise ValueError("aliases require calibration_only scope")
    rates = {}
    for model, entry in document["models"].items():
        rates[model] = {}
        for kind in RATE_KINDS:
            value = entry["rates_usd_per_million_tokens"][kind]
            rate = Fraction(value["numerator"], value["denominator"]) / 1_000_000
            if rate < 0:
                raise ValueError("negative calibration price")
            rates[model][kind] = rate
    for alias, target in aliases.items():
        if alias in rates or target not in rates:
            raise ValueError("invalid calibration alias")
        rates[alias] = rates[target]
    return rates


def flatten(rows, coverage, depth=0):
    """Retain every leaf once; wrappers themselves are not model requests."""
    if depth > MAX_WRAPPER_DEPTH:
        raise ValueError("subagent nesting exceeds calibration bound")
    for row in rows:
        if row.get("type") == "subagent":
            coverage["subagent_wrappers"] += 1
            coverage["max_wrapper_depth"] = max(coverage["max_wrapper_depth"], depth + 1)
            yield from flatten(row["requests"], coverage, depth + 1)
        else:
            if "requests" in row:
                raise ValueError("unrecognized wrapper would omit children")
            coverage["subagent_requests" if depth else "main_requests"] += 1
            yield row


def validate_row(row, block_size):
    for key in ("in", "out"):
        if type(row[key]) is not int or row[key] < 0:
            raise ValueError("token counts must be nonnegative integers")
    for key in ("t", "api_time"):
        if type(row[key]) not in (int, float) or not math.isfinite(row[key]):
            raise ValueError("time and duration must be finite numbers")
    if row["api_time"] < 0:
        raise ValueError("negative duration")
    if len(row["hash_ids"]) != (row["in"] + block_size - 1) // block_size:
        raise ValueError("block coverage does not match input")
    if any(type(block) not in (str, int) for block in row["hash_ids"]):
        raise ValueError("invalid block identity")


@dataclass(frozen=True)
class Partition:
    read: int
    write: int
    seen: int
    expired: int
    contiguous_expired: int
    event: bool
    first_gap: float
    exact_boundary_blocks: int


def partition(row, cache, block_size):
    """Compare historical seen-run attribution with strictly expired blocks."""
    now, blocks, inputs = row["t"], row["hash_ids"], row["in"]
    hit = boundary = 0
    for block in blocks:
        touched = cache.get(block)
        if touched is None or now - touched > TTL_SECONDS:
            break
        boundary += now - touched == TTL_SECONDS
        hit += 1
    read = min(hit * block_size, inputs)
    event = hit < len(blocks) and blocks[hit] in cache
    seen = expired = contiguous = 0
    still_contiguous = True
    if event:
        for index in range(hit, len(blocks)):
            block = blocks[index]
            if block not in cache:
                break
            tokens = min(block_size, inputs - index * block_size)
            cold = now - cache[block] > TTL_SECONDS
            seen += tokens
            expired += tokens * cold
            if still_contiguous and cold:
                contiguous += tokens
            else:
                still_contiguous = False
    gap = now - cache[blocks[hit]] if event else 0
    return Partition(read, inputs - read, seen, expired, contiguous, event, gap, boundary)


def gap_bucket(gap):
    if gap <= 600:
        return "5-10m"
    if gap <= 1800:
        return "10-30m"
    return "30-60m" if gap <= 3600 else ">60m"


class Replay:
    def __init__(self, rates, anchor):
        self.rates = rates
        self.anchor = anchor
        self.totals = defaultdict(Fraction)
        self.counts = Counter()
        self.by_model = defaultdict(lambda: defaultdict(Fraction))
        self.gaps = Counter()
        self.trace_shares = []

    def add(self, row, part, previous):
        rates = self.rates[row["model"]]
        values = {
            "cost": part.read * rates["read"] + part.write * rates["write5m"]
            + row["out"] * rates["out"],
            "write_cost": part.write * rates["write5m"],
            "seen_rebuild_cost": part.seen * rates["write5m"],
            "expired_rebuild_cost": part.expired * rates["write5m"],
            "contiguous_expired_cost": part.contiguous_expired * rates["write5m"],
            "read_tokens": part.read, "write_tokens": part.write,
            "seen_rebuild_tokens": part.seen, "expired_rebuild_tokens": part.expired,
            "seen_minus_read_cost": part.seen * (rates["write5m"] - rates["read"]),
        }
        if part.event:
            self.counts["rebuild_events"] += 1
            self.gaps[gap_bucket(part.first_gap)] += 1
            group = "5-30m" if part.first_gap <= 1800 else ">30m"
            values["rebuild_gap_" + group] = values["seen_rebuild_cost"]
        self.counts["events_with_warm_seen_tail"] += part.seen > part.expired
        self.counts["exact_boundary_read_blocks"] += part.exact_boundary_blocks
        if previous is not None:
            gap = row["t"] - previous
            self.counts["exact_session_boundary"] += gap == TTL_SECONDS
            self.counts["overlapping_previous_request"] += gap < 0
            if gap > TTL_SECONDS:
                self.counts["proxy_requests"] += 1
                values.update(proxy_cost=values["write_cost"],
                              proxy_seen_overlap=values["seen_rebuild_cost"],
                              proxy_expired_overlap=values["expired_rebuild_cost"])
        for name, value in values.items():
            self.totals[name] += value
            self.by_model[row["model"]][name] += value
        return values

    def trace(self, rows, block_size):
        cache = defaultdict(dict)
        previous = {}
        pending = []
        trace_cost = trace_seen = Fraction(0)
        for serial, row in enumerate(rows):
            now, model = row["t"], row["model"]
            # Completed requests alone can refresh the end-anchored cache.
            while pending and pending[0][0] <= now:
                end, _, completed = heapq.heappop(pending)
                for block in completed["hash_ids"]:
                    cache[completed["model"]][block] = end
            part = partition(row, cache[model], block_size)
            values = self.add(row, part, previous.get(model))
            trace_cost += values["cost"]
            trace_seen += values["seen_rebuild_cost"]
            end = now + row["api_time"]
            previous[model] = now if self.anchor == "start" else end
            if self.anchor == "start":
                for block in row["hash_ids"]:
                    cache[model][block] = now
            else:
                heapq.heappush(pending, (end, serial, row))
        if trace_cost:
            self.trace_shares.append(trace_seen / trace_cost)

    def report(self):
        totals = dict(self.totals)
        totals["seen_minus_expired_cost"] = (
            totals.get("seen_rebuild_cost", 0) - totals.get("expired_rebuild_cost", 0))
        for label, numerator, denominator in (
            ("seen_share", "seen_rebuild_cost", "cost"),
            ("proxy_share", "proxy_cost", "cost"),
            ("seen_precision", "proxy_seen_overlap", "proxy_cost"),
            ("seen_recall", "proxy_seen_overlap", "seen_rebuild_cost"),
            ("expired_precision", "proxy_expired_overlap", "proxy_cost"),
            ("expired_recall", "proxy_expired_overlap", "expired_rebuild_cost"),
        ):
            totals[label] = (self.totals[numerator] / self.totals[denominator]
                             if self.totals[denominator] else None)
        shares = sorted(self.trace_shares)
        quantiles = {str(p): shares[min(len(shares) - 1, int(p * len(shares)))]
                     for p in (.25, .5, .75, .9)} if shares else {}
        return {"totals": totals, "counts": dict(self.counts), "gap_events": dict(self.gaps),
                "by_model": dict(self.by_model), "per_trace_share_quantiles": quantiles}


def analyze(path, rates):
    replays = {anchor: Replay(rates, anchor) for anchor in ("start", "completion")}
    coverage = Counter()
    with path.open(encoding="utf-8") as stream:
        for line in stream:
            trace = json.loads(line)
            block_size = trace["block_size"]
            if type(block_size) is not int or block_size <= 0:
                raise ValueError("invalid block size")
            coverage["traces"] += 1
            rows = sorted(flatten(trace["requests"], coverage), key=lambda row: row["t"])
            for row in rows:
                validate_row(row, block_size)
                coverage["requests"] += 1
                coverage["input_tokens"] += row["in"]
                coverage["output_tokens"] += row["out"]
            for replay in replays.values():
                replay.trace(rows, block_size)
    return {"coverage": dict(coverage), **{k: v.report() for k, v in replays.items()}}


def json_safe(value):
    if isinstance(value, Fraction):
        return {"numerator": value.numerator, "denominator": value.denominator}
    if isinstance(value, dict):
        return {key: json_safe(item) for key, item in value.items()}
    if isinstance(value, list):
        return [json_safe(item) for item in value]
    return value


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--traces", type=Path, required=True)
    parser.add_argument("--prices", type=Path, required=True)
    parser.add_argument("--trace-sha256")
    parser.add_argument("--prices-sha256")
    args = parser.parse_args(argv)
    paths = {"trace": args.traces, "prices": args.prices}
    digests = {name: sha256(path) for name, path in paths.items()}
    for name in paths:
        expected = getattr(args, name + "_sha256")
        if expected is not None and digests[name] != expected:
            raise ValueError(name + " SHA256 mismatch")
    report = analyze(args.traces, load_prices(args.prices))
    if any(sha256(path) != digests[name] for name, path in paths.items()):
        raise ValueError("input changed during calibration")
    report.update(schema="cache-pause-calibration-v1", input_sha256=digests,
                  script_sha256=sha256(Path(__file__)), ttl_seconds=TTL_SECONDS,
                  boundary="warm_if_age_less_than_or_equal_to_ttl",
                  machine={"system": platform.system(), "release": platform.release(),
                           "architecture": platform.machine(), "python": platform.python_version()},
                  scope="offline_calibration_timestamp_attribution_not_prefix_identity")
    json.dump(json_safe(report), sys.stdout, indent=2, sort_keys=True, allow_nan=False)
    print()


if __name__ == "__main__":
    main()
