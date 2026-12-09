---
id: S12
title: "v1.6.0 JSON envelope contract"
summary: "One envelope on stdout for every --json invocation, success or failure; the human path is untouched."
state: implemented
requirements: ["R46"]
needs: ["S5"]
paths: ["internal/cmd", "internal/errors"]
blocked: false
body: "Closes go-james#119's sibling defect: `plan --json` prints text on an adapter failure while every other JSON verb emits the envelope."
---

## Contract

### 1. The envelope

Exactly one JSON document on stdout, on both paths:

```json
{"schema":1,"command":"plan","ok":false,"error":{"code":"aws_failed","message":"…","fix":"…"}}
```

- `command` is the verb the operator invoked (`plan`, not `plan start`).
- `ok:false` carries `error` and nothing else; `ok:true` carries the verb's own payload.
- Exit code is non-zero on failure and unchanged from today (1 for a refusal, 2 for a usage error).
- **Nothing else on stdout.** The `james: …` line and the `fix: …` line already go to stderr in
  v1.6.0 and stay there, so a wrapper that captured them still can; a parser that reads stdout gets
  only the envelope. Measured before this contract: stdout is *empty* on a failing `plan --json`, so
  the change is additive — the envelope is new, the text does not move.

### 2. Where the decision lives

One function renders the envelope and one wrapper decides text-vs-JSON, both keyed on the *same*
flag the successful path already uses. No verb implements its own failure printing. The proof is a
test that enumerates every `--json` verb from the command tree and asserts one parseable document on
a failing invocation — a new verb cannot skip it.

### 3. Codes are unchanged

The envelope carries the code the verb already returns (`aws_failed`, `card_not_found`,
`PLAN.NO_PROVIDER_ID`, …). This contract adds no code; inventing one here would duplicate the error
taxonomy S10 just fixed.

### 4. The human path

Byte-identical to v1.5.0: `james: <message>` then `fix: <fix>`. The envelope is additive per surface.
