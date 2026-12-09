---
id: S11
title: "v1.6.0 volume pricing contract"
summary: "Where a per-GB-month volume price lives, how the catalog serves it, and how it reaches per_day without inventing a rate."
state: implemented
requirements: ["R44"]
needs: []
paths: ["internal/catalog", "internal/status", "internal/cmd"]
blocked: false
body: "go-james#118's remaining half: R43 shipped the declared disk and the cost formula but nothing supplies a rate, so a declared disk renders per_day '?'. This pins the price source and the two branches."
---

## Contract

### 1. The price lives in the catalog, not in the card

A volume rate is offline, versioned data — the same shape the instance seed already has:

```
volume_types:
  gp3: { per_gb_month: "0.08", region: "us-east-1", source: "seed|user", date: "YYYY-MM-DD" }
```

- Seed + user overlay, the same deep per-region merge instance prices use; `set-price` is the
  existing write path and may be extended, not duplicated.
- The card stores `volume_type` only. It never stores a rate; a rate on a card would be a second
  truth that drifts from the catalog.

### 2. Two branches, both testable offline

| state | `per_day` |
|---|---|
| `storage_gb` and a priced `volume_type` | instance rate + `storage_gb × per_gb_month / 30`, on the same fixed month `monthly_rate` uses |
| a type with no price, or no type, or no instance rate | `?` — never `0`, never a guessed rate |

### 3. Visibility

`james catalog show <type>` prints the rate with its source and date, the way instance rates print,
so an operator can see what the bill was computed from.

### 4. What it does not change

Additive only: `ContractVersion` stays 1 and a card with no disk is byte-identical to v1.5.0. No
volume lifecycle (create/attach/resize), no IOPS or throughput pricing.

### 5. Decisions

1. **gp3's free 3,000 IOPS / 125 MB/s burst is not modelled.** The rate is GB-month only, the same
   granularity the instance seed uses. A disk whose cost is dominated by provisioned IOPS is out of
   scope; it would be a second rate and a second question.
2. **`set-price` grows a volume form — no new verb.** `james set-price gp3 --per-gb-month 0.08
   --region us-east-1` sits beside the instance form, sharing the parser, the date handling and the
   one fix line. Ruled 2026-12-09: a new verb is a new surface to document, a new entry in `--help`
   and a new thing for an operator to remember, for a write path that is already reachable.

### 6. Scope note

R43's shipped criteria do not move: the declaration, the render and the `?` branch were delivered in
v1.5.0. This contract only supplies the missing input.
