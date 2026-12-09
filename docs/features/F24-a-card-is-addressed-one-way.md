---
id: "F24"
title: "A card is addressed one way"
layer: "cli"
state: shipped
needs: []
optional_needs: []
specs: ["S16"]
requirements: ["R52"]
paths: ["internal/cmd/set.go", "internal/cmd/observe.go", "internal/cmd/resolve", "internal/store"]
blocked: false
body: "v1.7.0: `set` and `observe` accept the id every other verb accepts, and take a whole batch of fields in one atomic call."
---

## Outcome

One resolver for every verb, and a batch write that either applies every assignment or none. Seven invocations to fill one card becomes one.
