---
id: "F23"
title: "A draft card is not a broken machine"
layer: "schema"
state: planned
needs: []
optional_needs: []
specs: ["S15"]
requirements: ["R51"]
paths: ["internal/model", "internal/status", "internal/cmd/list.go", "internal/cmd/status.go", "internal/cmd/next.go", "internal/schema/machine.schema.json"]
blocked: false
body: "v1.7.0: a card with no instance yet should report what is missing to launch, not that it is stale."
---

## Outcome

`state: draft` until a provider id binds; every instance-derived judgement is withheld and replaced by the missing-launch-input list; binding flips the rules in the same run. The state is a real schema value, not a rendering trick, so `check` and the gate agree with `list`.
