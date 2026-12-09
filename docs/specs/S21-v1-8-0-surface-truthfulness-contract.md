---
id: S21
title: "v1.8.0 surface truthfulness contract"
summary: "Hints name real invocations, summaries count what they printed, one predicate decides staleness, ssh renders a host, and one identifier form names a card."
state: implemented
requirements: ["R60","R61","R62","R63","R68"]
needs: ["S19"]
paths: ["internal/cmd","internal/status"]
blocked: false
body: "The contract for what a surface may claim: a hint resolves, a summary counts, a state is decided once, a host is an address, an identifier is an id."
---


## Contract

1. **Hints come from the registry.** A string of the form `run 'james <verb> …'` is rendered from the same
   command tree `cobra` dispatches from, so the token after `james` is a verb that exists and each flag is
   one the verb declares. The build carries a test that walks every such string the binary emits and resolves
   it; a literal hint is the defect R60 exists to remove.

2. **A summary counts what it printed.** The human summary line is computed from the same finding slice the
   renderer walked: `check: no findings` only at zero, otherwise `check: <n> findings` with the warning count
   when findings are warnings. The `--json` envelope reports the same slice, so the two cannot disagree.

3. **One staleness predicate.** `stale(card, now, maxAge)` lives in one package and returns the verdict plus
   the reason. `list`, `status`, `doctor` and `check` call it; none re-derives staleness. A card with no
   `observed.provider_id` is a draft and is never stale, whichever verb asks:

   | card | verdict |
   |---|---|
   | draft, never observed | not stale (draft) |
   | draft, observed but unbound | not stale (draft) |
   | bound, never observed | stale |
   | bound, observation older than max-age | stale |
   | bound, fresh observation | not stale |

4. **A host is an address.** `ssh --print` places `observed.address` in the host position; every other host
   form (jump host, tunnel target) does the same. When no address is recorded the verb exits non-zero and its
   fix names `james observe <id> address=<value>`. A card id is never a hostname, even though `ssh` would
   attempt to resolve it.

5. **One identifier form.** `status` names a card by id on every line; a store path is not a card identity in
   output (it remains a valid *input* to the resolver). Where a path is still useful it is printed as a
   secondary field, never in the identifier position.
