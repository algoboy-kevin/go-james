---
id: F13
title: "Card scope, plan and one-read views for v1.3"
layer: ""
state: in_progress
needs: []
optional_needs: []
specs: ["S8"]
requirements: ["R31", "R32", "R33", "R34", "R35", "R36"]
paths: ["internal/cmd", "internal/model", "internal/output"]
blocked: false
body: "v1.3.0 delivery: creation-time scope, legacy migration, machine-readable plans, one-read card views and human CLI ergonomics."
---

## Outcome

Card identity and lifecycle safety from one account/region per card; machine-readable plans and billed envelopes; one-read card views and a scannable human CLI.

## Boundary

No operations/session journal (#73 P0), no instance discovery (#78), no check/doctor --fix (#79), no card comments, no live billed verification.
