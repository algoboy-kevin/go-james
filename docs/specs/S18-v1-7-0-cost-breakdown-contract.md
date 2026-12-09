---
id: S18
title: "v1.7.0 cost breakdown contract"
summary: "One derivation, two renderings: the lines that explain a day cost are the lines that compute it."
state: implemented
requirements: ["R55"]
needs: ["S11"]
paths: ["internal/status", "internal/cmd/show.go"]
blocked: false
body: "The contract for `show --why`: every input, its rate, its arithmetic, its source, and what is missing when the total is unknown."
---

## Contract

1. **Structure.** The breakdown is a list of parts: `instance` (rate x 24), `storage` (GB x per-GB-month / 30), each with `rate`, `amount`, `source`. `total` is the sum of parts, computed by the same function that renders `cost/day`.
2. **Text.**
```
cost/day 0.29   (~8.74/month)
  instance  t4g.micro   0.0108/h x 24 = 0.26   source: catalog (set-price)
  storage   10 GB gp3   0.0960/GB-month x 10 / 30 = 0.03   source: catalog (set-price)
  unaccounted: none
```
3. **Unknowns.** A `?` total prints `missing: <field>` per missing input, and exits 0. A part whose rate exists but whose amount cannot be computed (no `size`) prints `missing: size`.
4. **`--json`.** `show --json` gains a `cost` object: `{total, currency_day, parts:[{kind, rate, unit, amount, source}], missing:[...]}`. The existing `cost_per_day` key stays for compatibility.
5. **Source vocabulary** is R50's enum, one word per part: `fixture | probe | overlay | manual`. A fixture
   part renders `source: catalog (fixture)` followed by the fix command from S14 section 3, so the
   breakdown and the one-line cost agree on both the taint and the remedy.
6. **Agreement.** A test asserts `sum(parts.amount) == total` for every fixture card in `testdata`, and that the breakdown's total equals `list --json`'s `cost_per_day` for the same card.

## Open decisions

- **Monthly rate?** Show it in parentheses as a convenience (x30.44), never as a separate computation.
- **Where does the "month" divisor live?** Ruling: one constant, `daysPerMonth = 30`, shared with R44's existing formula; the breakdown must not introduce a second convention.
- **Does `status` echo the breakdown?** No - `show --why` only; `status` keeps its one-line per card.
