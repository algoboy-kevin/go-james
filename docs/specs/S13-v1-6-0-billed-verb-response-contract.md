---
id: S13
title: "v1.6.0 billed-verb response contract"
summary: "What a billed AWS call must validate before james writes a card, and what a refusal may not claim."
state: implemented
requirements: ["R47"]
needs: ["S7"]
paths: ["internal/adapter", "internal/cmd"]
blocked: false
body: "The ruling for JMS-62: start/stop validate stdout like describe/terminate do, and a transition reply is never used as an observation."
---

## Contract

### 1. The rule

A billed call is trusted only when **all three** hold: rc is 0, stderr carries no error line, and
stdout parses as JSON. Otherwise the verb refuses with `bad_json` (same code the other legs already
use — one failure, one code) and the card is not written.

Why rc alone is not enough: the AWS CLI exits 0 when something other than the API answered — a
corporate/Tailscale-side intercepting proxy returning a 200 HTML page, a wrapper script, a truncated
stream. In that case rc=0 describes the transport, not the instance, and james would stamp
`state=running` on a machine nobody started.

### 2. One helper

`validateStdout(call, stdout, stderr, rc) error` lives once in `internal/adapter` and is called by all
four billed paths. The test table-drives all four with garbage stdout, so a future call cannot
reintroduce the asymmetry.

### 3. A transition reply is not an observation

`StartingInstances[].CurrentState.Name` is deliberately **not** written to the card. A start reply
says `pending`, which is a transient the card model has no state for, and the moment you trust it you
have two sources of truth for `state`. The card's state stays what `observe` saw; the killed
alternative is recorded here so the next reader does not "fix" it back.

### 4. What a refusal may claim

`bad_json` on a start means *"james could not verify the call"* — not *"the instance failed to start"*.
The message says the machine's state is unknown and names the AWS call to run by hand; the fix line
points at `james observe` to re-read it.

### 5. Idempotence

A refusal writes nothing, so re-running the same plan after the CLI behaves is safe. The plan id is
not consumed by a refusal.
