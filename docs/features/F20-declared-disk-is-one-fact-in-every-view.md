---
id: "F20"
title: "Declared disk is one fact in every view"
layer: "status"
state: planned
needs: []
optional_needs: []
specs: ["S14"]
requirements: ["R48"]
paths: ["internal/cmd/list.go", "internal/cmd/show.go", "internal/status", "internal/model"]
blocked: false
body: "v1.6.1 patch: #132 - the row that prices a 10 GB disk must not also say the disk is unspecified."
---

## Outcome

Every view of a card reports the declared disk the same way. The observation's own `specs` string stays verbatim (it is provenance), and the declared fields travel beside it, so a `list --json` consumer never parses a sentence for a fact the store already holds.
