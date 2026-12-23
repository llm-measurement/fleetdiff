# Cache Writes After Pauses

**In an offline calibration, writes after timestamp gaps accounted for 24.1% of
modeled cost, with 96% cost-weighted precision against a block replay.** The
[calibration](calibration/CACHE_PAUSES.md) includes the pinned data, exact results,
and a duration-based sensitivity.

fleetdiff adds this review to a single-period session report: write tokens after
pauses, catalog estimates, provider and session breakdowns, and coverage counts.

## Run The Review

This opt-in review requires v0.16.0. Use the [verified binary](../README.md#install-a-binary)
for that version:

```sh
./fleetdiff-install/fleetdiff investigate --litellm-spend spend.csv --cache-pauses
./fleetdiff-install/fleetdiff investigate --litellm-spend spend.csv --cache-pauses \
  --period 2026-10-03 --cache-ttl 5m --format json
```

`--cache-pauses` selects session mode; a budget is optional. Automatic period
selection follows the [session review](SESSION_BUDGET.md): complete UTC days when
available, otherwise the labeled observed span. `--period` selects explicit
boundaries. Existing reports keep their default behavior when the flag is absent.

## Include Predecessor Context

Export a wider window than the period being reviewed, starting early enough to
include the preceding successful call in each session/model/provider chain. Then
use `--period` to select the report window; earlier rows supply timing context.

Using the [read-only export setup](../examples/litellm-spend/README.md#export-request-level-rows)
and a configured `litellm_readonly` PostgreSQL service, this example exports
October 1-3 and reviews October 3:

```sh
umask 077
export_dir="$HOME/litellm-pause-export"
mkdir "$export_dir"
psql 'service=litellm_readonly' -Xq -v ON_ERROR_STOP=1 \
  -v start_utc=2026-10-01T00:00:00Z -v end_utc=2026-10-04T00:00:00Z \
  -v cache_pause_details=true -v csv_file="$export_dir/spend.csv" \
  -f examples/litellm-spend/export.sql \
  >"$export_dir/private-psql.out" 2>"$export_dir/private-psql.err"
./fleetdiff-install/fleetdiff investigate --litellm-spend "$export_dir/spend.csv" \
  --cache-pauses --period 2026-10-03
```

Keep this identity-bearing export and its logs private. The opt-in SQL projection
adds scalar `cache_write_5m_input_tokens` and `cache_write_1h_input_tokens` columns;
`cache_pause_details` defaults to false.

## Eligibility And Coverage

A supported model call is timing-eligible when `status` is exactly `success` and
`rejection_kind` is empty. This rule applies to both pre-period context and
selected rows. Eligible calls refresh the predecessor time in their chain,
including successful calls whose missing write details or invalid TTL split
place their writes in excluded coverage.

The report counts other rows in excluded coverage by category:

| Row category | Coverage handling | Predecessor time |
|---|---|---|
| Rejection marker, under any status | Rejected rows | Keep previous |
| `status=failure`, with any recorded usage | Failed rows; separate failed-write coverage | Keep previous |
| Missing or unrecognized status | Unknown-status rows | Keep previous |
| Unsupported call type | Non-model-call rows | Keep previous |
| Missing session or model identity | Missing-identity category | Separate from identified chains |
| Missing or invalid write count, invalid write subset | Corresponding write-quality category | Successful identified calls supply timing |
| Incomplete or inconsistent TTL split | Invalid-split category | Successful identified calls supply timing |

Failed-write coverage retains available write counts separately from the
pause-attribution cohort. Known usage on failed and unknown-status model calls
also remains in selected model-call denominators. Missing and invalid counts
have their own coverage.

Skipped-predecessor coverage counts rows ineligible by status, rejection marker,
or call type, with `before_period/...` and `selected_period/...` categories.
Selected-period skips overlap excluded-row coverage; combine these views by
physical row.

## Lifetimes And Buckets

Valid logged splits determine each write part's lifetime. Both values must be
present, nonnegative integers, and sum to `cache_write_input_tokens`. When both
split values are missing, `--cache-ttl 5m|1h` supplies the fallback, default `5m`.
A valid all-zero split uses that fallback clock for its zero-write part. The
report counts logged splits, fallback rows, and invalid splits separately.

Gaps run from the previous eligible request start to the current start within
each session/model/provider chain. A gap strictly greater than a write part's
TTL goes into after-pauses; equality stays within TTL. The first observed
eligible request enters session-start activity. Exact timestamp ties preserve
export order; the SQL recipe orders ties by request ID.

The eight gap classes cover `(TTL,2*TTL]`, `(2*TTL,6*TTL]`, `(6*TTL,12*TTL]`, and
`>12*TTL` separately for five-minute and one-hour write parts. Amount counts refer
to row/TTL parts: one mixed row can contribute to both lifetimes or to different
pause categories. Selected-row and matched-estimate counts count each physical
request once.

## Read The Denominators

The leading percentage divides pause-write catalog cost by total catalog cost
on the **same complete, eligible, catalog-priced rows**, with their count printed.
Selected model-call denominators retain physical rows, known input/write tokens,
missing and invalid counts, and recorded spend as separate quantities.

Session-start, within-TTL, and after-pause buckets show write tokens, priced
subtotals, and unpriced coverage. Provider and top-session lists rank pause
writes. `--top` controls list length while denominators cover the full selection.
A zero or unavailable matched denominator displays an unavailable share.

## Verify Session Propagation

For the pinned LiteLLM 1.104.0 proxy,
[header selection](https://github.com/BerriAI/litellm/blob/79645770fedc7ec2627e6468d31062f20f82aecc/litellm/proxy/litellm_pre_call_utils.py#L739-L766)
is case-insensitive and follows this precedence:

1. `x-litellm-trace-id`.
2. `x-litellm-session-id`.
3. The first matching `x-<vendor>-session-id`, including
   `x-claude-code-session-id`, with a value matching `[a-zA-Z0-9_-]{8,}`.
4. Unprefixed `session-id` or `thread-id` for Codex callers only.
5. `x-session-id`, with the generic session-value rules.

The [Anthropic metadata fallback](https://github.com/BerriAI/litellm/blob/79645770fedc7ec2627e6468d31062f20f82aecc/litellm/proxy/litellm_pre_call_utils.py#L769-L790)
recognizes object-shaped `metadata.user_id.session_id` or a valid final
`_session_` suffix in string `metadata.user_id`.

Check two turns through the actual client and proxy route, with distinct request
IDs in one intended conversation. After the spend-log flush, confirm in the
private export that both rows carry the same intended `session_id` and that an
independent conversation carries a different ID. If needed, inspect header
preservation, `request_correlation_in_logs`, and `missing_session_id` settings.

## Limits

- **Scope and size.** This view accepts local LiteLLM exports for one period;
  routing reviews, two-period comparisons, Langfuse, and database mode are
  unsupported. Review is bounded to 1,000,000 selected rows and 1,000,000 distinct
  pre-period predecessor groups, alongside the [session limits](SESSION_BUDGET.md).
  Exceeding a bound returns an error; shorten the window while retaining context.
- **Interpretation.** Catalog estimates are separate from recorded charges.
  Calibration precision is cost-weighted on a selected corpus, not per-request
  accuracy or a workload forecast. Timestamp silence establishes neither prefix
  identity nor observed cache expiry, and does not establish a causal benefit
  from changing TTL. Bedrock uses the same clock; response-end semantics remain
  unqualified here. Equal timestamps provide no observed causal order.
- **TTL changes.** The fallback is an operator assumption. A previously warm
  five-minute prefix rewritten with a one-hour marker after a ten-minute gap is
  a rebuild, yet this rule classifies the new one-hour write as within TTL.
- **Conservative eligibility.** A zero-usage rate-limit or overload failure can
  occur before prefill; keeping its predecessor unchanged prevents it from
  hiding a pause before a retry. A failed call with positive usage may have
  touched the cache, but this review keeps those writes in failed-row coverage.
  Missing or unknown status remains unknown rather than inferred success.
- **Coverage.** Missing writes stay unknown. Stored zeros can be adapter-filled;
  provider reporting-unknown counts describe missing fields, not provider
  capability. Unknown exact catalog IDs and unsupported price tiers remain
  unpriced. An incomplete export may omit earlier activity, so session-start
  means first observed eligible activity in this file.
- **Session identity.** Generated per-request IDs can hide pauses; shared IDs can
  combine conversations. The pinned [SpendLogs fallback](https://github.com/BerriAI/litellm/blob/79645770fedc7ec2627e6468d31062f20f82aecc/litellm/proxy/spend_tracking/spend_tracking_utils.py#L878-L900)
  can use a trace ID or a new UUID. Header precedence describes proxy handling;
  clients and intermediaries need the end-to-end check above. Metadata handling
  does not JSON-decode JSON-looking strings and does not authorize sending
  object-shaped metadata to a provider.

## Synthetic Example

```sh
sh examples/cache-pauses.sh
sh examples/cache-pauses.sh --json
```

The fixture combines mixed logged lifetimes, fallback-only writes, stored zeros,
and missing-count coverage. Tokens and recorded spend are scaled uniformly for
readable dollar amounts.
