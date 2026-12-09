---
id: "F15"
title: "Permission preflight for plan-gated verbs"
layer: "actions"
state: planned
needs: []
optional_needs: []
specs: ["S10"]
requirements: ["R41"]
paths: ["internal/cmd/plan.go", "internal/gates", "internal/adapter", "internal/output"]
blocked: false
body: "v1.5.0: before a plan id exists, james proves it can execute the verb — POLICY.MISSING errors, POLICY.PARTIAL warns, CAPABILITY.NOT_SUPPORTED names a scope gap instead of an IAM gap."
---

## Outcome

A plan is a billing contract, so it is only minted when james can honour it. A missing verb-critical
permission is an error with no plan id; a missing optional permission is a warning that leaves the
field unknown; an unimplemented verb has its own code so an operator is not sent to debug IAM for a
gap in james.

## Boundary

No create verb (JMS-52 owns provisioning). `iam:SimulatePrincipalPolicy` is explicitly rejected as
the probe: it needs its own permission and drifts from SCPs, permission boundaries and conditions,
so it can answer yes where the real call answers no. The probe is the real least-privilege call,
recorded as evidence with the plan's TTL.

## Why it is its own feature

The three codes are public surface read by `check`, `next` and the plan gate, and every billed verb
consumes them (start, stop, destroy, and a future create). Attaching this to F4 would pull a shipped
feature back into an open release for a new capability.
