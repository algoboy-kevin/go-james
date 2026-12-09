---
id: "F16"
title: "Disk and volume declaration, observation and pricing"
layer: "schema"
state: shipped
needs: []
optional_needs: []
specs: []
requirements: ["R43", "R44"]
paths: ["internal/model", "internal/fields", "internal/catalog", "internal/cmd", "internal/status", "internal/schema", "testdata/json"]
blocked: false
body: "v1.5.0: a card states its disk where it states its size — declared by the owner, observed from DescribeVolumes, rendered instead of 'unspecified disk', and costed in per_day when the volume type has a price."
---

## Outcome

`specs` stops reading "unspecified disk": the disk is declared, observed and priced, so a capture or
storage workload's bill and its real failure mode (a full disk) are visible on the card.

## Boundary

No default disk — absent stays absent and renders `?`, never `0`. No volume lifecycle (attach,
resize, snapshot): declaration, observation and pricing only. The warn-vs-error behaviour when
`DescribeVolumes` is denied is F15/R41's contract and is consumed, not re-derived here.
