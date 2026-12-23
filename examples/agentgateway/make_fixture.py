# SPDX-License-Identifier: Apache-2.0
# Code authors: Vijay and Codex
"""Write a synthetic agentgateway 1.8.1 request log: make_fixture.py OUT.db."""

import argparse
from contextlib import closing
from datetime import datetime, timedelta
import json
import sqlite3


MODEL = "claude-sonnet-5-5"
SCHEMA = """
CREATE TABLE request_logs (
    id TEXT PRIMARY KEY,
    started_at TEXT NOT NULL,
    completed_at TEXT NOT NULL,
    duration_ms BIGINT NOT NULL,
    trace_id TEXT,
    span_id TEXT,
    http_status INTEGER,
    error TEXT,
    gen_ai_operation_name TEXT,
    gen_ai_provider_name TEXT,
    gen_ai_request_model TEXT,
    gen_ai_response_model TEXT,
    input_tokens BIGINT,
    output_tokens BIGINT,
    total_tokens BIGINT,
    cost DOUBLE,
    agentgateway_user TEXT,
    agentgateway_group TEXT,
    user_agent_name TEXT,
    has_payload BOOLEAN NOT NULL,
    attributes_json TEXT NOT NULL,
    cache_read_input_tokens BIGINT,
    cache_creation_input_tokens BIGINT,
    reasoning_tokens BIGINT,
    time_to_first_token_ms DOUBLE,
    time_per_output_token_ms DOUBLE
)
"""


def request_row(number, day, hour, user, team, session, input_tokens, output_tokens,
                *, retry=None, cut=False):
    started = datetime(2026, 10, day, hour, number % 60)
    completed = started + timedelta(seconds=4)
    attributes = {"agentgateway.session": session, "agw.ai.original_model": MODEL}
    if retry is not None:
        attributes["retry.attempt"] = retry
    # A cut stream has unknown usage and cost, not a zero-valued successful call.
    usage = (None,) * 4 if cut else (
        input_tokens, output_tokens, input_tokens + output_tokens,
        (input_tokens * 3 + output_tokens * 15) / 1e6,
    )
    return (
        f"r{number}", started.strftime("%Y-%m-%dT%H:%M:%SZ"),
        completed.strftime("%Y-%m-%dT%H:%M:%SZ"), 4000, None, None, 200,
        "stream ended early" if cut else None, "chat", "anthropic", MODEL, MODEL,
        *usage, user, team, None, 0, json.dumps(attributes), 0, 0, None, None, None,
    )


def request_rows():
    groups = (
        (7, range(1, 5), "ana", "search", "s1", 900),
        (7, range(8, 11), "ben", "search", "s2", 900),
        (7, range(12, 15), "chen", "billing", "s3", 900),
        (8, range(1, 5), "ana", "search", "s4", 900),
        (8, range(6, 18), "ben", "search", "s5", 1400),
        (8, range(19, 22), "chen", "billing", "s6", 900),
    )
    number = 0
    for day, hours, user, team, session, input_tokens in groups:
        for index, hour in enumerate(hours):
            number += 1
            retry = 1 if session == "s5" and index % 4 == 0 else None
            yield request_row(number, day, hour, user, team, session,
                              input_tokens, 100, retry=retry)
    yield request_row(number + 1, 8, 22, "ben", "search", "s5", 0, 0, cut=True)


def make_fixture(path):
    with closing(sqlite3.connect(path)) as database, database:
        database.execute(SCHEMA)
        placeholders = ",".join("?" for _ in range(26))
        database.executemany(f"INSERT INTO request_logs VALUES ({placeholders})", request_rows())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", help="new SQLite database path")
    options = parser.parse_args()
    make_fixture(options.output)


if __name__ == "__main__":
    main()
