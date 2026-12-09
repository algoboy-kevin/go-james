---
id: "F18"
title: "One JSON envelope on every command, including failure"
layer: "contract"
state: planned
needs: []
optional_needs: []
specs: ["S12"]
requirements: ["R46"]
paths: ["internal/cmd", "internal/errors", "cmd/james"]
blocked: false
body: "v1.6.0: F5 pinned the --json read contract for successful reads; a failing `plan --json` still prints `james: ...` text. One envelope, one place, every verb."
---

## Outcome

A `--json` invocation prints exactly one JSON document on stdout — success or failure — and nothing
else. A script that parses stdout never has to sniff for a `james:` prefix.

## Boundary

`--json` surfaces only. The human path keeps its `james: …` / `fix: …` text, which is the surface
operators read. No new error codes: the envelope carries the code the verb already produces.
