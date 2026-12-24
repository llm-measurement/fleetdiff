# Session Outcome Example

All identities, costs and outcomes here are synthetic. Requires a fleetdiff
build with `--session-outcomes` (planned for v0.17.0), not v0.16.0.

From the repository root:

```sh
fleetdiff investigate --litellm-spend examples/session-outcomes/spend.csv \
  --session-outcomes examples/session-outcomes/outcomes.csv \
  --before-period 2026-10-07 --after-period 2026-10-08
fleetdiff investigate --agentgateway-spend examples/session-outcomes/spend.csv \
  --session-outcomes examples/session-outcomes/outcomes.csv \
  --before-period 2026-10-07 --after-period 2026-10-08 --format json
```

The canonical spend fixture works with either source. It includes context
outside both days so the eligible sessions are not file-edge warnings.

| Same eligible cohort | Before | After |
| --- | ---: | ---: |
| Accepted / eligible sessions | 1 / 2 | 1 / 2 |
| Recorded spend | $3.00 | $6.00 |
| Cost per accepted session | $3.00 | $6.00 |
| Acceptance rate | 50% | 50% |
| Rejected (never accepted) spend | $1.00 | $2.00 |
| Sessions without outcomes, excluded | 1 | 1 |

The unmatched outcome has no session in the entire export. agentgateway has
two recorded retries before and one after; these do not multiply costs.
LiteLLM retry evidence is unavailable even on the same canonical fixture:
the field's presence does not prove that gateway records it.

The cost numerator includes rejected spend. The separately unlabeled $9/$10
does not enter that numerator or acceptance rate. The two context sessions
belong outside the selected days. This example shows accounting, not model
quality, provider billing or a causal improvement.
