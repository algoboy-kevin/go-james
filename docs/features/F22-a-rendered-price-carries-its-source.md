---
id: "F22"
title: "A rendered price carries its source"
layer: "catalog"
state: planned
needs: []
optional_needs: []
specs: ["S14"]
requirements: ["R50"]
paths: ["internal/status", "internal/cmd/list.go", "internal/cmd/show.go", "internal/catalog"]
blocked: false
body: "v1.6.1 patch: the seed prices are synthetic fixtures, and the rendered day cost never said so."
---

## Outcome

A cost built on a fixture is marked as one, a cost built on real inputs is untouched, and `check` names the cards that lean on fixtures.
