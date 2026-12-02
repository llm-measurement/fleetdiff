# Review Cache Writes After Pauses

Append an optional cache-write review to the existing single-period session
report. It measures recorded cache-write tokens after request-start gaps, with
catalog estimates and explicit coverage.

Run this feature from a source checkout:

```sh
go run ./cmd/fleetdiff investigate --litellm-spend spend.csv --cache-pauses
go run ./cmd/fleetdiff investigate --litellm-spend spend.csv --cache-pauses \
  --period 2026-10-03 --cache-ttl 5m --format json
```

`--cache-pauses` selects session mode without requiring a supplied budget. Its
automatic period follows the [session review](SESSION_BUDGET.md): complete UTC
days when available, otherwise the labeled observed span. Supply `--period`
for explicit boundaries. Two-period comparisons, routing reviews, Langfuse and
database mode are not supported for this view. Use a local LiteLLM export with
pre-period context. Without the flag, existing reports are unchanged.

## Export And Lifetimes

Use the [LiteLLM export recipe](../examples/litellm-spend/README.md) with
`-v cache_pause_details=true` on `export.sql` to include optional scalar
`cache_write_5m_input_tokens` and `cache_write_1h_input_tokens` columns. The SQL
option defaults to false and does not change the default export columns.
Keep the exported file private; it contains identities but not request content.

Valid logged splits determine each write part's lifetime. Both values must be
present, nonnegative integers, and sum to `cache_write_input_tokens`. An
incomplete or inconsistent split is excluded and counted, not silently replaced.
When both split values are missing, `--cache-ttl 5m|1h` supplies a fallback
(default `5m`); it requires `--cache-pauses`. The report separates split,
fallback and invalid-split rows. A fallback is an assumption, not a detected
provider configuration.

A valid all-zero split identifies no positive write lifetime, so its zero-write
part uses the flag's fallback clock for bucket placement.

Rows are ordered by request start within each session/model/provider chain,
using file history before the selected period when present. A gap strictly
greater than a write part's TTL is classified as after a pause; equality stays
within TTL. The first observed request is session-start activity, not a pause.
No predecessor in this file does not establish that none existed elsewhere.
Exact timestamp ties preserve export order (the SQL recipe orders ties by request
ID); this is deterministic, not a reconstruction of unknown causal order.

Exact review is bounded to 1,000,000 selected rows and 1,000,000 distinct
pre-period session/model/provider predecessor groups, in addition to the
[session review's limits](SESSION_BUDGET.md). Exceeding a bound returns an error;
select a shorter period with the needed predecessor context. No rows or groups
are silently sampled or evicted.

The eight gap classes cover `(TTL,2*TTL]`, `(2*TTL,6*TTL]`, `(6*TTL,12*TTL]` and
`>12*TTL` separately for five-minute and one-hour write parts. A mixed row may
contribute to both lifetimes, or to a pause for one part and within-TTL activity
for the other. Write-bucket row counts therefore count row/TTL parts; do not sum
them as unique requests. Selected-row and matched-estimate counts remain unique
request-row counts.

## Read The Denominators

The leading percentage is pause-write catalog cost divided by total catalog
cost on the **same complete, catalog-priced rows**, with that sample count
printed. It is not a percentage of recorded spend. The report retains selected
model-call rows, known input/write tokens, missing and invalid counts, and
recorded spend separately. A zero or unavailable matched denominator does not
produce a fabricated zero percent.

Session-start, within-TTL and pause buckets show write tokens, priced write
subtotals and unpriced coverage. Provider and top-session lists describe pause
writes, not all spending. `--top` limits lists, not the full-scope denominators.
Unknown catalog models or unsupported pricing tiers remain unpriced. Estimates
use the bundled catalog and do not replace source-recorded charges.

Missing write counts stay unknown. The provider write-reporting-unknown section
groups those missing rows by a fixed public provider label; it is not a roster
of APIs that cannot report writes. Do not infer capability or zero writes from
NULL. Stored zeros are counted separately because an adapter may normalize an
omitted provider count to zero. No provider-wide no-write capability is inferred
without explicit source evidence, and this feature adds no capability schema.

## Verify Session Propagation

For the pinned LiteLLM 1.104.0 proxy,
[header selection](https://github.com/BerriAI/litellm/blob/79645770fedc7ec2627e6468d31062f20f82aecc/litellm/proxy/litellm_pre_call_utils.py#L739-L766)
is case-insensitive and has this precedence:

1. `x-litellm-trace-id`.
2. `x-litellm-session-id`.
3. The first matching `x-<vendor>-session-id`, including
   `x-claude-code-session-id`; its value must match `[a-zA-Z0-9_-]{8,}`.
4. Unprefixed `session-id` or `thread-id` for Codex callers only.
5. `x-session-id`, with the generic session-value rules.

The proxy consumes the Claude Code header; this does not establish that a
particular client sends it or that every intermediary preserves it. A competing
trace header can take priority. The
[Anthropic metadata fallback](https://github.com/BerriAI/litellm/blob/79645770fedc7ec2627e6468d31062f20f82aecc/litellm/proxy/litellm_pre_call_utils.py#L769-L790)
also recognizes an object-shaped `metadata.user_id.session_id` or a valid final
`_session_` suffix in string `metadata.user_id`; it does not JSON-decode a
JSON-looking string. These are proxy handling rules, not a recommendation to
send object-shaped metadata directly to a provider.

Check two turns through the actual client and proxy route, using distinct
request IDs in the same intended conversation. After the spend-log flush,
inspect the private export and confirm that both rows have the same intended
`session_id`, rather than their individual trace/request IDs. Also confirm that
an independent conversation does not share that ID. Inspect header preservation,
`request_correlation_in_logs` and `missing_session_id` settings if this fails.
The pinned
[SpendLogs fallback](https://github.com/BerriAI/litellm/blob/79645770fedc7ec2627e6468d31062f20f82aecc/litellm/proxy/spend_tracking/spend_tracking_utils.py#L878-L900)
can use a trace ID or a new UUID when session omission is not enabled, so nonempty
column coverage alone is not this check.

## Limits

Catalog estimates are not recorded charges. In the selected
[offline calibration](calibration/CACHE_PAUSES.md), modeled block-rebuild cost was
26.4% of total and the timestamp proxy attributed 24.1%, with cost-weighted
precision of 96.2% and recall of 87.7% against that block replay; these are not
workload forecasts or enforcement results. Request-start silence does not establish
prefix identity, cache expiry, avoidable charges or a causal benefit from changing TTL. Bedrock
rows retain this request-start anchor; a response-end anchor is not qualified
against Bedrock cache semantics here. Missing predecessors and generated or
shared session IDs can distort attribution; incomplete usage and unknown prices
remain explicit coverage gaps, not inferred zeros or provider capabilities.

## Synthetic Example

```sh
sh examples/cache-pauses.sh
sh examples/cache-pauses.sh --json
```

The fixture contains mixed logged lifetimes, fallback-only writes, a stored
zero and missing-count coverage. Token counts and recorded spend are scaled
uniformly to make dollar amounts readable. It is synthetic, not an observed
workload.
