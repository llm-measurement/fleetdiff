# Cost Per Accepted Session

Join your team's session outcomes to a local LiteLLM or agentgateway spend
export. This opt-in report is available in fleetdiff v0.17.0. It changes no
budget or gateway setting.

```csv
session_id,outcome
example-session-a,accepted
example-session-b,rejected
```

Use exactly these two columns. Identical duplicate outcomes coalesce;
conflicting outcomes, unknown labels and empty session IDs refuse the report.
A UTF-8 byte-order mark is allowed at the start of the CSV. Session IDs must
not have leading or trailing whitespace; they are never silently trimmed.
The unit is a session, not a task or provider attempt. Within one supplied
export, the session ID alone identifies a session.

## Run

Keep the spend export and outcomes CSV private. Supply completed request rows
with context before and several hours after the selected periods, including
every request in the sessions being measured. Give both periods the same
amount of later follow-up, measured from each period's end; otherwise the
later period can appear cheaper just because fewer late calls are visible.
Long-running sessions can need still more context. Use the same secret for repeat comparisons;
without one, the report uses a new ephemeral secret.

```sh
fleetdiff investigate --litellm-spend spend.csv \
  --session-outcomes outcomes.csv --period 2026-10-07
fleetdiff investigate --agentgateway-spend spend.csv \
  --session-outcomes outcomes.csv \
  --before-period 2026-10-07 --after-period 2026-10-08 --format json
```

Periods are UTC dates or RFC3339 start/end intervals with an exclusive end.
A two-period comparison needs equal durations, no overlap and completed
periods. A session belongs to its first observed call's period; it is never
moved to a later period to improve coverage. A session may run beyond that
period's end: include its full known recorded spend, rather than excluding
it for crossing or for a possible export-tail cut. The report counts owned
sessions whose last call starts within the warning window of the export's
latest request start. These sessions stay in the headline if otherwise
eligible, but their cost may be low: export more later rows. This warning is
about the observed export's end, not the selected period's end. Sessions owned before a period
but with an observed call or request interval inside it have a separate
unowned-clipped coverage count; their spend never moves into that period.

This mode accepts canonical local CSV, JSON or JSONL exports for both gateways.
It does not connect to a database: a period-filtered database query can cut off
the context needed to price a whole session. Prepare a wider local export
first, following the [LiteLLM](NATIVE_EXPORT.md) or
[agentgateway](AGENTGATEWAY.md) export instructions. Existing direct-database
investigations are unchanged. Export completeness remains unknown; the tool
cannot recover requests absent from the export.

## Read The Scorecard

Every headline uses the same eligible cohort: sessions with an outcome,
valid recorded spend on every observed call, and no possible export-start cut.
Tail warnings do not certify that a session has no later unseen calls.

| Metric | Meaning |
| --- | --- |
| Cost per accepted session | Recorded spend on accepted **and rejected** eligible sessions, divided by accepted sessions |
| Acceptance rate | Accepted sessions divided by all eligible sessions, reported alongside cost |
| Rejected (never accepted) spend | Recorded spend on explicitly rejected eligible sessions |
| Coverage | Missing outcomes, unmatched outcomes, missing/invalid spend, possible export-start cuts and informational export-tail warnings, each named separately; crossing the period end alone does not exclude |
| Excluded outcomes | Accepted and rejected counts and known spend on excluded sessions with an outcome, even when some costs are missing |
| Sessions without outcomes | Known recorded spend and missing/invalid-spend session counts on owned, unlabeled sessions; outside both cost ratios, never treated as rejection |
| At least cost floor | When costs are missing or invalid: known spend on **every** owned session with an outcome, divided by **all** accepted sessions, including excluded sessions |

No accepted sessions means no cost-per-accepted ratio. No eligible sessions
means no acceptance rate or money subtotal. A recorded zero remains a recorded
zero of unknown origin, not proof that the work was free. Missing token counts
alone do not erase a known recorded cost.

Exclusion counts can overlap: a session missing both spend and its outcome is
counted in both coverage rows but excluded only once. An outcome without a
session is checked against the entire context export, not just the selected
period. A missing outcome is never treated as rejection.

When spend is missing, read the headline and the floor together. They print
next to each other. One missing call excludes its whole session from the
headline, so long or expensive sessions can be disproportionately absent.
The headline is a description of the eligible cohort, not a lower bound or an
estimate of the cost of all sessions.

The floor is a separate population from the headline, not a replacement for
it. Its numerator includes known spend on excluded accepted **and rejected**
sessions; unknown and invalid amounts contribute no known spend, not an
assumed free call. Its denominator includes accepted sessions with missing
costs or possible cuts, but not unmatched outcomes or sessions owned outside
the period. No acceptances means no floor ratio. Text truncates the floor
downward to six decimal places, using enough digits to show a smaller nonzero
floor; JSON keeps full precision. It covers the observed, outcome-labeled sessions,
not requests absent from the export, provider invoices or future work. Compare
the exclusion counts and unlabeled spend before interpreting a change in the
headline metric. A known-spend subtotal of zero alongside missing/invalid
costs does not mean those sessions were free.

The one-hour file-edge warning is a heuristic, not a session timeout or a
claim that no unseen requests exist. `--session-counter-window` changes that
warning window only; it cannot repair incomplete exports.

## Models, Retries And Privacy

A model bucket contains only sessions with one uniform, nonempty recorded
model label. Other eligible sessions go under `mixed`, including missing
model evidence. Model labels are gateway records, not independent proof of
which provider model served every call. Outcomes are the team's own labels;
differences between models or periods do not establish cause.

agentgateway's `gateway_retry_count` is shown only where recorded. Its total
is explicitly partial when rows lack a counter. One final gateway row is not
one physical provider send. LiteLLM's fallback counters are not inferred retry
counts. Neither counter creates a row or multiplies recorded cost.

Raw session IDs from both inputs are keyed before accumulation. Output uses
model aliases by default; `--show-hashes` exposes pseudonymous, linkable model
hashes, not raw identities. Protect the inputs and your hash secret. Recorded
spend is not a provider invoice; agentgateway's source cost is a recorded
binary64 floating-point value.

Outcomes inputs are bounded at 32 MiB and 250,000 rows, using the existing
UTF-8, field and row limits. Oversize or malformed input refuses rather than
truncating. Input changes during reading also refuse without a partial report.

## Synthetic Example

See [the checked example](../examples/session-outcomes/README.md). It runs both
gateways on the same labeled sessions. Before: $3 recorded spend, one accepted
session, $3 per accepted session and 50% acceptance. After: $6, one accepted
session, $6 per accepted session and the same 50% acceptance. Unlabeled sessions
are counted and excluded, never treated as rejection.
