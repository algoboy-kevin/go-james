---
id: "F19"
title: "A billed verb only claims what the provider returned"
layer: "adapter"
state: shipped
needs: []
optional_needs: []
specs: ["S13"]
requirements: ["R47"]
paths: ["internal/adapter", "internal/cmd"]
blocked: false
body: "v1.6.0: describe and terminate validate the call's stdout; start and stop believe rc alone, so rc=0 with an intercepted HTML page on stdout writes `state=running`. One helper, four calls."
---

## Outcome

Every billed AWS call — `describe-instances`, `start-instances`, `stop-instances`,
`terminate-instances` — passes its stdout through the same validation before james writes anything. A
call that succeeded but returned something unparseable refuses `bad_json` and leaves the card
byte-identical.

## Boundary

Validation and refusal only. james does not read `CurrentState` out of a start/stop response: state
is an observation, and observations come from `observe`/`describe`, not from a transition reply.
