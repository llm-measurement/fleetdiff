# Cache Pauses Calibration

On 60,996 recorded requests, writes after more than 300 seconds of session-model
silence account for **24.1% of modeled cost**. Their cost-weighted precision against
the block replay is **96.2%**, with **87.7% recall**. The duration-based sensitivity
is **22.9%, 96.1%, and 84.9%**, respectively.

This calibration supports a timestamp-based review signal in fleetdiff. Product
pricing continues to require exact model IDs. The two equal-rate aliases below
belong only to this offline calibration.

## Reproduce

The input is the Apache-2.0 public dataset
[`semianalysisai/cc-traces-weka-061526`, revision `42610fc7`](https://huggingface.co/datasets/semianalysisai/cc-traces-weka-061526/tree/42610fc7),
file `traces.jsonl`. Supply a local copy; the script performs no downloads, provider
calls, or product imports. Python's standard library is sufficient.

From the repository root, substitute the input location and an output directory:

```sh
TRACE=/path/to/traces.jsonl
EVIDENCE=/path/to/evidence
mkdir -p "$EVIDENCE"
nice -n 10 python3 -I -B docs/calibration/cache_pauses.py \
  --traces "$TRACE" \
  --prices docs/calibration/cache_pauses_prices.json \
  --trace-sha256 a9f3345b964f7d9f8b1445f83995fc4b5994f183131b0a108cd21b15cc78f627 \
  --prices-sha256 3906eb9c42c022b84acff79ff9356362361b326dcf9d2ab2a13c42d4819a5a3d \
  > "$EVIDENCE/cache-pauses.json"
nice -n 10 python3 -B -m unittest discover \
  -s docs/calibration -p 'test_cache_pauses*.py' -v
```

Input hashes are checked before analysis and checked again afterwards. The output
records both hashes, the script hash, the machine environment, exact rational USD
amounts, coverage, per-model totals, and both clock-anchor results. It contains no
raw request, session, or block identities and no local file paths. Machine metadata
varies; the numerical results below are the comparison targets.

The calibration was run on **Apple M4 Max, arm64, macOS 27.0.1, Python 3.14.2**, on
December 2, 2026. Dollar arithmetic is exact `Fraction` arithmetic; timestamps use
the source's numeric start times and durations. This is a correctness calibration,
not a runtime benchmark. No machine-speed or latency claims are made.

## Method

Each JSONL object is one trace. Cache state is separate by trace and model. Model
requests inside `type: subagent` wrappers are flattened and stably sorted by start
time. Recursive flattening retains each leaf once and rejects unrecognized child
containers. The corpus has 38,529 main requests and 22,467 child requests in 787
wrappers; maximum wrapper depth is one. Thus the original one-level flattening
includes all 60,996 requests. Total input is 12,631,145,216 block-derived tokens;
total output is 59,758,991 reported tokens. Every request has a positive `api_time`.

The start-anchored replay reproduces the original study:

1. A block remains warm when its age is **less than or equal to 300 seconds**.
2. A request reads its longest warm leading prefix and writes the remaining input.
3. All its blocks receive the request start time as their last-touch time.
4. If the first cold block was previously seen, the historical attribution counts
   the following contiguous run of previously seen blocks, stopping at an unseen
   block. The report also counts only expired blocks and the contiguous
   expired-only prefix, making any difference explicit.
5. The timestamp proxy attributes a request's writes when the previous request of
   the same trace and model started **strictly more than 300 seconds earlier**.

Precision is attributed block-rebuild USD divided by proxy USD; recall is the same
intersection divided by total block-rebuild USD. These are cost-weighted measures,
not request-classification accuracy. Proxy write counts come from the same replay,
so this checks attribution rather than independently validating gateway usage.

In the product's mixed-TTL report, amount counts refer to row/TTL components: one
request can contribute to both within-TTL and after-pause categories. Selected-row
denominators and matched-estimate row counts count each physical request once.

The completion sensitivity uses `end = t + api_time`. At each arrival it first
applies completed requests, in completion order. Requests still running cannot
refresh the cache. It then reads the warm leading prefix and schedules this
request's refresh for its completion. Timestamp silence is measured from the
previous same-model request's end to the current start; negative gaps are overlaps,
not pauses. There are 16,558 such overlaps. Neither clock is claimed to reproduce
a particular provider backend.

## Results

Exact USD values are shown below; each can be reconstructed from the rational
numerator and denominator in the script's JSON output.

| Measure | Start anchor | Completion sensitivity |
|---|---:|---:|
| Modeled total cost | $15,068.1515234 | $15,030.3109666 |
| All cache-write cost | $5,553.001600 | $5,511.870560 |
| Block-attributed rebuild cost | $3,980.580480 | $3,898.264400 |
| Block-attributed share | 26.417178% | 25.936020% |
| Timestamp proxy cost | $3,627.629520 | $3,442.658640 |
| Proxy share | 24.074814% | 22.904773% |
| Proxy/block intersection cost | $3,489.996240 | $3,309.120000 |
| Cost-weighted precision | 96.205972% | 96.121061% |
| Cost-weighted recall | 87.675560% | 84.887008% |
| Block rebuild events | 1,850 | 1,895 |
| Proxy requests | 1,505 | 1,439 |

The seen-run, expired-only, and contiguous expired-only totals are identical in
this corpus under both anchors. The possible seen-run overcount is therefore
**zero tokens and $0** here. A synthetic control demonstrates the difference when
a previously seen suffix contains warm blocks; the diagnostic keeps those counts
separate rather than assuming they are always identical.

The start replay reads 11,936,228,992 tokens (94.498% of input) and attributes
485,735,360 tokens (3.846% of input) to rebuilds. Its per-trace rebuild-cost shares
are median 19.8%, p25 7.5%, p75 31.6%, and p90 42.6%, using sorted index
`min(n-1, floor(p*n))`. The event-gap counts are 586 at 5-10 minutes, 699 at
10-30 minutes, 218 at 30-60 minutes, and 347 above 60 minutes.

No observed start-gap, completion-gap, or consumed warm-block age is exactly 300
seconds. Decimal inspection of start-gap pairs also finds none. Synthetic controls
therefore assert that exactly 300 is warm and excluded from the proxy, while
300.000001 is cold and included. Overlap and out-of-order-completion controls
ensure the duration sensitivity never credits a future completion at arrival.

## Price And Reproduction Record

The reduced [price fixture](cache_pauses_prices.json) preserves the `read`,
`write5m`, and `out` rational rates from the original frozen catalog. The assumed
equal-rate mappings are `claude-opus-4-7` to `claude-opus-4-8`, and
`claude-sonnet-4-5` to `claude-sonnet-4-6`. Other IDs require an exact catalog entry;
unknown IDs fail rather than acquiring a sibling price. These aliases are never
product pricing rules. The script, tests, and reduced price fixture carry the
repository's Apache-2.0 SPDX identifier and attribution to Vijay and Codex.

The original two study programs were rerun with their original trace and catalog;
both output files matched byte-for-byte. The original program printed one
write-minus-read arithmetic difference. The portable JSON retains that quantity
as `seen_minus_read_cost`, $3,662.1340416 at the start anchor: it prices the same
attributed tokens twice, and establishes no causal spending effect.

| Pinned artifact | SHA256 |
|---|---|
| Trace JSONL | `a9f3345b964f7d9f8b1445f83995fc4b5994f183131b0a108cd21b15cc78f627` |
| Original price catalog | `f8ce8fb698f60ea1631c2f943d66cc82f2d1e8084ab8751e27956f0589a3949d` |
| Reduced price fixture | `3906eb9c42c022b84acff79ff9356362361b326dcf9d2ab2a13c42d4819a5a3d` |
| Original block-replay program | `47e61817c282510555fea9214055a8789efa0e1a64964d3b50766de09db9ee57` |
| Original block-replay output | `2b3622ee4d28cc5efd02bac1c0310e60b22e522cac9c648ab50cc672ebc0c334` |
| Original timestamp-proxy program | `4180acb66c792b2a8482d72ea10113b111a31ef6c3b8418e97f42a869f05ea73` |
| Original timestamp-proxy output | `3fa6958f3502c67f4e2302714e0f13fb729a401c13fa3663bc29c3f96604403e` |

## What The Numbers Mean

A timestamp gap establishes session-model silence, **not prefix identity or cache
expiry**. A request after a pause can introduce a new prefix; old blocks can also
expire during a busy session. The source uses trace-local hashed 64-token blocks,
shared across main and child requests of a model. Its input is a block-derived
approximation, not billed tokenizer usage; the dataset also filters images,
classifiers, and oversized artifacts. This is a previously examined, selected
233-trace corpus, without held-out accuracy or population uncertainty claims.

Prices are frozen study list rates, not recording-era invoices. The replay treats
all missed input as a five-minute cache write and ignores backend eligibility,
tier, and clock differences. The completion variant changes both block-cache
accounting and timestamp attribution, not merely the denominator. For comparison,
an optimistic implementation that credits future completion timestamps at arrival
would produce $3,789.947120 of attributed rebuilds; it is deliberately excluded
from the main sensitivity because it can warm overlapping requests prematurely.

The product should report observed writes following a pause, keep unavailable
usage unpriced, and use its exact-ID price path. Gaps and modeled attribution do
not establish useful work or a causal benefit from changing TTL, sending traffic,
or otherwise changing the workload.

