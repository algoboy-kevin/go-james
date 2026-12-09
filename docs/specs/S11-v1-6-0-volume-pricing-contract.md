---
id: S11
title: "v1.6.0 volume pricing contract"
summary: "Where a per-GB-month volume price lives, how the catalog serves it, and how it reaches per_day without inventing a rate."
state: approved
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

### 5. Open decisions

1. Whether gp3's baseline includes the free 3,000 IOPS / 125 MB/s burst (it does not at the AWS
   price level; this spec prices GB-month only).
2. Whether `set-price` grows a volume form or a separate `set-volume-price` verb is added.

### 6. Scope note

R43's shipped criteria do not move: the declaration, the render and the `?` branch were delivered in
v1.5.0. This contract only supplies the missing input.
