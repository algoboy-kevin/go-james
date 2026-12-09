---
id: "F25"
title: "Permissions and capabilities are askable"
layer: "actions"
state: shipped
needs: []
optional_needs: []
specs: ["S17"]
requirements: ["R53", "R54"]
paths: ["internal/gates", "internal/cmd/preflight.go", "internal/cmd/adapters.go", "internal/adapter"]
blocked: false
body: "v1.7.0: the S10 probe table and the capability table become readable before anything is planned or launched."
---

## Outcome

`james preflight <card>` answers can this account do what this card needs on a card that has no instance yet; `james adapters aws` answers what james supports and what an unimplemented verb would require. Both read tables the binary already holds.
