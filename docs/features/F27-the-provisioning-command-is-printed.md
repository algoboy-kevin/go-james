---
id: "F27"
title: "The provisioning command is printed"
layer: "adapter"
state: shipped
needs: []
optional_needs: []
specs: ["S19"]
requirements: ["R56", "R57"]
paths: ["internal/cmd/new.go", "internal/adapter", "internal/catalog"]
blocked: false
body: "v1.7.0: the cheapest half of a create verb - print the exact command, with the card id in its tags, that the operator can run and adopt."
---

## Outcome

A draft card yields a runnable provider command whose tags carry its id, so the instance that comes back is recognised by `sync` as that card. james writes nothing to the provider: the last step stays the operator's.
