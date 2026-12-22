# agentgateway Request Logs

**Unreleased main-branch reader:** these flags will be on main after this change
merges. They are **not in the released fleetdiff v0.15.0 binary**. Build from
source until a release includes this reader; installing v0.15.0 is not sufficient.
From the repository root, with the Go version required by `go.mod`:

```sh
go build -o ./bin/fleetdiff ./cmd/fleetdiff
./bin/fleetdiff --version
```

Every command below uses that source-built binary, not the v0.15.0 release.

Read agentgateway v1.8.1 `request_logs` through the same request-level `spend.Row`
pipeline used for LiteLLM and Langfuse. No task outcomes are inferred or imported.

## PostgreSQL

Use an administrator-approved read-only role. Put its URL in
`FLEETDIFF_AGENTGATEWAY_DATABASE_URL` or a regular, owned mode-0600 credential file,
never in command arguments. Do not supply both. Remote hosts require
`sslmode=verify-full`; the existing CA, environment isolation, timeout, and
credential-file checks are shared with the LiteLLM exporter.

```sh
./bin/fleetdiff investigate --agentgateway-db --database-url-file /private/path/database-url \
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
256 MiB, with no WAL, SHM or journal companion. Prepare it with SQLite in a
trusted private directory; do not copy a live database file without its WAL:

```sh
umask 077
sqlite3 -readonly /private/path/live-requests.db \
  "VACUUM main INTO '/private/path/new-snapshot.db';"
```

The new destination must not already exist. Keep it unchanged until the export
finishes. SQLite's snapshot operation includes committed WAL data. For larger
sources, use PostgreSQL or an administrator-prepared smaller snapshot.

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
./bin/fleetdiff investigate --agentgateway-sqlite /private/path/new-snapshot.db \
  --before-period 2026-10-07 --after-period 2026-10-08 --group-by team
./bin/fleetdiff investigate --agentgateway-sqlite /private/path/new-snapshot.db \
  --period 2026-10-08 --session-budget-usd 1
./bin/fleetdiff what-if --agentgateway-sqlite /private/path/new-snapshot.db \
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
./bin/fleetdiff export agentgateway --agentgateway-sqlite /private/path/new-snapshot.db \
  --out /private/path/new-export --from 2026-10-07 --to 2026-10-09
./bin/fleetdiff investigate --agentgateway-spend /private/path/new-export/spend.csv \
  --before-period 2026-10-07 --after-period 2026-10-08 --routing-audit
```

SQLite exports CSV; PostgreSQL also supports `--format jsonl` on `export`.
`--agentgateway-spend` accepts only the canonical projection, not raw gateway
API results or a raw dump containing attributes/payloads. Both database flags use
the last 14 complete UTC days by default. Explicit periods must be completed.
Only explicit database capability injection permits database access; embedded
`cli.Run`/`RunWithInput` remain offline.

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

Schema references: [Postgres producer](https://github.com/agentgateway/agentgateway/blob/v1.8.1/crates/agentgateway/src/telemetry/log_store/postgres.rs),
[SQLite read transactions](https://www.sqlite.org/lang_transaction.html),
[SQLite consistent snapshots](https://www.sqlite.org/lang_vacuum.html),
[SQLite deserialization](https://www.sqlite.org/c3ref/deserialize.html).

## Qualification

Focused Go regressions cover canonical projection, read-only SQLite snapshots, typed JSON
allowlists, nulls, HTTP-200 stream errors, namespace/key separation, inclusive
cache/reasoning normalization, exact timestamp edges, and JSON integers above
2^53, round-trip floating costs, transient source-path swaps, and committed WAL
snapshot preservation. Private opt-in native-copy tests use
`FLEETDIFF_AGENTGATEWAY_NATIVE_SQLITE` and
`FLEETDIFF_AGENTGATEWAY_CACHE_SQLITE`; only temporary copies and their completed
snapshots are opened as SQLite.

`examples/litellm-spend/test_agentgateway_export.py` is discovered by the existing
Linux pinned-Postgres writer lane, without a new image or CI/checksum edit. It
composes the existing network-none Postgres fixture and read-only executable
mount to exercise v1.8.1 schema types, restricted column grants, denied payload
access, large forbidden attributes, owner-only credentials, and a concurrent
mutation under a checked read-only repeatable-read snapshot. It is skipped
unless both existing Docker/Linux-binary opt-in variables are supplied. The
test itself does not qualify an actual gateway writer, remote TLS deployment,
provider billing, or task outcomes.
