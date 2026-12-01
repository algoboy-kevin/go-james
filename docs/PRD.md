---
id: DOC1
title: "james - product requirements"
kind: prd
state: current
summary: "Why james exists, the file-backed machine model, adapters, billed-action gates, the CLI surface and what is still undecided"
links: []
body: ""
---

# PRD: james (draft for owner review)

Draft written 2026-12-01 from the owner's intake and the charter at `/Users/kevin/Documents/Github/quantlab/products/go-james.md`. Repository: `go-james` (`https://github.com/algoboy-kevin/go-james`); binary: `james`. Target release is **not cut** — no version ruling yet. `david init` has not run on this repository; this file carries david's `prd` front matter so it can be adopted without being renamed.

## 1. Summary {#summary}

`james` is a standalone Go CLI that keeps cloud-machine facts as files in a local `~/.james/` store: one machine card per machine, plus config. It reads the cloud through adapters (AWS EC2 and DigitalOcean Droplets first), compares what it sees with what the owner declared, and prints read-only proposals. Billed actions (`start`, `stop`, `sync --apply`) are a two-step: the CLI prints a plan, and the owner must confirm that exact plan before anything is written.

The CLI is the core. A future ops plugin will be a **read-only viewer** over `james <verb> --json`: it will render facts but own none and write none. This is the same shape as `david` behind `hermes-product`. The store is local-only; the repository holds CLI code and product documents, not machine facts.

Status of this document: **draft**. The goals and boundaries below follow owner rulings; the numbered requirements in section 13 are pending requirement work, not yet accepted, and open decisions in section 19 remain open.

## 2. Problem {#problem}

- The current `hermes-ops` plugin keeps machine facts in a SQLite file. An agent that has only the repository cannot read, diff or audit those facts.
- A tracker-style store mixes what the owner **declared** (purpose, keep/throwaway, key pointer, cost source) with what an agent **observed** (state, address, size, uptime, services). Without separate owners for each field, drift is invisible until someone checks.
- Billed actions are easy to trigger from chat. The current rule — print a plan, show it to the owner, wait for the word — needs to live in the CLI, not in a plugin's good intentions.
- Cloud providers differ. Adding a third provider should not require a new command tree, a new state model or a new plugin.
- A viewer that holds its own copy of product truth will diverge from the CLI at acceptance first.

## 3. Users {#users}

| Role | Needs |
|---|---|
| Owner (human) | See which machines are running and what they cost; approve a billed action after seeing its exact plan; declare purpose, cost source and key pointer once. |
| Coding/ops agent | Read machine facts from files; observe cloud state; propose changes without writing; never approve its own billed action. |
| Future ops plugin | Render `james --json` output in a desktop page; hold no state, cache nothing as truth, write nothing. |
| Adapter author | Add a provider by implementing one contract with the same verbs and flags as the existing ones. |

## 4. Goals {#goals}

1. One machine, one file under `~/.james/`, with strict fields and a change log.
2. One owner per fact: declared fields come from `set`, observed fields from `observe` with a required `--how`; derived values are computed, never typed.
3. Read-only observation and sync proposals; a fresh sync is skippable via `--max-age`.
4. Every billed action is a two-step plan with an owner confirmation; no destructive verb, only a terminal `destroyed` state with a reason.
5. One adapter contract for every provider; AWS and DigitalOcean are the first implementations, more will be added over time.
6. Every read verb has `--json`, so the future plugin is a viewer, never a second source of truth.
7. No secret value in a card, note, flag or `--how` text: only a path or a named credential profile.
8. A single static Go binary, installable on the path, with no database, daemon, network dependency at rest or language model.

## 5. Non-goals {#non-goals}

- Not a task tracker. Kanban cards coordinate work; they are not the machine record.
- Not a SSH/tunnel manager, a deploy tool or a config-management system.
- Not a second viewer with its own store. The ops plugin becomes read-only and owns no facts.
- No secret storage, no automatic approval of a billed action, no "destroy" verb.
- No cross-machine state column typed by hand; no percentage or cost figure invented from memory.
- No migration of the existing ops SQLite store until the model is accepted (F6 is proposed, unscoped).
- No `david init` on `go-james` yet — a later, explicitly authorized step.

## 6. The model {#model}

A **store** is a directory at `~/.james/`: config, schemas and one card per machine. `james` finds it by a fixed path or `--store`; it never creates one outside `init`.

| Part | Lives in | Holds |
|---|---|---|
| Machine card | `~/.james/machines/<id>-<name>.yaml` (proposed) | identity, provider/adapter, declared facts, observed facts, change log |
| Config | `~/.james/config.yaml` (proposed) | adapters, active credential profiles, cost sources, freshness defaults |
| Proposal | printed, not stored until applied | proposed field changes with the command that read them |
| Product documents | `go-james/docs/` | why and what, never the machine facts |

Rules:

1. **Declared vs observed.** `set` writes declared fields; `observe` writes observed fields with `--how`. Neither may write the other's fields.
2. **Derived values** (cost/day, stale/mismatch, progress) are computed at read time from a named source; they are never stored as typed truth.
3. **Evidence.** An observed value names the command or API that produced it; "I think" and "probably" are refused.
4. **IDs are not reused.** A machine that goes away moves to a terminal `destroyed` state with a reason, not a deleted file.
5. **Links are relative pointers** to files or named credentials, never secret contents.
6. **The store is local-only.** It is not versioned in the repository; an export verb may be added later.

## 7. States and evidence {#states}

Machine card states are proposed as `draft`, `active`, `stopped`, `destroyed`. Observed freshness is separate: a card is **stale** when its last observation is older than the configured `--max-age`; it has a **mismatch** when a declared build tag differs from the one observed running.

| Rule | Consequence |
|---|---|
| `observe` requires `--how` | an observation without a source is refused |
| Cost rate only from a named source | `api`, `catalog` or `manual`; an unknown rate prints `?`, never a guess |
| A billed action needs a plan id | `start`/`stop` print a plan; `--yes --plan <id>` applies that exact plan or refuses if the cloud changed |
| `UNKNOWN` is not "gone" | a denied cloud read is reported as denied; it never becomes a stopped or absent machine |
| No hand-written derived state | `check` reports a state the card's fields do not support |

## 8. Adapters {#adapters}

An adapter is one provider implementation. Every adapter exposes the same four operations — `observe` (read-only cloud call), `propose` (differences against the cards), `start`, `stop` (both plan-gated) — and accepts the same flag names. Adding a provider means implementing that contract, not inventing a new command tree.

| Adapter | Reads | Flags |
|---|---|---|
| `aws` | EC2 instances: state, address, size, launch time, cost inputs | `--account <profile>`, `--region <region>` (repeatable) |
| `digitalocean` | Droplets: state, address, size, region, cost inputs | `--account <context>`, `--region <slug>` (repeatable) |

Credentials are named profiles/contexts only. No key, token or password appears in a flag, note or `--how` text. Later providers join the same table.

## 9. The workflow loop {#workflow}

1. **Once:** `james init` creates the local store and config; it never overwrites an existing card.
2. **Observe:** `james sync --adapter aws --max-age 24h` reads cloud APIs and prints proposals; nothing is written.
3. **Decide:** `james status` and `james next` say what is stale, mismatched and unblocked; `james check` reports unsupported states.
4. **Act:** `james stop <card>` prints a plan; the owner reads it and only then `james stop <card> --yes --plan <id>`.
5. **Record:** after the action, `observe` records what was actually seen, with the command that saw it.

`status` and `next` are for deciding, not for reporting progress on a card.

## 10. Command line {#cli}

Proposed surface; see the repository README for the description-and-flag tables. Every verb accepts `-h, --help`; every read verb accepts `--json`.

| Command | What it does | Writes |
|---|---|---|
| `james init` | create `~/.james/` and config without overwriting | config, skeleton |
| `james new <adapter> <title>` | scaffold one machine card | one new file |
| `james set <card> <field>=<value>` | change one declared field after its gate | one card |
| `james observe <card> <field>=<value> --how <text>` | record one observed field with its source | one card |
| `james validate [paths]` | check cards against schemas, per file | nothing |
| `james check` | whole-store references, gates, evidence, stale, mismatch | nothing |
| `james doctor` | read-only store health report | nothing |
| `james list`, `show`, `status`, `next`, `adapters` | display and decide | nothing |
| `james sync` | compare cards with cloud APIs, print proposals | nothing |
| `james sync --apply --plan <id> --yes` | apply an exact proposal | cards |
| `james start <card>`, `james stop <card>` | print a plan; apply with `--plan` + `--yes` | cards, cloud state |
| `james version` | print the version | nothing |

Exit codes and `--json` shapes are part of the public surface once 1.0 is cut; before then they are design, not compatibility.

## 11. The future ops plugin {#plugin}

The plugin becomes a read-only viewer: it calls `james <verb> --json`, renders the answer and holds no state between reads. If something the page needs is missing from `james`, that is a missing CLI verb, not a computed value in the browser. The plugin's own product documents stay in its repository; `james` owns machine facts only.

## 12. Agent guidance {#agents}

After `david init` is authorized, the generated `AGENTS.md` block and guides will tell an agent where the store is, which field each verb may write, the two-step action gate and when to stop and ask. Until then, the README's proposed tables and this PRD are the only written contract. No approval-gated AGENTS.md edit is authorized in this round.

## 13. Requirements {#requirements}

Pending requirement work, with priority (M must, S should, C could). These become item files after the model is accepted; they are not yet accepted criteria.

| # | Pri | Statement |
|---|---|---|
| 1 | M | When `james init` runs, it shall create `~/.james/` and its config without moving or overwriting any existing card. |
| 2 | M | `james` shall keep one machine per file and shall write declared fields only through `set`. |
| 3 | M | `james observe` shall require a `--how` text and shall write observed fields only. |
| 4 | M | When `validate` runs, `james` shall report every invalid card with path, field and fix and exit non-zero. |
| 5 | M | When `check` runs, `james` shall report stale cards, mismatches, unsupported states and unresolved references. |
| 6 | M | `james` shall compute cost, staleness and mismatch from a named source and shall never store a guessed rate. |
| 7 | M | `james sync` shall be read-only by default and print proposals naming the command that observed each change. |
| 8 | M | Before any billed action, `james` shall print a plan with an id; applying it shall require `--yes` and that exact id. |
| 9 | M | A denied cloud read shall be reported as `UNKNOWN`, never as an absent or stopped machine. |
| 10 | M | `james` shall provide `aws` and `digitalocean` adapters with the same four operations and the same flag names. |
| 11 | S | Every adapter shall accept `--account` and repeatable `--region`, and no adapter shall accept a secret value. |
| 12 | M | Every read verb shall support `--json` with a documented versioned shape. |
| 13 | S | `james status` shall print counts by state, cost, stale cards, mismatches and the next action. |
| 14 | S | `james next` shall return one action with its reason, files to read and fixed steps, without writing. |
| 15 | S | `james doctor` shall report store health and write nothing. |
| 16 | M | A machine shall not be deleted; it shall move to `destroyed` with a reason and keep its change log. |
| 17 | S (1.1.0) | An export verb shall produce a portable backup of the local store. |
| 18 | S | A fresh cloud read shall be skipped when the last observation is newer than `--max-age`. |
| 19 | M | The binary shall run without a database, daemon, network dependency at rest or language model. |
| 20 | S | A new provider shall be added by implementing the adapter contract, with no change to the verb surface. |
| 21 | M (1.1.0) | When `james adopt` runs with a provider id discovered by sync, `james` shall create one card with observed fields and a truthful `--how`, and shall refuse to overwrite an existing card. |
| 22 | M (1.1.0) | `james` shall compute liveness, watched process/path freshness and service set from observed facts or declared watch fields, shall report `UNKNOWN` when the source is denied, and shall never type those derived values. |
| 23 | S (1.1.0) | `james` shall store key pointer, login user, SSH port and route as declared fields written only by `set`, and shall refuse a credential value in any of them. |
| 24 | S (1.1.0) | When `james import-ops` runs with a path to a frozen ops SQLite store, it shall create one card per machine under `~/.james/` without modifying the source, shall refuse to overwrite an existing card, and shall copy no credential value. |

## 14. Compatibility {#compat}

- Semver starts at 1.0.0. The public surface is the card schema, the verbs, their exit codes and the `--json` shapes. Adding an optional field is minor; removing or renaming one is major.
- `schema_version` in `~/.james/config.yaml` is an integer; an unsupported store is refused with the version to install.
- The store is readable without `james`: cards are YAML and Markdown.
- The repository and the store are separate: a repository checkout contains no machine facts.

## 15. Success measures {#success}

- **No second truth:** at acceptance, the future plugin holds zero machine facts and writes zero files under `~/.james/`.
- **Two-step actions:** every billed action in a seeded set of cases requires a plan id and owner confirmation; zero fire on an ambiguous instruction.
- **Adapters are interchangeable:** a stub third adapter implementing the same contract passes the same test suite as `aws` and `digitalocean`.
- **Agent discovery:** a fresh agent session given only the repository finds this PRD and the README tables without a hint — **UNKNOWN**, not yet measured.
- **Speed:** `check` and `status` wall-clock on a seeded store — **UNKNOWN**, not yet measured.
- No number above is invented to close a measure.

## 16. Risks {#risks}

| Risk | Mitigation |
|---|---|
| Two systems describe the same machine during cutover | one owner per fact; the old store is frozen at cutover; F6 migrates once, never mirrors |
| An agent approves its own billed action | plan id + `--yes` only from the owner; the agent can print a plan but not apply it |
| Store format changed by hand | strict schema, `validate`, change log; no derived value is typed |
| A denied cloud read looks like a stopped machine | `UNKNOWN` is explicit; the denial is named in the output |
| Adapter drift: providers expose different flags | one contract and one flag set; a stub third adapter is a gate |
| Secrets leak into a card or a log | named profiles only; content scan before publication |
| PRD drifts from the charter | the charter owns why/what-for; requirement files own what exactly; pointers, never copies |

## 17. Prior art {#prior-art}

Read from the owner's own systems, not from an external survey.

| Idea | From | Used here |
|---|---|---|
| Product facts as strict files, CLI as the core, `--json` for viewers | `go-david`, `hermes-product` | PRD shape, CLI shape, viewer boundary |
| Declared vs observed fields, `--how` evidence, two-step billed actions | `hermes-ops` plugin (`ops:using-ops`) | card fields and action gate |
| Cloud-provider adapters behind one interface | `go-exchange-connector` | adapter contract and extensibility |
| One charter per product with pointers, never copies | `product-management` skill | charter → PRD → requirements chain |

## 18. Delivery slices {#slices}

| Slice | Contents |
|---|---|
| A | Store, strict card schema, `init`/`new`/`set`/`observe`, `validate` |
| B | Read model: `list`/`show`/`check`/`doctor`/`status`/`next` |
| C | Adapter contract + AWS adapter (read-only sync) |
| D | DigitalOcean adapter; stub third adapter proving the contract |
| E | Plan-gated `sync --apply`, `start`, `stop` |
| F | `--json` contract freeze and the ops plugin as viewer |

The architecture document is a separate deliverable and precedes slice A. No slice is dispatched until the owner rules the charter and names a model.

**Release plan (owner request 2026-12-01).** **1.0.0 — the fleet ledger:** slices A–F, requirements 1–20 (requirement 17 stays deferred here), cards `JMS-3`…`JMS-22`. It deliberately excludes SSH/run, logs, deploy, adopt, liveness, pointer fields, export and import. **1.1.0 — cutover readiness:** requirement 17 promoted to `S` plus new requirements 21–24; card `JMS-19` promoted from deferred and cards `JMS-23`…`JMS-26` in wave G (adopt, liveness/watch fields, pointer fields, one-time ops-store import). Alerts, provisioning, reboot and arbitrary remote commands stay out of both releases unless a new release is opened. This is a **version plan, not a cut**: no tag, no release notes and no owner acceptance have happened.

## 19. Open decisions {#open}

Ruled by the owner (2026-12-01): repository name `go-james`, public; store at `~/.james/` with YAML/Markdown machine cards and config, local-only; Go CLI like david; v1 scope is read model plus plan-gated start/stop/sync; cloud observation calls AWS/DO APIs directly; the future plugin is a read-only viewer over `james --json` and james owns all writes; `david init` is later; the kanban board is `go-james`.

| # | Decision | Default / status |
|---|---|---|
| D1 | Exact card schema and field names | open — one strict YAML file per machine, declared and observed fields kept separate |
| D2 | SQLite vs YAML/Markdown for the local store | **re-opened by owner question, not re-ruled**; YAML/Markdown remains the ruled truth, SQLite only as a derived index if measurement justifies it |
| D3 | Language and CLI shape | ruled: Go, david-like |
| D4 | v1 scope | ruled: read model + plan-gated start/stop/sync |
| D5 | Future plugin role | ruled: read-only viewer |
| D6 | Cloud observation path | ruled: direct AWS/DO API reads |
| D7 | `david init` timing | ruled: later, explicitly authorized |
| D8 | Machine ID scheme and filenames | open — proposed `<provider>-<account>-<id>` with a slug |
| D9 | Cost-rate source policy | carry the ops rule: named source only, `?` when unknown |
| D10 | Destruction semantics | carry the ops rule: no delete, `destroyed` with reason; not re-ruled |
| D11 | Release version and first cut line | version plan drafted 2026-12-01: 1.0.0 = fleet ledger + gated actions (reqs 1–20), 1.1.0 = cutover readiness (reqs 17, 21–24); cut, tag and owner acceptance still open |

## 20. Provenance {#provenance}

Written 2026-12-01 from the owner's intake (verbatim in the charter changelog), the product-management skill, the `go-david` PRD as a structural reference, the `hermes-ops` plugin's operating rules and the README tables on commit `6066045`. No second reader has reviewed it; nothing here authorizes implementation, cloud action or `david init`.
