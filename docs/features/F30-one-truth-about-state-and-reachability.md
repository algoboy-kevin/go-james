---
id: "F30"
title: "One truth about state and reachability"
layer: "status"
state: planned
needs: []
optional_needs: []
specs: ["S21"]
requirements: ["R62","R63","R68"]
paths: ["internal/status","internal/cmd/list.go","internal/cmd/doctor.go","internal/cmd/ssh.go"]
blocked: false
body: "v1.8.0: one staleness predicate behind every verb, an ssh line that only ever names a host, and one identifier form per card."
---

## Outcome

`list`, `status`, `doctor` and `check` derive staleness from the same predicate, so a draft is a draft everywhere; `ssh --print` renders the observed address or refuses; `status` names every row by card id.
