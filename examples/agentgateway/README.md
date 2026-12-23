# agentgateway Spend Change Example

Compare October 7 and 8, 2026 in a synthetic agentgateway 1.8.1 SQLite request
log. One user's recorded tokens grow from 3,000 to 18,000, accounting for the
whole 15,000-token net increase. Recorded spend grows from USD 0.042 to
USD 0.0978; the second day also contains one request with unknown cost and usage.

## Run

Use Python 3 (standard library only), `sqlite3` with the capabilities in the
[SQLite guide](../../docs/AGENTGATEWAY.md#sqlite), and fleetdiff **v0.16.0**.
v0.15.0 does not include this reader. From the matching
repository checkout, use the [verified installation](../../README.md#install-a-binary):

```sh
umask 077
python3 examples/agentgateway/make_fixture.py requests.db
sqlite3 requests.db "VACUUM main INTO 'snapshot.db';"
./fleetdiff-install/fleetdiff investigate --agentgateway-sqlite snapshot.db \
  --before-period 2026-10-07 --after-period 2026-10-08 --group-by user
```

Both database paths must be new. The generator closes its database before
returning, so the snapshot command intentionally omits `-readonly`. For a real
gateway, [copy while it runs, or omit `-readonly` after it stops](../../docs/AGENTGATEWAY.md#sqlite).
The controlled, trusted preparer creates the consistent backup; fleetdiff only
reads the completed, unchanged backup with no WAL, SHM or journal companions.
Never copy a live main file alone or ignore its WAL. Use paths without symlink
components. No gateway, container, provider or credentials are needed here.

The complete expected stdout is [expected-user.txt](expected-user.txt).
`user-1` is the synthetic user `ben`; real reports keep user names private.
Use `--format json` to see the unrounded recorded-spend subtotals and coverage.
Their last decimal places can vary with SQLite's rendering of binary64 costs;
the tests compare exact sums of independently read per-row recorded values.

## Fixture

| UTC day | User | Requests | Recorded tokens | Known recorded USD | Missing cost |
| --- | --- | ---: | ---: | ---: | ---: |
| October 7 | ana | 4 | 4,000 | 0.0168 | 0 |
| October 7 | ben | 3 | 3,000 | 0.0126 | 0 |
| October 7 | chen | 3 | 3,000 | 0.0126 | 0 |
| October 8 | ana | 4 | 4,000 | 0.0168 | 0 |
| October 8 | ben | 13 | 18,000 | 0.0684 | 1 |
| October 8 | chen | 3 | 3,000 | 0.0126 | 0 |

All 30 physical rows are preserved. Three of ben's October 8 rows carry
`retry.attempt=1`; they are still three requests, not six. A final HTTP-200 row
has `error='stream ended early'` and SQL NULL input, output, total and cost; it
is a failed request with unknown usage and cost, not a successful zero-cost row.
There are no API keys, agent identities or payloads. Tokens and spend are
synthetic recorded values, not provider billing or evidence of a causal change.

## Checks

The existing Python discovery lane includes these tests; it uses its own built
binary for the report regression. From the repository root:

```sh
FLEETDIFF_BIN="$PWD/bin/fleetdiff" python3 -B -m unittest discover \
  -s examples/litellm-spend -p test_agentgateway_sample.py -v
```

Without `FLEETDIFF_BIN`, the fixture, snapshot and documentation checks still
run, but the CLI report checks are skipped; that is not release qualification.
The hosted packaged-archive gate reuses the same suite:

```sh
FLEETDIFF_RELEASE_BINARY="$PWD/unpacked/fleetdiff" \
  go test ./internal/cli -run '^TestReleaseBinaryAgentGatewaySample$' -count=1 -v
```

`FLEETDIFF_RELEASE_BINARY` selects the packaged executable instead of
`FLEETDIFF_BIN`. SQLite is mandatory in hosted CI and the release gate, which
fails on any skipped test. No Docker or provider calls occur.
