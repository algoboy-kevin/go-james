---
id: F14
title: "Per-workload versions and the list-row shape for v1.4"
layer: ""
state: in_progress
needs: []
optional_needs: []
specs: ["S9"]
requirements: ["R37", "R38"]
paths: ["internal/model", "internal/schema", "internal/fields", "internal/cmd", "internal/status", "internal/output", "testdata/json", "docs"]
blocked: false
body: "v1.4.0 delivery: a card records one version per workload keyed by name, the mismatch and absent rules run per workload, and every list row carries size and specs."
---

## Outcome

A host that runs gms, gmd, grafana and prometheus is one card that says so: four versions, an
expectation per workload, one finding per drifted workload, and no way to claim both a scalar
build and a list. A fleet reader gets `size` and `specs` on the row it already reads.

## Boundary

No ports, no container identity, no bundled/Prometheus-scraped version discovery, no viewer
change (hermes-ops#16 consumes the row), no operations journal (#73).
