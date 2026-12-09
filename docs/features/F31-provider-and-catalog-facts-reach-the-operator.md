---
id: "F31"
title: "Provider and catalog facts reach the operator"
layer: "adapter"
state: planned
needs: []
optional_needs: []
specs: ["S22"]
requirements: ["R64","R65","R66","R67"]
paths: ["internal/adapter","internal/cmd/catalog.go","internal/cmd/sync.go"]
blocked: false
body: "v1.8.0: a provider's cause survives to the operator, catalog views agree on provenance, a recorded image is discoverable, and sync reads each card's own scope."
---

## Outcome

Provider errors carry the provider's code and message and a fix derived from the cause; `catalog list` and `show` agree on a price's source per region; a recorded image is retrievable by its key; `sync` reads each card in its declared region.
