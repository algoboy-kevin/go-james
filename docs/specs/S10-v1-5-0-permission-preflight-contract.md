---
id: S10
title: "v1.5.0 permission preflight contract"
summary: "Draft v1.5.0 contract: POLICY.MISSING, POLICY.PARTIAL and CAPABILITY.NOT_SUPPORTED — where each fires, how it is probed, and what an escape hatch stamps on the plan."
state: implemented
requirements: ["R41"]
needs: []
paths: ["internal/cmd/plan.go", "internal/gates/", "internal/adapter/"]
blocked: false
body: "go-james#119. This spec pins the three codes, the probe, the recorded observation and the escape hatch, because the codes are public surface read by check, next and the plan gate."
---

## Contract

### 1. Three codes, one meaning each

| situation | behaviour | code |
|---|---|---|
| a permission the verb needs (`ec2:RunInstances`, `StartInstances`, `TerminateInstances`, `DescribeInstances` to prove state) | error at `check`/`plan`, non-zero exit, **no plan id**, names the action and scope | `POLICY.MISSING ec2:RunInstances` |
| a permission that only fills an optional field (`DescribeVolumes` → disk, pricing lookups) | warning, the field stays `unknown`, `per_day` shows `?` | `POLICY.PARTIAL` |
| a capability james does not implement (create today) | error, distinct code, never an IAM hint | `CAPABILITY.NOT_SUPPORTED` |

The POLICY/CAPABILITY split is load-bearing: conflating them sends an operator to debug IAM for a
gap in james.

### 2. Where each fires

- `james check` — surfaces the finding so `next` can name the grant.
- `james plan <verb>` — the authoritative gate: no plan id when a verb-critical preflight fails.
- `james <verb> --yes --plan <id>` — never re-checks policy; the plan carries the preflight result
  and its expiry. A policy change between plan and apply surfaces the provider error verbatim and
  leaves the card in its pre-apply state.

### 3. The probe is the real call

- `ec2:RunInstances` → `run-instances --dry-run` with a real AMI and type: `DryRunOperation` =
  permitted, `UnauthorizedOperation` = `POLICY.MISSING`.
- `ec2:DescribeVolumes` → `describe-volumes --max-items 1 --region <scope>`.
- Reads are cheap and side-effect free. No indefinite caching.
- `iam:SimulatePrincipalPolicy` is rejected: it needs its own permission (absent today) and can
  answer yes where the real call answers no.

### 4. The probe is evidence

Recorded as a `change_log` observation (`verb: preflight`, `how: <the command>`), with a TTL that
matches the plan's `expires_at`, because policies change.

### 5. Escape hatch

`--best-effort` downgrades `POLICY.MISSING` to a warning but stamps the plan
`permissions: unverified` and requires an explicit `--yes`, so the ledger records the risk the
operator accepted. `CAPABILITY.NOT_SUPPORTED` is never downgradable.

### 6. Rulings (owner-delegated, 2026-12-09)

The four questions this draft opened are decided. The owner delegated them ("I trust your default
decision") because the same person runs the tool, so the defaults below are the contract.

1. **`--best-effort` is per-verb**, e.g. `plan start --best-effort`. A global flag would weaken
   every verb at once from the root command, and the risk an operator accepts belongs to the one
   plan they are minting.
2. **No probe cache.** Every `plan` probes; after a plan exists its `expires_at` governs apply. The
   probes are cheap, side-effect-free reads, and a cache that outlives the plan would turn a stale
   "allowed" into a billing guarantee it never earned.
3. **A fix line names the action only** (`ec2:StartInstances`), never an ARN. The probe proves the
   permission, not the resource: an ARN we did not exercise is a scope claim we cannot verify, and
   a verbatim ARN copied from a provider error binds the message to one provider's wording.
4. **`check` probes only for a declared billed intent** — a card with an `observed.provider_id`, or
   one whose state targets running/stopped. Unconditional probing would put a network dependency
   into a tool that R19 guarantees runs without one at rest, and every `check` in CI would make AWS
   calls.

### 7. Consequences for the callers

- `R41` may move to `approved` off this spec; the codes land in `internal/` when the implementation
  card runs, so `grep -rn "POLICY\.|CAPABILITY\."` is still empty until then.
- `R43` (disk) consumes ruling 4: `DescribeVolumes` absent is `POLICY.PARTIAL`, and its warning only
  surfaces on a card that declares a billed intent.
