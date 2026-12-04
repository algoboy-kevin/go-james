---
id: DOC1
title: "james - product requirements"
kind: prd
state: current
summary: "Why james exists, the file-backed machine model, adapters, billed-action gates, the CLI surface and what is still undecided"
links: []
body: ""
---

# PRD: james (accepted for v1.2.0)

Written 2026-12-01 from the owner's intake and the product charter; accepted 2026-12-02 for the v1.2.0 cut. Repository: `go-james` (`https://github.com/algoboy-kevin/go-james`); binary: `james`. This file is david's `prd` singleton item; `david init` ran on 2026-12-01 with `--no-agents-md` after wave 1 merged at `5e332b9`, and the numbered requirements moved to item files under `docs/requirements/`.

## 1. Summary {#summary}

`james` is a standalone Go CLI that keeps cloud-machine facts as files in a local `~/.james/` store: one machine card per machine, plus config. It reads the cloud through adapters (AWS EC2 and DigitalOcean Droplets first), compares what it sees with what the owner declared, and prints read-only proposals. Billed actions (`start`, `stop`, `sync --apply`) are a two-step: the CLI prints a plan, and the owner must confirm that exact plan before anything is written.

The CLI is the core. A future ops plugin will be a **read-only viewer** over `james <verb> --json`: it will render facts but own none and write none. This is the same shape as `david` behind `hermes-product`. The store is local-only; the repository holds CLI code and product documents, not machine facts.

Status of this document: **accepted**. Owner ruling 2026-12-02: "do what necessary, I trust in your default decision" accepted the PRD for the v1.2.0 cut with the PM defaults recorded in D11 and in the CHANGELOG known-limits block. The goals and boundaries below follow owner rulings; the 30 requirements are owned by per-requirement item files with their own criteria, phase and state, and the open decisions in section 19 remain open except where ruled below.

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
4. Every billed action is a two-step plan with an owner confirmation; a machine that goes away carries a terminal `destroyed` state with a reason. (Amended in wave 14: `destroy` is a real `terminate-instances` call behind an exact-id plan and `--yes`; JMS-50 registers it on the root command as a text-only verb with no `--json`.)
5. One adapter contract for every provider; AWS and DigitalOcean are the first implementations, more will be added over time.
6. Every read verb has `--json`, so the future plugin is a viewer, never a second source of truth.
7. No secret value in a card, note, flag or `--how` text: only a path or a named credential profile.
8. A single static Go binary, installable on the path, with no database, daemon, network dependency at rest or language model.

## 5. Non-goals {#non-goals}

- Not a task tracker. Kanban cards coordinate work; they are not the machine record.
- Not a deploy tool or a config-management system. (Amended in wave 14: `ssh` and `tunnel` exist as verbs over the one process seam; JMS-50 registers both on the root command.)
- Not a second viewer with its own store. The ops plugin becomes read-only and owns no facts.
- No secret storage and no automatic approval of a billed action. (Amended in wave 14: a real `destroy` terminates the planned instance; JMS-50 makes that verb reachable on the root command.)
- No cross-machine state column typed by hand; no percentage or cost figure invented from memory.
- No migration of the existing ops SQLite store until the model is accepted (F6 is proposed, unscoped).

## 6. The model {#model}

A **store** is a directory at `~/.james/`: config, schemas and one card per machine. `james` finds it at the fixed `~/.james` path, resolved from the home directory; `--store` is an `init`-only flag that chooses where a new store is created, and every other verb refuses it as an unknown flag. No verb creates a store outside `init`.

| Part | Lives in | Holds |
|---|---|---|
| Machine card | `~/.james/machines/<id>-<name>.yaml` (proposed) | identity, provider/adapter, declared facts, observed facts, optional owner-declared `watch` block, change log |
| Config | `~/.james/config.yaml` (proposed) | adapters, active credential profiles, cost sources, freshness defaults |
| Proposal | printed, not stored until applied | proposed field changes with the command that read them |
| Product documents | `go-james/docs/` | why and what, never the machine facts |

Rules:

1. **Declared vs observed.** `set` writes declared fields; `observe` writes observed fields with `--how`. Neither may write the other's fields. The four connection fields — `key_pointer`, `login_user`, `port` and `route` — are declared fields written **only** by `set`; a credential value is refused in any of them (req 23, F10). An optional root-level `watch` block declares `paths`, `processes`, `services` and `freshness` for req 22: it is owner intent about what to probe, not an observation (F9). `set` writes those four members too (`watch.paths`, `watch.processes`, `watch.services`, `watch.freshness`; empty clears), so a watch block is never hand-edited; a non-absolute path, an empty element or a non-positive window is refused, and the block has no other writer (req 35).
2. **Derived values** (cost/day, stale/mismatch, progress, and req 22's `liveness`/`freshness`/`service_set`) are computed at read time from a named source; they are never stored as typed truth. The watch section is rendered by `status` and `show`, and both `--json` surfaces carry it as an additive top-level `derived` member (one object on `show`, one row per card on `status`) built from the same computation as the text row; a denied or unparsable probe prints `UNKNOWN` with a stable code and does not change the card (req 35).
3. **Evidence.** An observed value names the command or API that produced it; "I think" and "probably" are refused.
4. **IDs are not reused.** A machine that goes away moves to a terminal `destroyed` state with a reason, not a deleted file.
5. **Links are relative pointers** to key files, never secret contents. A pointer may be store-relative (`keys/your-key.pem`) or home-relative (`~/.ssh/<your-key>.pem`), and it is stored exactly as written. Every pointer the shape rule accepts is a file reference: when it becomes a command argument (the `ssh` and `tunnel` verbs' `-i`) a leading `~` is expanded to the owner's home and a relative path is resolved under the store root (`~/.james`), never the process working directory, so one card names the same file wherever the CLI is run and no resolution is ever stored. There is no provider key name and no key-name lookup. An absolute path is refused, because a card must not encode one machine's layout; a pointer file that is missing at that point is refused then, with `key_pointer_missing`, not when it is set (R23, JMS-64, JMS-65).
6. **The store is local-only.** It is not versioned in the repository; `james export` writes a portable, deterministic tar.gz backup of it, and `import` is not part of this release.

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

An adapter is one provider implementation. Every adapter exposes the same operations — `observe` (read-only cloud call), `propose` (differences against the cards), `start`, `stop`, and the plan-gated `destroy` — and accepts the same flag names. Adding a provider means implementing that contract, not inventing a new command tree. `ssh` and `tunnel` are not provider operations: they are command-layer verbs over the same process seam (`internal/runner`).

| Adapter | Reads | Flags |
|---|---|---|
| `aws` | EC2 instances: state, address, size, launch time, cost inputs | `--account <profile>`, `--region <region>` (repeatable) |
| `digitalocean` | Droplets: state, address, size, region, cost inputs | `--account <context>`, `--region <slug>` (repeatable) |

Credentials are named profiles/contexts only. No key, token or password appears in a flag, note or `--how` text. Later providers join the same table.

The `aws` row is real from wave 14: observation and every billed action run the installed AWS CLI under the resolved profile — an explicit `--account`, else the store config's `adapters[name=aws].account`, else `default` (JMS-68) — through `internal/runner`, the only non-test `os/exec` import site in the module. The `digitalocean` row is still a canned-fact fake (`internal/adapter/digitalocean.go`): no HTTP, no endpoint and no credential, so that row describes the contract it implements, not a live read.

## 9. The workflow loop {#workflow}

1. **Once:** `james init` creates the local store and config; it never overwrites an existing card.
2. **Observe:** `james sync --adapter aws --max-age 24h` reads cloud APIs and prints proposals; nothing is written.
3. **Decide:** `james status` and `james next` say what is stale, mismatched and unblocked; `james check` reports unsupported states.
4. **Act:** `james stop <card> --region <id>` prints a plan; the owner reads it and only then `james stop <card> --region <id> --yes --plan <id>`. `--account`, `--region` and `--how` are the cloud inputs to both halves: with an `aws` card an omitted `--how` defaults to the `ec2:DescribeInstances` read the plan performs, while `--region` is always required. The card may be named the way the read verbs name it — a store path, a file name, a stem or the immutable id.
5. **Record:** after the action, `observe` records what was actually seen, with the command that saw it.

`status` and `next` are for deciding, not for reporting progress on a card.

## 10. Command line {#cli}

Command surface; see the repository README for the description-and-flag tables. Every verb accepts `-h, --help`; every read verb accepts `--json`.

| Command | What it does | Writes |
|---|---|---|
| `james init` | create `~/.james/` and config without overwriting | config, skeleton |
| `james new --adapter <adapter> [--account <profile>] [--region <id>] <title>` | scaffold one machine card; `--account`/`--region` set its immutable scope and `--region` also names the catalog price | one new file |
| `james set <path> <field>=<value>` | change one declared field after its gate | one card |
| `james observe <card> <field>=<value> --how <text>` | record one observed field with its source | one card |
| `james validate <path>...` | check cards against schemas, per file | nothing |
| `james check` | whole-store references, gates, evidence, stale, mismatch | nothing |
| `james doctor` | read-only store health report | nothing |
| `james list`, `show`, `status`, `next`, `adapters` | display and decide | nothing |
| `james sync` | compare cards with cloud APIs, print proposals | nothing |
| `james sync --apply --plan <id> --yes` | apply an exact proposal | cards |
| `james start <card>`, `james stop <card>` | print a plan with `--account`/`--region`/`--how` (for example `james stop <card> --region <id>`); apply that exact plan with `--plan` + `--yes` | cards, cloud state |
| `james destroy <card>` | plan a real terminate-instances destroy; apply with `--yes --plan <id> --reason <text>` | cards, cloud state |
| `james adopt <provider-id>` | create one card from an instance `sync` found but no card owns; refuses an untagged instance or a name another card uses | one card |
| `james import-ops <path>` | read a frozen `hermes-ops` SQLite store read-only and create one card per machine; refuses an existing card and copies no credential value | one card per machine |
| `james ssh <host> [command]`, `james tunnel <host> --local <spec>` | explicit access over the one process seam; `--print` previews the exact argv | nothing |
| `james version` | print the version | nothing |

`show` and `observe` accept a file name, a stem or a card id. Exit codes and `--json` shapes are part of the public surface once 1.0 is cut; before then they are design, not compatibility.

Wave 14 landed `james destroy <card>`, `james ssh <card>` and `james tunnel <card>` behind the same plan, refusal and process-seam rules. JMS-50 registers all three on the root command, so they are part of the surface above. They stay text-only: `destroy` has no `--json` flag, and ssh/tunnel emit no envelope, so none has an output-contract entry. Wave 15 adds `james adopt <provider-id>`, registered on the root command in the same change (JMS-54); it is text-only as well. Wave 15 also adds `james import-ops <path>` (JMS-57): one shot, text-only, no `--json`, with `--dry-run`; it reads a frozen `hermes-ops` SQLite store through the one process seam and writes one card per machine. Wave 15 also adds the `james catalog` group (JMS-60): `list`, `show`, `set-price`, `refresh` and `apply`. `list`, `show` and `refresh` carry `--json` and are on the output contract; `set-price` and `apply` are text-only writes. `refresh --from` accepts a local PATH only — R19 bans network I/O outside the runner seam, so a URL source is refused and no live fetch is claimed. `set-price` writes the user overlay under `~/.james/catalog.json` and never the embedded seed; `apply` enriches one draft without a provider call and refuses to overwrite a declared value. No live AWS or SSH call has been made (JMS-59).

## 11. The future ops plugin {#plugin}

The plugin becomes a read-only viewer: it calls `james <verb> --json`, renders the answer and holds no state between reads. If something the page needs is missing from `james`, that is a missing CLI verb, not a computed value in the browser. The plugin's own product documents stay in its repository; `james` owns machine facts only.

**Authoritative parity source (design ruling 6, recorded in wave 14).** The installed `~/.hermes/plugins/ops` runtime is authoritative for the old plugin's behaviour; `hermes-ops@771a2a9` is the source reference. Three known differences are recorded rather than silently reconciled:

1. The old plugin's installed runtime added `default` to its AWS profile list; the source reference listed only its configured profile. `james` uses the installed behaviour: `default` is the fallback profile, and since JMS-68 a store config may name any profile once instead of passing `--account` on every call.
2. The source reference has an `adopt` live-describe block the installed runtime lacks: `hermes-ops@771a2a9:cli.py:608` (`_adopt_live`), called at `:694`, with the incarnation start in `hermes-ops@771a2a9:store.py:357-382` (`observe_card(..., started_at=)`). The installed `cli.py` has no `_adopt_live`. `james`'s `adopt` verb (JMS-54) reads one instance directly through the AWS CLI path and carries no such block, so the difference is recorded and not carried.
3. The source reference parses `key_name` and `purpose` into its instance facts: `hermes-ops@771a2a9:providers.py:38-39` and `hermes-ops@771a2a9:cloud.py:97-98`. The installed `providers.py` carries neither field. `james`'s AWS parser reads neither, matching the installed runtime.

**Import transport (R24, JMS-57).** The frozen store is read, never converted: `james import-ops <path>` runs the system `sqlite3` through `internal/runner` with `-readonly`, an `immutable=1` file URI, `.mode json` and an explicit column list, so the source's bytes and its journal state are untouched and no `-wal`/`-shm`/`-journal` sidecar appears. This is the allowlist's third program (ARCHITECTURE A12.1) and adds no Go database dependency. The import reads exactly two tables — `card` and the highest-numbered `incarnation` per card — because those are the machine facts `james` owns. The store's `proposal`, `sync_run`, `untracked` and `drift` tables describe the old plugin's queue and derived state; they are not imported, and that is a fourth recorded difference rather than a silent reconciliation: the card model deliberately stores no derived value (PRD §6 rule 2), so importing them would create a second truth. Rates are not imported either (the source stores REAL values, and a card's rate is a decimal string from a named source); a `key_pointer` the R23 pointer shape refuses — an absolute path, say — is dropped and counted, never rewritten, while the store's own `~/.ssh/...` pointer is a storable home-relative pointer and is carried through verbatim (JMS-64). The parts of §11 that describe the plugin as a read-only viewer over `james <verb> --json` remain a future deliverable; only the one-time import has shipped.

## 12. Agent guidance {#agents}

`david init` ran on 2026-12-01 with `--no-agents-md` (GD-20 owns `AGENTS.md`), so no managed `david` block exists in that file; the guides live in `.david/guides/` and point at the items. The README's command tables and this PRD remain the written contract for the CLI.

## 13. Requirements {#requirements}

The 24 requirements are owned by one item file each: `docs/requirements/R1.yaml` through `docs/requirements/R24.yaml`. Each item carries the "shall" in `statement`, its own acceptance criteria (`R1.1`, `R1.2`, …), its priority, its release phase and its state. Criterion states and evidence live in those item files: a 2026-12-01 status walk recorded 40 of 59 criteria as `passed` with cited lines and 19 as `not_run`. This section does not restate them.

This section no longer restates a requirement. The table that used to sit here was removed when the items were created, so this document points at the items instead of copying them.

**Import shipped (JMS-57, 2026-12-02).** R24 closed: `james import-ops <path>` reads a frozen `hermes-ops` SQLite store read-only through the one process seam, writes one card per machine, refuses a card that already exists, drops and counts every credential-shaped value, and lists what it would write under `--dry-run` (`docs/requirements/R24.yaml` now carries R24.1–R24.4 with cited tests). With R21, R22 and R23 already closed, the record is 81 of 81 criteria `passed` and 30 of 30 requirements `done`; F6 is `shipped`. The R19 allowlist amendment that made the read possible (`sqlite3` as the third fixed program, no database dependency) is recorded in `docs/requirements/R19.yaml` and ARCHITECTURE A12.1. No release tag or owner acceptance exists.

## 14. Compatibility {#compat}

- Semver starts at 1.0.0. The public surface is the card schema, the verbs, their exit codes and the `--json` shapes. Adding an optional field is minor; removing or renaming one is major.
- An adapter stays interchangeable behind one contract: `aws` now has a real CLI-backed `observe` plus real `start`, `stop` and `destroy`, and `ssh`/`tunnel` ride the same process seam without a provider-specific command tree. The stub third-adapter gate still applies, and a new provider adds no verb and no card field.
- A provider or gate refusal is a stable code with fixed text: it never echoes provider output, the argv or a credential value, and it returns before the command's single write, so the card is byte-identical after a refusal.
- `schema_version` in `~/.james/config.yaml` is an integer; an unsupported store is refused with the version to install.
- The store is readable without `james`: cards are YAML and Markdown.
- The repository and the store are separate: a repository checkout contains no machine facts.

## 15. Success measures {#success}

- **No second truth:** at acceptance, the future plugin holds zero machine facts and writes zero files under `~/.james/` — **NOT RUN** (the plugin does not exist yet).
- **Two-step actions:** every billed action in a seeded set of cases requires a plan id and owner confirmation; zero fire on an ambiguous instruction.
- **Adapters are interchangeable:** a stub third adapter implementing the same contract passes the same test suite as `aws` and `digitalocean`.
- **Agent discovery:** a fresh agent session given only the repository finds this PRD and the README tables without a hint — **NOT RUN**, not yet measured.
- **Speed:** Measured 2026-12-01 on an arm64 laptop, 3000-card store, warm cache, `/usr/bin/time -p`: `check` 0.48s, `status` 0.84s, `next` 0.49s. No threshold is declared, so this is a measurement, not a pass.
- **Live cloud:** **RUN, partial (2026-12-02, JMS-67/JMS-70).** Against a stopped EC2 instance through a named CLI profile, `sync` detection matched AWS metadata, billed `start` and `stop` applied only with exact plan ids, a wrong plan id left card bytes identical, `james ssh` returned real remote output, and `james tunnel` forwarded a local port to a host service. The instance was returned to `stopped`. NOT RUN live: `destroy`, `sync --apply`, `check`/`list` AWS reads, catalog URL refresh; these are written down in CHANGELOG and remain open on the board. No number above is invented to close a measure.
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

**Release plan (owner request 2026-12-01).** **1.0.0 — the fleet ledger:** slices A–F, requirements 1–20 (requirement 17 stays deferred here), cards `JMS-3`…`JMS-22`. It deliberately excludes SSH/run, logs, deploy, adopt, liveness, pointer fields, export and import. **1.1.0 — cutover readiness:** requirement 17 promoted to `S` plus new requirements 21–24; card `JMS-19` promoted from deferred and cards `JMS-23`…`JMS-26` in wave G (adopt, liveness/watch fields, pointer fields, one-time ops-store import). Alerts, provisioning, reboot and arbitrary remote commands stay out of both releases unless a new release is opened. **Added to 1.1.0 by owner ruling 2026-12-01:** F12 (AWS CLI integration, access and offline instance catalog) with R25–R30 and S7 — AWS CLI reads via the resolved profile (`default` when the store configures none; JMS-68), plan-gated start/stop and real terminate, explicit ssh/tunnel, and a versioned offline spec catalog that enriches drafts with zero provider calls. This is a **version plan, not a cut**: no tag, no release notes and no owner acceptance have happened.

## 19. Open decisions {#open}

Ruled by the owner (2026-12-01): repository name `go-james`, public; store at `~/.james/` with YAML/Markdown machine cards and config, local-only; Go CLI like david; v1 scope is read model plus plan-gated start/stop/sync; cloud observation calls AWS/DO APIs directly; the future plugin is a read-only viewer over `james --json` and james owns all writes; `david init` was ruled later and ran on 2026-12-01 after wave 1 merged (`5e332b9`) with `--no-agents-md`; the kanban board is `go-james`.

| # | Decision | Default / status |
|---|---|---|
| D1 | Exact card schema and field names | open — one strict YAML file per machine, declared and observed fields kept separate |
| D2 | SQLite vs YAML/Markdown for the local store | **re-opened by owner question, not re-ruled**; YAML/Markdown remains the ruled truth, SQLite only as a derived index if measurement justifies it |
| D3 | Language and CLI shape | ruled: Go, david-like |
| D3b | CLI framework, YAML library, test harness | ruled 2026-12-01 under owner "do it": cobra v1.10.2 + pflag v1.0.9, go.yaml.in/yaml/v3 v3.0.6, Go `testing` with injected writers; recorded in the charter D3b row and JMS-3's `RULING` comment |
| D4 | v1 scope | ruled: read model + plan-gated start/stop/sync |
| D5 | Future plugin role | ruled: read-only viewer |
| D6 | Cloud observation path | ruled 2026-12-01 under owner "amend D6 to AWS CLI via default profile", amended again in wave 14 (JMS-48): AWS observation and every billed AWS action run the installed AWS CLI; no credential value is stored, printed, logged or passed as a secret; the process seam is one package, `internal/runner`, the only non-test `os/exec` import site in the module. Amended by JMS-68 (2026-12-02): the profile is resolved once per command — an explicit `--account`, else the `account` of `~/.james/config.yaml`'s adapter named `aws`, else `default` — so the fixed profile is now only the fallback |
| D7 | `david init` timing | ruled: later, explicitly authorized; ran 2026-12-01 after wave 1 merged (`5e332b9`), with `--no-agents-md` |
| D8 | Machine ID scheme and filenames | **ruled 2026-12-02** for `adopt`, and the filename half for every verb — see the D8 ruling below; the `<provider>-<account>-<id>` proposal is withdrawn |
| D9 | Cost-rate source policy | carry the ops rule: named source only, `?` when unknown |
| D10 | Destruction semantics | amended in wave 14 (JMS-48): a machine that goes away keeps its id, change log and a terminal `destroyed` state with a reason, and `destroy` is a real `terminate-instances` call behind an exact-id plan, `--yes` and a required `--reason`; the card file is never deleted, and JMS-50 registers the verb on the root command |
| D11 | Release version and first cut line | **ruled 2026-12-02 (PM default accepted by owner):** `v1.2.0` is the first tag. It contains the planned 1.0.0 fleet ledger and 1.1.0 cutover readiness plus the pre-cut contract amendments R25/R27/R28/R29. 1.0.0 and 1.1.0 were never tagged, so there is no earlier released contract; a patch bump would misstate the amended requirements. D6 was amended to a configurable AWS profile and R29 gained front-door runner evidence before the cut. |

**v1.2.0 cut ruling (owner, 2026-12-02).** The owner's "do what necessary, I trust in your default decision" accepted the PRD, the version above, and the measured-acceptance deferrals recorded in CHANGELOG. Deferred items remain visible as known limits and as open board cards; none is silently dropped.

**D8 ruling (owner, 2026-12-02).** Recorded verbatim as the decision of record:

> A card's name is human-chosen. `new` takes `--name`. `adopt` derives the name from the instance's `Name` tag, slugified (lowercase, non-alphanumerics collapsed to one '-', trimmed); an instance with no `Name` tag — or one whose tag slugifies to empty — is REFUSED with a stable code rather than given an id-derived fallback, because an opaque name is worse than a refusal you can fix in the console. `--name` overrides the derived slug. Two adopted instances that slugify to the same name are a refusal, never a silent suffix.
>
> Filenames stay `<name>.yaml` / `<name>.md`. A provider id never appears in a filename: it lives in `observed.provider_id`, so the store stays portable and a card can be renamed without losing the link to the machine it describes.

As implemented by `adopt` (JMS-54): the chosen name is slugified into the card id and the file stem, so a card is written as `<slug>.yaml`; `validate` requires `id` to equal the stem, so the filename and the id cannot drift apart, and no filename carries a provider id. `new` keeps taking the human-chosen title positionally — its flag surface is unchanged by this ruling. `adopt` refuses an untagged instance with `untagged_instance`, a name another card uses with `name_taken`, and a provider id a card already carries with `already_adopted` (before the provider is called).

**Historical v1 release note (superseded by the published v1.2.0 CHANGELOG).** "AWS observation now runs the installed AWS CLI under a named profile; no credential value is stored, printed or passed as a secret; billed actions remain two-step and plan-gated; `destroy` really terminates an instance behind an exact-id plan and `--yes`; SSH and tunnel are available through the same process seam. Any provider refusal is a clear, stable error and leaves the card unchanged." D11 is now ruled: v1.2.0 is the first tag.

**UNRELEASED — known limitations (JMS-30, 2026-12-01; R19 closed by JMS-34).** The status walk advanced 40 of 59 criteria to `passed` with cited test lines and green wave CI; with the approved spec set S1–S6 (`implemented`) now linked, 18 requirements reached `done` and R19 stayed `in_progress`. R19 closed on 2026-12-01: `internal/release/offline_test.go` now carries both criteria — a static import and `go.mod` guard, plus an offline store round trip over the built binary with no database file, socket or surviving child — taking `passed` to 42 of 59 criteria and `done` to 19 requirements. Five requirements stayed `draft` at that walk (R17, R21–R24). Six delivered features (F1–F5, F7) are `shipped`; F1 is no longer held back by R19. Criteria `not_run` at that walk were R17.1–R17.2 (export, 1.1.0), R21.1–R21.3, R22.1–R22.5, R23.1–R23.3 and R24.1–R24.4 (all 1.1.0 work, not built). Measured acceptance in §15 remains open: one wall-clock measurement is now recorded there, and the agent-trial and live-cloud measures are still not run. No release tag or owner acceptance exists.

**R21 closed (JMS-54, 2026-12-02).** `james adopt <provider-id>` landed registered on the root command and reads one instance through the existing AWS CLI read path; R21.1–R21.3 now cite the adopt tests. At this commit `david status` reports 72 of 81 criteria `passed` and 28 of 30 requirements `done`, with two requirements `draft` (R22, R24) and 9 criteria `not_run`; F8 is `shipped`. No live AWS call was made for this evidence: every case injects a fake process seam.

**Docs/CLI alignment (JMS-33, 2026-12-01).** The README status line, the §6 store path, the §10 `new`/`set`/`validate` lines and the ARCHITECTURE A7 exit-code map were corrected to the shipped binary's measured behaviour; measured acceptance stays open.

**Export shipped (JMS-58, 2026-12-02).** R17 closed. `james export [--out <path>] [--dry-run] [--force]` writes one gzip-compressed tar of the fixed `~/.james` store under store-relative names, defaults to `./james-export-<UTC timestamp>.tar.gz`, refuses an existing file without `--force`, and is text-only: no `--json`, no archive on stdout. Determinism is structural — sorted entries, epoch tar mtimes, cleared ownership and a zeroed gzip header — and proved by two runs over one fixture store producing identical bytes (`internal/cmd/export_test.go:178`); a fixture export untarred into a clean directory validates with no findings. This moves the record above from the JMS-30 counts to 69 of 81 criteria `passed`, 27 requirements `done` and F11 `shipped`; three requirements stay `draft` (R21, R22, R24), and `import` is still unbuilt (F6/R24). No release tag or owner acceptance exists.

## 20. Provenance {#provenance}

Written 2026-12-01 from the owner's intake (verbatim in the charter changelog), the product-management skill, the `go-david` PRD as a structural reference, the `hermes-ops` plugin's operating rules and the README tables on commit `6066045`. No second reader has reviewed it; nothing here authorizes implementation or cloud action. `david init` ran on 2026-12-01 (owner ruling, after wave 1 merged at `5e332b9`) with `--no-agents-md`; the requirements and features now live in the item files.
