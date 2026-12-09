---
id: S15
title: "v1.7.0 draft state contract"
summary: "A card with no observed provider id is state draft; instance-derived judgements are withheld until one binds."
state: implemented
requirements: ["R51"]
needs: []
paths: ["internal/model", "internal/status", "internal/schema"]
blocked: false
body: "The contract for the draft state: which judgments are withheld, what replaces them, and how binding flips the rules in one run."
---

## Contract

1. **Predicate.** `state: draft` iff `observed.provider_id` is empty and the adapter is one that binds an instance. A card bound by `adopt` or `observe provider_id=...` is never draft.
2. **Withheld.** While draft, these produce no finding and no verdict: staleness (`last_observed`), `derived.liveness`, `derived.freshness`, `derived.service_set`, and day-cost staleness. `cost/day` may still render when the card declares its inputs (a draft can be costed before it exists).
3. **Replaced by.** `status` lists each draft as `draft: <id>  missing: <input>, <input>`, where the inputs are drawn from what a launch needs: `size`, `key_pointer`, `region image`, and `storage_gb` when the operator wants a priced disk. `next` for a draft names the launch command (R56) or the binding step.
4. **Flip.** The instant a `provider_id` is written, the same invocation's later reads apply the bound rules; no second run, no cached state.
5. **Schema.** `machine.schema.json` gains `draft` to the state enum. `check` treats it as legal, not as an unsupported state.

## Open decisions

- **Is `draft` a stored field or derived?** Ruling: derived from `observed.provider_id`, not stored - a stored flag can disagree with the observation.
- **May a draft be stale?** Ruling: no. Staleness is a statement about an observation, and a draft has none; the absence is reported as a missing input instead.
- **Does a draft block `plan`?** Ruling: yes, unchanged - `PLAN.NO_PROVIDER_ID` still refuses a billed plan; what changes is that `preflight` (S17) answers the permission question without one.
