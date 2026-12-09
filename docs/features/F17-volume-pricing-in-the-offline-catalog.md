---
id: "F17"
title: "Volume pricing in the offline catalog"
layer: "catalog"
state: shipped
needs: []
optional_needs: []
specs: ["S11"]
requirements: ["R44"]
paths: ["internal/catalog", "internal/status", "internal/cmd"]
blocked: false
body: "v1.6.0: the offline catalog carries a per-GB-month rate per volume type, so a declared disk contributes to per_day instead of rendering '?'. Its own feature because F16 shipped in v1.5.0 and a new requirement must not pull a shipped feature back."
---

## Outcome

`james catalog show gp3` prints a rate with its source and date, and a card that declares
`storage_gb: 10` + `volume_type: gp3` shows a `per_day` that includes it.

## Boundary

Pricing data and lookup only. No volume lifecycle (create/attach/resize), no IOPS or throughput
pricing, no probe, no `ContractVersion` change. The warn-don't-fail behaviour when `DescribeVolumes`
is denied belongs to F15/R41.
