# agentgateway Request Logs

Find which users, teams or sessions drove a change in recorded spend from
PostgreSQL or a completed SQLite snapshot.

The reader requires **fleetdiff v0.16.0**. Use the [verified installer](../README.md#install-a-binary)
for that version; v0.15.0 does not include these
flags. Commands below use `./fleetdiff-install/fleetdiff` from that installation.

Read agentgateway v1.8.1 `request_logs` through the same request-level `spend.Row`
pipeline used for LiteLLM and Langfuse. No task outcomes are inferred or imported.

## PostgreSQL

Use an administrator-approved read-only role. Put its URL in
`FLEETDIFF_AGENTGATEWAY_DATABASE_URL` or a regular, owned mode-0600 credential file,
never in command arguments. Do not supply both. Remote hosts require
`sslmode=verify-full`; the existing CA, environment isolation, timeout, and
credential-file checks are shared with the LiteLLM exporter.

```sh
./fleetdiff-install/fleetdiff investigate --agentgateway-db \
  --database-url-file "$HOME/.config/agentgateway-db-url" \
  --before-period 2026-10-07 --after-period 2026-10-08 --group-by user
```

One `REPEATABLE READ READ ONLY` transaction checks the schema and streams the
bounded projection. The query reads `public.request_logs`, never
`request_log_payloads`. It does not select whole `attributes_json`: SQL extracts
only typed `agentgateway.session`, `agw.ai.original_model`, and `retry.attempt`.
Error text is reduced to a status decision inside the database, not exported.
Attributes may contain prompts; do not replace this projection with `SELECT *`
or fetch-and-filter application code.

## SQLite

The input must be a completed, quiescent standalone SQLite snapshot, at most
256 MiB, with no WAL, SHM or journal companion. A controlled, trusted snapshot
preparer runs SQLite in a private directory. **Copy while agentgateway is running**
using SQLite's consistent snapshot operation, which includes committed WAL data:

```sh
umask 077
live_db="$HOME/agentgateway/requests.db"
snapshot_db="$HOME/agentgateway/new-snapshot.db"
sqlite3 -readonly "$live_db" "VACUUM main INTO '$snapshot_db';"
```

**If the gateway has stopped cleanly, omit `-readonly`:** a WAL-mode database
with no remaining side files can otherwise fail with `unable to open database
file (14)`.

```sh
sqlite3 "$live_db" "VACUUM main INTO '$snapshot_db';"
```

The second command allows the trusted preparer to open the stopped source
read/write so SQLite can manage its side files. It does not change fleetdiff's
read-only contract: fleetdiff reads only the completed backup, never the live
database. Do not run both recipes for the same destination, which must be new.
Never copy a live main file alone or discard/ignore WAL data. Keep the completed
snapshot unchanged with no writers until the export finishes, and use a path
with no symlink components. For larger sources, use PostgreSQL or an
administrator-prepared smaller snapshot.

The `sqlite3` executable must be on PATH, with JSON, `printf`, `-safe`,
`-deserialize` and `-maxsize` support. There is no new Go driver or CGO dependency.
Missing/incompatible binaries fail closed. The exporter opens the source without
following a symlink and passes that held descriptor to SQLite, which deserializes
the bounded snapshot into memory. A transient pathname replacement cannot redirect
the read. This does not protect against a compromised SQLite executable or a
writer modifying the held inode in place; snapshot preparation and no active
writers are explicit trust requirements.

The command runs without a shell or user initialization, with `-safe -readonly`,
`query_only`, untrusted-schema protection, a 120-second deadline and bounded stdout.
A base table is required, not a view. One read transaction projects the same
allowlist inside SQLite. No `immutable=1`, automatic database copy or checkpoint
is used. Live WAL-mode inputs and sidecars are refused rather than ignored.

The native SQLite UTC RFC3339 timestamps are compared at nanosecond precision,
without SQLite's millisecond date-function rounding. Non-UTC timestamp shapes
are refused. Each SQLite value is additionally capped at 1 MiB, including stored
attributes used inside SQL; larger source values fail closed.

```sh
./fleetdiff-install/fleetdiff investigate --agentgateway-sqlite "$snapshot_db" \
  --before-period 2026-10-07 --after-period 2026-10-08 --group-by team
./fleetdiff-install/fleetdiff investigate --agentgateway-sqlite "$snapshot_db" \
  --period 2026-10-08 --session-budget-usd 1
./fleetdiff-install/fleetdiff what-if --agentgateway-sqlite "$snapshot_db" \
  --period 2026-10-08 --from MODEL --to OTHER_MODEL --fraction 0.5
```

The qualification tests create snapshots from temporary native-evidence copies
and verify the originals remain unchanged. A separate regression commits a row
into a live WAL, verifies direct export is refused, then verifies the completed
SQLite snapshot includes that row.

Both database modes create a canonical projection in a new mode-0700 directory
with mode-0600 files, then invoke the existing offline readers. Temporary exports
are removed on handled completion/cancellation; `--keep-export NEWDIR` retains
private identities for approved local analysis. Forced termination can leave
private temporary files. Existing caps apply: 10 million rows, 16 GiB per file,
64 KiB per row, 8 KiB per field. An extra row detects overflow; a partial export
is never published.

```sh
./fleetdiff-install/fleetdiff export agentgateway --agentgateway-sqlite "$snapshot_db" \
  --out "$HOME/agentgateway/new-export" --from 2026-10-07 --to 2026-10-09
./fleetdiff-install/fleetdiff investigate --agentgateway-spend "$HOME/agentgateway/new-export/spend.csv" \
  --before-period 2026-10-07 --after-period 2026-10-08 --routing-audit
```

SQLite exports CSV; PostgreSQL also supports `--format jsonl` on `export`.
`--agentgateway-spend` accepts only the canonical projection, not raw gateway
API results or a raw dump containing attributes/payloads. Both database flags use
the last 14 complete UTC days by default. Explicit periods must be completed.
Only explicit database capability injection permits database access; embedded
`cli.Run`/`RunWithInput` remain offline.

## Synthetic Example

The [30-row example](../examples/agentgateway/README.md) includes a fixture
generator, snapshot and investigation commands for October 7/8, and the complete
expected `--group-by user` report. It needs only Python 3, SQLite and fleetdiff;
no gateway, provider, credentials or container is used.

## Mapping and Limits

| Gateway field | Canonical field / meaning |
| --- | --- |
| `id`, `started_at`, `completed_at` | Request identity and start/end; periods use request start |
| `gen_ai_operation_name` | `chat`, `text_completion`, `responses`, `messages` map to supported model-call types; other operations remain unsupported |
| `gen_ai_response_model`, `gen_ai_provider_name` | Recorded response model and provider; no inferred model when missing |
| `gen_ai_request_model` | `model_group`; requested route when original-model attribute is absent |
| `input_tokens`, `output_tokens`, `total_tokens` | Already normalized inclusive recorded counts; copy directly, never add cache/reasoning again; nulls stay missing |
| Cache-read/cache-creation/reasoning columns | Existing cache/reasoning subsets; omitted with `--usage-details=false` |
| `cost` | Gateway-recorded floating-point USD, not an invoice or independently complete bill; SQLite explicitly preserves the stored binary64 value on text export |
| `agentgateway_user`, `agentgateway_group`, session attribute | `user`, `team_id`, `session_id`; reports use keyed aliases by default |
| `error`, `http_status` | Any nonnull error overrides HTTP 200; otherwise HTTP 4xx/5xx fails and 2xx succeeds; other status is unknown |
| Original-model attribute | `original_model_group`, preserving the requested route for routing audit |
| Retry attribute | Private export `gateway_retry_count`; not a fallback count or a business-attempt ID |

Supported groups are `user`, `team`, and `session` (default user). Two periods,
session budget review, what-if, route scopes, and routing audit reuse existing
paths. Session review is grouping and budget analysis, not proof of an enforced
gateway counter. Models absent from the price catalog remain excluded from
repricing rather than receiving invented prices.

For two-period session grouping, the trusted adapter supplies a source namespace
for the single input export instead of fabricating `api_key`. Key identity stays
missing; the normal LiteLLM and legacy Langfuse namespace behavior is unchanged.
The namespace is not a gateway-issued API key or a business task identity.
Route audit reports selected-request-model coverage separately from recorded
response-model coverage. The latter supplies its model breakdown and what-if
basis; a missing response model is never filled from the selected/requested model.

Unavailable columns stay unknown: API key, organization, end user, trustworthy
agent identity, request tags, deployment ID, classifier overhead, explicit
fallback count, daily independent request counters, and cache TTL splits. Daily
and tag/agent attribution, key/agent scopes, and provider-counter options are
refused. Route audit can compare requested
route to recorded response model, but does not establish deployment/provider
snapshot identity. Retry and failover may each leave only one final row despite
multiple sends; do not multiply rows, tokens, or cost by `retry.attempt`. A cut
stream can have HTTP 200 plus an error and null usage. Unknown costs and usage
are not zero, and session IDs do not establish task acceptance.
Missing price configuration can leave `cost` null; no recorded-price coverage
is claimed for such rows.

### Model Calls Without Usage After v0.16.0

agentgateway 1.8.1 can store zero cost when a model response supplies no usage,
whether it is interrupted or finishes normally. An error marker is not required.
The export correction after v0.16.0 leaves `spend` blank (JSONL null) when **all**
of these hold: HTTP status is 200-299, `gen_ai_operation_name` is `chat`,
`text_completion`, `responses`, or `messages`, and `input_tokens`, `output_tokens`,
and `total_tokens` are all NULL. Other operations, including free `count_tokens`,
keep their recorded cost; token-count results are not billed model usage.
Native v1.8.1 Anthropic Messages calls are recorded as `chat`, while the
Anthropic token-count endpoint is recorded as `count_tokens`.

**Status is unchanged:** any nonnull error still means `failure`; a 2xx row
without an error remains `success` even when its spend is blank. Here success
reflects the recorded HTTP status, not proof of completed model work. Error text
never crosses the projection.
Partial usage is deliberately preserved: any one nonnull token field, including
an explicit zero, keeps the recorded cost. A zero on a 400, 429, or 500 refusal
also stays zero. Missing source cost stays missing.

Compared with v0.16.0, re-exporting affected zero-cost rows increases missing-cost
counts without changing recorded-spend totals. This rule does not reconstruct
provider charges or infer interruptions from absent tokens alone.

A native v1.8.1 SQLite probe with a TCP client reset after the first response
body recorded HTTP 200, **NULL error**, three NULL usage fields, and cost zero;
the provider observed its upstream connection close without sending usage.
A cleanly finished stream with a stop marker, `[DONE]`, and a complete HTTP body
but no usage recorded the same status/error/usage/cost fields. Both now export
`success` with blank spend, without inferring why usage is absent. In the same
probe a real Anthropic `/v1/messages/count_tokens` request returned 5000 but
recorded `count_tokens`, HTTP 200, NULL error, three NULL usage fields, and cost
zero; its exported spend stays zero. The hosted native lane records and checks
these scenarios separately for PostgreSQL; its artifacts, not synthetic
fixtures, establish the runtime result for that DB.

Schema references: [Postgres producer](https://github.com/agentgateway/agentgateway/blob/v1.8.1/crates/agentgateway/src/telemetry/log_store/postgres.rs),
[SQLite read transactions](https://www.sqlite.org/lang_transaction.html),
[SQLite consistent snapshots](https://www.sqlite.org/lang_vacuum.html),
[SQLite deserialization](https://www.sqlite.org/c3ref/deserialize.html).

## Qualification

`examples/litellm-spend/test_agentgateway_sample.py` uses the existing Python
discovery lane. It checks the exact synthetic rows, NULLs, retry markers and
snapshot commands. Its cut row has synthetic NULL cost so the public v0.16.0
installer example stays compatible; it does not reproduce native stored zero.
With `FLEETDIFF_BIN` set to the lane's own built binary, it
also checks the complete expected report, JSON accounting and private aliases.
`TestReleaseBinaryAgentGatewaySample` reuses those checks with
`FLEETDIFF_RELEASE_BINARY` set to the unpacked archive's executable. SQLite is
mandatory in hosted/release checks, and the packaged gate rejects skipped tests.

Focused Go regressions cover canonical projection, read-only SQLite snapshots, typed JSON
allowlists, nulls, HTTP-200 stream errors, namespace/key separation, inclusive
cache/reasoning normalization, exact timestamp edges, and JSON integers above
2^53, round-trip floating costs, transient source-path swaps, and committed WAL
snapshot preservation. Private opt-in native-copy tests use
`FLEETDIFF_AGENTGATEWAY_NATIVE_SQLITE` and
`FLEETDIFF_AGENTGATEWAY_CACHE_SQLITE`; only temporary copies and their completed
snapshots are opened as SQLite.

`examples/litellm-spend/test_agentgateway_export.py` is discovered by the existing
Linux pinned-Postgres writer lane, without a new image. It
composes the existing network-none Postgres fixture and read-only executable
mount to exercise v1.8.1 schema types, restricted column grants, denied payload
access, large forbidden attributes, owner-only credentials, and a concurrent
mutation under a checked read-only repeatable-read snapshot. It is skipped
unless both existing Docker/Linux-binary opt-in variables are supplied. The
test itself does not qualify an actual gateway writer, remote TLS deployment,
provider billing, or task outcomes.

`scripts/check-agentgateway-native.sh` runs
`examples/litellm-spend/test_agentgateway_native.py` in a separate required Linux
source job and against the unpacked Linux amd64 release binary. The published
installer lane also runs it when the cloned release contains the script; older
releases are not retroactively required to provide it. The script downloads the
released v1.8.1 Linux amd64 executable and verifies SHA-256
`69ed119d794b772eaeab84e7384043a8557c3b336c7a1988284ad682549bb191`.
It reuses the pinned PostgreSQL image; the test fixture publishes only an
ephemeral loopback port. A loopback mock provider sends real HTTP/SSE through
the native gateway; neither database's request rows are inserted by the test.

For **each database**, nine native requests cover a finished priced stream,
an upstream cut after three chunks, a client reset after response-body receipt,
400/429/500 refusals, a finished unpriced model, a cleanly finished stream without
usage, and a real Anthropic token-count route. The last case checks the upstream
path and returned count, native `count_tokens` operation and NULL usage, and
preserved zero cost, rather than accepting a local estimate or OpenAI passthrough.
The native gateway creates
the schema and writes all rows. SQLite is exported from a completed snapshot;
PostgreSQL uses a restricted reader and checks CSV and JSONL. Assertions cover
the actual status, error, token and cost fields, exported missing versus zero
cost, upstream cancellation, and unchanged source rows. All four model operations,
both error states, partial usage, non-model operations, and 2xx boundaries
additionally run through the synthetic SQLite/PostgreSQL tests.

Set `FLEETDIFF_AGENTGATEWAY_NATIVE=1`, `FLEETDIFF_AGENTGATEWAY_BIN`,
`FLEETDIFF_BIN` (or `FLEETDIFF_RELEASE_BINARY`), and
`FLEETDIFF_AGENTGATEWAY_EVIDENCE` to run the test directly. Once enabled, missing
binaries, wrong checksum/version/platform, SQLite, Docker, or the pinned image
are errors, never skips. Hosted artifacts contain `runtime.json`, each DB's
`native-records.json`, `client-observations.json`, `provider-observations.json`,
gateway configuration/logs, and canonical exports, also on assertion failure.
An added hook is not a passing runtime qualification: inspect both database
artifacts from the hosted run. These local mock-provider tests do not measure
provider billing, production cancellation behavior, or remote database TLS.
