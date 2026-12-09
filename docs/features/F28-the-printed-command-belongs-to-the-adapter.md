---
id: "F28"
title: "The printed command belongs to the adapter"
layer: "adapter"
state: shipped
needs: []
optional_needs: []
specs: ["S20"]
requirements: ["R58","R59"]
paths: ["internal/adapter","internal/cmd/new.go","internal/model","internal/schema/machine.schema.json"]
blocked: false
body: "v1.8.0: provision rendering moves behind the adapter contract, and the inputs it needs become adapter-neutral card fields."
---

## Outcome

Each adapter renders its own handoff command through one method, returning the command plus what it could not resolve and what it assumes; the card carries `provider_key`, `network_group` and `network_subnet`, so a missing input refuses instead of being guessed from a local file stem, and a second provider renders the same card without touching `internal/cmd`.
