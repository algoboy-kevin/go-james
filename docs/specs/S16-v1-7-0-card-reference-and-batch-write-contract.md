---
id: S16
title: "v1.7.0 card reference and batch write contract"
summary: "One resolver for every verb; `set`/`observe` take a batch of assignments and apply it all-or-nothing."
state: implemented
requirements: ["R52"]
needs: ["S14"]
paths: ["internal/cmd", "internal/store"]
blocked: false
body: "The contract for card addressing and the atomic batch write that replaces seven invocations with one."
---

## Contract

1. **Accepted forms**, in order: exact id; exact name; file name (`aws-web-1-2.yaml`); stem (`aws-web-1-2`); store-relative path (`machines/...`). Ambiguity (two cards matching a name) refuses and lists the candidates - never a silent first match.
2. **Every verb** that takes a card uses this resolver: `set`, `observe`, `show`, `plan`, `start`, `stop`, `destroy`, `adopt`, `preflight`.
3. **Batch.** `james set <card> f1=v1 f2=v2 ...` validates every assignment first (known field, parseable value, legal for the field's ownership class) and writes only if all pass. Unknown field, unparseable value, or a read-only observed field refuses the whole batch, exits non-zero, and names the offending assignment.
4. **One write, one stamp.** A successful batch is one card write with one `change_log` entry listing every field, not N entries.
5. **`observe`** keeps one field per call only if `--how` cannot be shared; otherwise it follows the same batch rule with one shared `--how`.
6. **No read drift.** `show`/`list` bytes are unchanged; the resolver is the only new code path the read verbs touch.

## Open decisions

- **Is the id the canonical form?** Ruling: yes - the id is immutable and is what the errors should echo; the other forms are conveniences.
- **Atomic or best-effort batch?** Ruling: atomic. A half-applied card is harder to debug than a refused call.
- **Does `observe` take a batch?** Ruling: yes, with one `--how` for the call, since the evidence is the same API read.
