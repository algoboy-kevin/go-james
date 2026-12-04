---
id: DOC2
title: "james — architecture and task decomposition"
kind: "architecture"
summary: "Module layout, CLI framework, strict YAML, field ownership, gates, adapter contract, plan-gated actions, testing and release decisions for the file-backed machine store"
state: "current"
links: [PRD.md]
body: ""
---

# james — architecture and task decomposition

**Verdict (design only).** A single static Go CLI with pure inner packages and pluggable provider adapters is feasible against the [PRD](PRD.md) and the charter (`/Users/kevin/Documents/Github/quantlab/products/go-james.md`, a local quantlab document, not part of this public repo). This document is the technical design that precedes slice A; it assigns every PRD §13 requirement (1–20) to a task. No product code exists yet, so nothing here is claimed to compile and no command output is claimed to have run.

**Scope and public-content statement.** This document is written for a public repository. It contains no secret values and no card, flag, note or `--how` text with a credential in it. Field and flag names are quoted from the [PRD](PRD.md), the repository README and the `ops:using-ops` reference; identifiers that are *proposed* here are labelled `Choice` or `[DESIGN]` and are not new requirements. Personal-looking strings (`~/.james/`, `github.com/algoboy-kevin/go-james`) are fixed by the PRD and charter.

**Evidence marks.** `[PROBED]` = a command I ran and whose real output is in this document; `[READ]` = a source file I read; `[DESIGN]`/`Choice`/`Rejected`/`Cost` = a design judgement, not a measurement; `[UNVERIFIED]` = not checked; `UNKNOWN` = the value is deliberately not invented. Design judgements are bounded by the PRD; where the PRD is silent, the item is recorded as open (D1–D11), never silently decided.

**Binding inputs.** [PRD §§6–10, 13, 18, 19](PRD.md); the repository `README.md` command/flag/adapter tables; the charter (`/Users/kevin/Documents/Github/quantlab/products/go-james.md`, a local quantlab document, not part of this public repo) F1–F7 and D1–D11 (pointers only, never a second copy of a requirement); `go-david/docs/ARCHITECTURE.md` as structure only; the `hermes-ops` plugin skill `ops:using-ops` for field semantics, `--how` evidence and the two-step action rule. Toolchain probed: `go version go1.26.5 darwin/arm64` `[PROBED]`. Repository at task time held only `README.md` and `docs/PRD.md`; no `go.mod`, no product source, `docs/ARCHITECTURE.md` absent `[PROBED]`.

---

## A1. Module path, Go version, layout

**Choice.** Module `github.com/algoboy-kevin/go-james` `[READ: charter "Repo" line; PRD §13]`, binary `james` `[READ: PRD §1]`, `go 1.26` directive (installed toolchain is go1.26.5 `[PROBED]`). No `go.mod` exists yet `[PROBED]`; creating it is task JM-1. Layout below. The rule, carried from the go-david reference structure, is that parsing, schema validation, field-ownership checks, state gates, `next`, `status`, derived-cost computation and proposal generation are **pure**: they take bytes/values and a `Store` interface and never call `os`, `net`, `time.Now`, `os/exec` or `os.Stdout`. Only `cmd/james` performs file, cloud and stdout I/O. No package-level mutable state.

Package ownership (one line each; gate commands name these exact import paths) `[DESIGN]`:

- `cmd/james` — dispatcher, flag parsing, per-verb I/O, cloud execution, stdout/stderr, exit codes, TTY checks and atomic writes.
- `internal/model` — Go types for machine card, config, proposal, plan and finding.
- `internal/yamlio` — pure front-matter split, strict `Node` decode, alias/anchor and ambiguous-scalar bans.
- `internal/schema` — `go:embed` of one JSON Schema per file type, written unchanged into `~/.james/schema/` by `init`.
- `internal/validate` — pure per-card validation: enums, ID form, ID-versus-filename, field ownership, problem + fix text.
- `internal/store` — read-only `Store` interface (`List`, `Read`) supplied by the command layer; no concrete I/O.
- `internal/fields` — pure declared/observed/derived ownership tables and the single-writer rule (A4).
- `internal/gates` — pure state-transition tables, evidence resolver and stale/mismatch checks (A5, A6).
- `internal/adapter` — the provider contract (A8); no concrete cloud code.
- `internal/propose` — pure diff of observed cloud facts against declared card fields.
- `internal/next` — pure rule-ordered action engine with fixed step text.
- `internal/status` — pure counts, derived cost and dashboard lines.
- `internal/output` — pure compact-line and versioned-JSON formatters.
- `internal/ids` — pure next-free-ID allocation given existing filenames.

**Rejected.** A single `main.go`: it cannot satisfy the pure-logic rule or the table-driven test requirement. Letting `internal/*` call `os` or the cloud SDK directly: it makes the "no write outside `~/.james/`" assertion impossible to prove as a unit test.

**Evidence.** Layout rule mirrors the go-david reference `[READ: go-david/docs/ARCHITECTURE.md A1]`; one-file-per-machine and no-database-at-rest rules `[READ: PRD §§4, 6, 14]`.

**Cost.** Fourteen packages plus a `Store` indirection add plumbing; every verb needs a thin command-layer adapter. Whether this stays near a few hundred changed lines per task is `UNKNOWN` `[UNVERIFIED]` until tasks are implemented.

---

## A2. CLI framework

**Choice.** A CLI framework owns the verb surface: command registration, flag parsing (interspersed flags, `--` terminator, repeatable `--region`) and help/usage. One `newRootCmd(stdout, stderr)` binds every command to injected writers; `Execute` receives args explicitly; `SilenceErrors`/`SilenceUsage` are set so the tool prints nothing unchosen. `cmd/james/exit.go` maps framework errors and `*cliError` to A7's 0/1/2. D3b is **ruled**: cobra v1.10.2 with pflag v1.0.9, adopted under the owner's 2026-12-01 "do it" and recorded in the charter and JMS-3's `RULING` comment.

**Rejected.** Hand-rolling a dispatcher and an interspersed-flag splitter when a maintained framework exists: it re-implements help, completion and flag parsing that a framework gives for free (the go-david GD-37 ruling, cited as reference only `[READ]`). Cobra is now the ruled choice; the rejection stands.

**Evidence.** The verb/flag surface is fixed by README's two tables and PRD §10 `[READ]`. Cobra v1.10.2 and pflag v1.0.9 are the declared dependencies; binary-size comparisons remain `UNKNOWN` `[UNVERIFIED]` because no size figure was measured.

**Cost.** A framework adds runtime modules; help text becomes the framework's. Flag names, compact/JSON bytes and every golden are independent of the framework choice; that choice is now fixed as cobra/pflag (D3b).

---

## A3. Strict YAML and schemas

**Choice.** Machine cards are strict YAML with david-style front matter and an optional Markdown body `[READ: charter D1; PRD §§6, 14]`. Decode with a `KnownFields(true)`-style strict node walk that rejects unknown fields, duplicate keys, alias/anchor nodes, tabs, non-mapping roots and ambiguous plain scalars (YAML-1.1 boolean words, decimal-looking strings). One JSON Schema per file type is `go:embed`-ed and written unchanged by `init`; a build-time drift test compares `required`, `enum`, `pattern` and `additionalProperties` in the schema against the Go tables `[DESIGN, structure copied from go-david A3/A4]`. The YAML library is ruled (D3b): go.yaml.in/yaml/v3 v3.0.6 with `KnownFields(true)`, implemented by JM-2. The drift test compares the embedded schemas with the Go tables.

**Rejected.** Generating structs from schemas or adding a runtime JSON-Schema validator: both keep the shipped schema files *and* add a dependency, so neither removes the drift problem (go-david A4 reasoning, reference only `[READ]`).

**Evidence.** "Cards are YAML and Markdown and readable without james" `[READ: PRD §14]`; "one strict YAML file per machine, declared and observed fields kept separate" `[READ: PRD §19 D1]`; strict-schema and `validate` rules `[READ: PRD §§4, 13 req 4]`.

**Cost.** Two representations (schema + Go struct) must be kept in step; the drift test protects only the fields it compares. A new field is edited in schema, struct, template and test in the same task.

---

## A4. Machine-card model and field ownership

**Choice.** One card per machine at `~/.james/machines/<id>-<name>.yaml` (proposed filename) with identity, provider/adapter, declared facts, observed facts and a change log `[READ: PRD §6]`. **Exactly one writer per field** — this is the central invariant `[READ: PRD §6 rule 1; ops:using-ops "Two verbs, two kinds of truth"]`:

| Owner | Field class | Fields (from source) | Written by |
|---|---|---|---|
| Declared | owner intent | purpose, notes, keep/throwaway, key pointer, login user, port, route, cost rates + `rate_source`, desired build tag | `set` only |
| Watch | root-level declared block | `watch.paths`, `watch.processes`, `watch.services`, `watch.freshness` (R22/R35) | `set` only |
| Observed | what was seen | state, address, size, specs, running build tag, provider incarnation id | `observe` only (with `--how`) |
| Derived | computed at read time | cost/day, `stale`, `mismatch`, progress; `liveness`, `freshness`, `service_set` (R22) | nobody typed — computed by A5 |

Field names above are the carried `hermes-ops` semantics `[READ: ops:using-ops §§"Two verbs", "Money", "Never store secrets"]`; their exact james spellings are D1 (open) and are not fixed as new truth here. `internal/fields` encodes this table once. `set` writing an observed field, or `observe` writing a declared field, is **refused** with the exact retry command and no write `[READ: PRD §6 rule 1; ops:using-ops "Using the wrong verb is refused"]`. No field has two owners; derived values have no human writer at all `[READ: PRD §6 rule 2]`.

The four connection fields are `key_pointer`, `login_user`, `port` and `route`. They are declared fields with `set` as their only writer; `new` and `observe` cannot write them. `key_pointer` is a relative path, never key contents and never a provider key name: a store-relative path (`keys/tokyo.pem`) and a home-relative one (`~/.ssh/kevin-tailscale-tokyo.pem`) are both storable, while an absolute path is refused because a card must not encode one machine's layout. The card stores either spelling verbatim; `ssh` and `tunnel` resolve it only at argv-build time, through the one R23 shape rule (`model.IsKeyPointerPath`), so every accepted pointer becomes `-i <resolved path>` and no accepted shape can be silently left without the flag. Resolution is `~`/`~/…` → the owner's home (`os.UserHomeDir`) and a relative path → the store root (`~/.james`), never the process working directory, so a card names the same file wherever the CLI runs and nothing is stored resolved. A pointer file that is missing when it becomes an `-i` argument is refused then with the stable `key_pointer_missing` code, before any process runs, and `set` deliberately checks no existence. A value the shape rule refuses is refused by both verbs with `key_pointer_not_a_path` rather than dropped. `port` is a number from 1 to 65535. A credential-shaped value is refused in any of the four with the existing stable `secret_value_refused` code `[READ: PRD §6 rules 1 and 5, §13 req 23; F10/R23; JMS-64, JMS-65]`. These fields were already present in `model.DeclaredFields`; R23 pins their writer and value rules without a schema version bump.

R22 adds a separate, optional root-level `watch:` block to the card schema: `paths`, `processes` (process matchers), `services` (service names) and `freshness` (a positive Go duration, e.g. `30m`). It is owner declaration — what a read verb should probe — not an observation and not a derived value: no probe result is typed into it. It sits beside `declared`/`observed` rather than inside `DeclaredFields`, so the A4 ownership table, the A3 drift checks and the shipped embedded schema stay exact; adding this optional member does **not** move `schema_version`. Cards without `watch` decode unchanged. `set` refuses `liveness`, `freshness` and `service_set` with `derived_field_typed` before reading a card; `validate` and `check` report the same code for a typed copy `[DESIGN, R22; PRD §6 rule 2]`.

R35.1 makes that block declarable from the CLI instead of by hand-editing YAML. `set` accepts `watch.paths`, `watch.processes`, `watch.services` and `watch.freshness`; the list members take comma-separated values and an empty value clears its member (the block disappears when the last member is cleared), and every accepted write appends the ordinary `set` change-log entry. The four members are rows of the A4 table under a `watch` owner whose only writer is `set`, so `observe` cannot write them, `fields.Names(Declared)` — and the A3 schema drift check that compares it with the shipped schema — stays exact, and `validate`/`check` accept the change-log entry `set` records. A watched path must be absolute, because the probe hands it to remote `stat` as a single argv element where no shell expands `~` or a relative spelling; a non-absolute path, an empty list element, and a non-positive or unparsable window are refused with the existing `watch_invalid` code, and a credential-shaped element with the existing `secret_value_refused` code, all before the card is read or written. R35.2 exposes the values those members make computable as an additive top-level `derived` member on `show --json` (one object) and `status --json` (one row per selected card), carrying `card`, `liveness`, `freshness` and `service_set`, populated from the same `status.Derive` result the text row prints. `derived_findings` is unchanged, and because the member is additive `ContractVersion` stays 1; the two goldens `testdata/json/show.json` and `testdata/json/status.json` move in that one named way `[DESIGN, R35; PRD §6 rules 1 and 2]`.

**Rejected.** A union struct with nullable fields for all three classes: it hides the single-writer rule and makes the ownership drift test harder to keep exact. Storing derived state as typed truth: explicitly ruled out `[READ: PRD §§6 rule 2, 13 req 6]`.

**Evidence.** Declared/observed split, `--how` requirement and refusal message `[READ: ops:using-ops]`; one-owner and no-derived-value rules `[READ: PRD §6]`.

**Cost.** Wide structs with optional pointers; every new field must be added to the struct, schema, ownership table, template and drift test together.

---

## A5. Evidence, `--how`, and derived values

**Choice.** An observed value must name the command run or API read; "I think", "probably" and guesses are refused `[READ: ops:using-ops "The --how text must be true"; PRD §6 rule 3]`. `observe` requires `--how`; a call without it is refused and writes nothing `[READ: PRD §7; ops:using-ops §37]`. The resolver parses a `--how` of the fixed quoted form and checks it names a real command/API, not its content semantics (it cannot re-run the cloud call) `[DESIGN]`. Derived values are computed at read time from a **named source only** `[READ: PRD §6 rule 2]`:

- Cost/day and running/stopped rates: from `api`, `catalog` or `manual`; an unknown rate prints `?`, never a guessed number `[READ: ops:using-ops "Money"; PRD §7 table; PRD §19 D9]`. No rate or price value is invented here.
- `stale`: last observation older than configured `--max-age` `[READ: PRD §7]`.
- `mismatch`: declared build tag differs from the one observed running `[READ: PRD §7; ops:using-ops "STALE"/"MISMATCH" reading]`.
- R22 watch section (F9): `liveness` from `observed.state` (`active`/`running` → `live`, `stopped`/`destroyed` → `down`); `freshness` from declared process matchers and path mtimes inside the declared `watch.freshness` window (`fresh`/`stale`); `service_set` from declared service names actually seen in the process probe. A missing source, denied probe, timeout or unparsable output prints `UNKNOWN` with a stable code, never a guessed state. No threshold is invented: the only window is the owner's declaration `[DESIGN, R22; PRD §13 req 22]`. `show --json` renders one `derived` object and `status --json` one row per selected card (`card`, `liveness`, `freshness`, `service_set`), both projected from this same computation and never recomputed, so a script reads the figures the text row prints; `derived_findings` keeps the stable code behind every `UNKNOWN` `[DESIGN, R35.2]`.

**Rejected.** Accepting free-text evidence as sufficient for a gate: it cannot be checked. Caching a computed cost as a typed field: it becomes a second truth that goes stale. Storing a probe's `ps`/`stat` output on the card: it would be a second observation with no `--how`, and a denial could be mistaken for "not running".

**Evidence.** Verbatim carried rule: "Write the command you ran or the API you read ... Never write 'I think', 'probably' or a guess" `[READ: ops:using-ops]`.

**Cost.** The `--how` resolver needs a test per refusal case; the cost source must be named on every card that carries a rate, so cards without an explicit source are unpriced (`?`) rather than guessed.

---

## A6. State gates and `check` rules

**Choice.** Machine-card states are `draft`, `active`, `stopped`, `destroyed` (proposed) `[READ: PRD §7]`. All gates are pure functions in `internal/gates`, returning `Finding{Code, Severity, Card, Field, Message, Fix}`; every finding has a stable code. `check` exits 1 on any error, 0 otherwise, 2 if it cannot run. Gate table (`[READ: PRD §§7, 13 reqs 4, 5, 16]`, codes are `[DESIGN]`):

| Rule | Entry condition | Finding code |
|---|---|---|
| `observe` requires `--how` | evidence present and in quoted form | `evidence_missing` / `evidence_free_text` |
| Declared-only via `set` | declared fields written only by `set` | `field_owner_violation` |
| Observed-only via `observe` | observed fields written only by `observe` | `field_owner_violation` |
| Cost rate from named source | `rate_source` ∈ {`api`,`catalog`,`manual`} | `rate_source_unknown` (unknown rate prints `?`, not an error) |
| Billed action needs plan id | `--yes` accompanied by exact `--plan` | `plan_required` |
| `UNKNOWN` is not "gone" | a denied read never lowers state to stopped/absent | `denied_read` (warning, name the call) |
| No hand-written derived state | no typed cost/stale/mismatch field | `derived_field_typed` |
| No delete; terminal `destroyed` | removed machine has `destroyed` + reason + log | `deleted_card` |
| Staleness | last observation newer than `--max-age` | `stale` (warning) |
| Mismatch | declared build tag equals observed running tag | `mismatch` (warning) |

Other stable codes: `duplicate_id`, `unresolved_ref`, `unsupported_state`, `schema_version_unsupported`, `id_filename_mismatch` `[DESIGN]`. R22 adds `watch_not_configured`, `watch_invalid`, `watch_target_invalid`, `watch_probe_denied`, `watch_probe_failed`, `watch_probe_invalid` and `liveness_unknown_state` for read-time `UNKNOWN` values; they are read-model findings, not new A6 error rows, so a denied probe never fails a card. Fix text is part of the code table, not generated prose. R35.1 reuses two of those read-time codes as write-time refusals: `set` refuses a non-absolute `watch.paths` element, an empty list element and a non-positive or unparsable `watch.freshness` with `watch_invalid` before reading the card, and a credential-shaped watch element with `secret_value_refused`, so a declared watch block can never be one only the read rules could refuse `[DESIGN, R35.1]`.

**Rejected.** One generic `invalid_state` code: PRD §13 req 4 requires path, field and fix. Computing states instead of storing them: PRD §6 keeps states on the card and forbids silent rewrites.

**Evidence.** Requirement text `[READ: PRD §13]`; world-readable store and change log `[READ: PRD §14]`.

**Cost.** A central, versioned code table (public surface once 1.0 is cut `[READ: PRD §14]`); adding a code is minor, renaming one is major.

---

## A7. Commands and output

**Choice.** Exact verb surface is the README table `[READ: README "Proposed command surface"]` and PRD §10 `[READ]`. Every verb accepts `-h, --help`; every read verb accepts `--json` `[READ: README; PRD §10, §13 req 12]`. Compact text is one line per card, two spaces between columns, stable order. `--json` on every read verb returns a versioned envelope `{"schema":1,"command":"<verb>","ok":true,...}`; a refusal returns `{"schema":1,"command":"<verb>","ok":false,"error":{"code":"...","message":"...","fix":"..."}}`. The envelope and `ValidateFinding` check live once in `internal/output` and a contract harness applies them to every verb's real `--json`, enumerating verbs from the root command so a verb added later cannot be born outside the contract `[DESIGN, structure from go-david A8]`. Exit codes, reconciled with measured behaviour: **0** success (warnings allowed); **1** one or more findings or a refusal, including every `--json` refusal — a `--json` verb that refuses still prints a schema-1 `ok:false` envelope and exits 1; **2** cobra and usage failures (unknown command, unknown or bad flag, wrong argument count) and text-mode precondition refusals — measured: `sync` with an undecodable store config refuses `config_unreadable` (exit 2 in text mode, exit 1 under `--json`), and `list --store` exits 2 as an unknown flag. Since JMS-68 `sync`, `start`, `stop`, `destroy` and `adopt` resolve the account the same way, so the earlier `start`-versus-`sync` difference for a missing `--account` no longer exists. `next` always exits 0 because it is advice.

| Command | Flags (verbatim from README) |
|---|---|
| `init` | `--store`, `--dry-run`, `--yes` |
| `new` | `--adapter`, `--dry-run` |
| `observe` | `--adapter`, `--how`, `--json` |
| `set` | `--json` |
| `validate` | `--format`, `--json` |
| `check` | `--json`, `--max-age`, `--strict` |
| `doctor` | `--json` |
| `list` | `--adapter`, `--state`, `--json` |
| `show` | `--body`, `--json`, `--section` |
| `status` | `--adapter`, `--json` |
| `next` | `--json` |
| `sync` | `--adapter`, `--account`, `--region`, `--max-age`, `--json` |
| `sync --apply` | `--plan`, `--yes` |
| `start` / `stop` | `--plan`, `--yes` |
| `adapters` | `--json` |
| `version` | `--json` |

Global flags verbatim: `--adapter <name>` (or `all`), `--account <name>` (named profile/context, never a token), `--region <id>` (repeatable), `--max-age <duration>`, `--json` `[READ: README "Global flags"]`.

`status` prints counts by state, cost, drift, stale cards and the next action `[READ: README; PRD §13 req 13]`. `next` prints one action with its reason, files to read and fixed steps, without writing `[READ: README; PRD §13 req 14]`. `doctor` is read-only: store found, schema version, unmanaged Markdown with the front matter each would need, duplicate IDs `[READ: README; PRD §13 req 15]`. `adapters` lists available adapters and the flags each accepts `[READ: README]`.

**Rejected.** Framework-provided help/error text as the contract: it does not control exit codes or the envelope. Free-form prose in `next` step text: PRD §13 req 14 asks for fixed steps, so step text is pinned in the binary `[DESIGN]`.

**Evidence.** Flag lists `[READ: README]`; verb list `[READ: PRD §10]`; no command is implemented, so byte-for-byte parity is `UNKNOWN` `[UNVERIFIED]`.

**Cost.** Every verb needs golden text and JSON tests; the step-text table and the envelope are public surface after 1.0 `[READ: PRD §14]`.

---

## A8. Adapter contract

**Choice.** One contract in `internal/adapter`, five operations with identical names and identical flag names for every provider `[READ: PRD §8, §13 req 10; README "Adapters"]`:

- `observe` — read-only cloud call, returns observed facts + the command/API used as `--how`.
- `propose` — diff observed facts against declared card fields; returns proposals, writes nothing.
- `start`, `stop` — plan-gated writes (A9); both two-step, both take `--plan` + `--yes`.
- `destroy` — plan-gated `terminate-instances` (A9); two-step, takes `--plan`, `--yes` and a required `--reason`.

`ssh` and `tunnel` are **not** adapter methods: they are command-layer verbs over the same runner seam (A12), so a provider does not implement them and a new provider cannot grow a second command tree `[READ: internal/cmd/ssh.go, internal/cmd/tunnel.go]`.

Every adapter accepts `--account <name>` (a named credential profile/context; optional when `~/.james/config.yaml` names one for that adapter) and repeatable `--region <id>`; no adapter accepts a secret value `[READ: README "Global flags"; PRD §13 req 11]`. Implementations:

| Adapter | Reads | Flags |
|---|---|---|
| `aws` | EC2 instances: state, address, size, launch time, cost inputs | `--account <profile>`, `--region <region>` (repeatable) |
| `digitalocean` | Droplets: state, address, size, region, cost inputs | `--account <context>`, `--region <slug>` (repeatable) |

Both rows are verbatim from PRD §8 and the README adapter table `[READ]`. The contract is proven by a **stub third adapter** in tests that implements the same five operations and passes the same suite as `aws` and `digitalocean` `[READ: PRD §15 "Adapters are interchangeable"; §13 req 20; charter F7]`. Therefore a third provider needs **no new verb and no new state model** — implementing the contract is sufficient `[READ: PRD §13 req 20]`. Credentials are named profiles/contexts only; no key, token or password appears in a flag, note or `--how` text `[READ: README last line; PRD §8]`.

**EC2 argv builder (wave 14; profile resolved per command from JMS-68).** Every EC2 instance action — `describe-instances` (list and exact id), `start-instances`, `stop-instances`, `terminate-instances` and `describe-regions` — is an argv produced by `internal/awscli` (`argv.go`), and that package is the only builder of an `aws` command line. The profile is the account resolved once per command: an explicit `--account`, else the `account` of the store config's adapter whose name is `aws`, else `default`; `internal/cmd/account.go` is the only resolver and `model.Config.AdapterAccount` owns the lookup `[READ: internal/cmd/account.go; internal/model/config.go]`. `awscli.ValidProfile` keeps the name rule before any argv exists: letters, digits and `_+=,.@-` only, so a secret, a path, whitespace or a shell metacharacter is `profile_name_invalid` rather than a `--profile` value, and an instance id must match `^i-[0-9a-f]{8,17}$` or no argv exists `[READ: internal/awscli/argv.go:18-35]`. `internal/runner` executes the argv; the adapter parses and maps the JSON `[READ: internal/awscli/parse.go:62-160]`. `ssh` and `tunnel` take a host, key pointer and user, not `--account`, so they gained no account default. The `aws` row is real from wave 14; the `digitalocean` row is still a canned-fact fake with no HTTP and no credential `[READ: internal/adapter/digitalocean.go:1-13]`.

**Rejected.** A built-in reader for one provider as the core: it breaks interchangeability and the stub-adapter gate `[READ: PRD §15]`. Per-provider flags for the same concept: the contract demands one flag set.

**Evidence.** Contract and adapter table `[READ: PRD §8; README]`; extensibility measure `[READ: PRD §15]`. No live cloud call was made: the CLI path is exercised against an injected fake runner that asserts the exact argv and the `--how` text of one read `[READ: internal/adapter/aws_test.go:73-119]`. No credential value was read, printed or passed.

**Cost.** The five-operation interface must stay small; any provider-specific field must be mapped into the shared observed/derived shape, not leak a new verb.

---

## A9. Two-step billed actions, `UNKNOWN`, no-delete

**Choice.** Every billed action (`start`, `stop`, `destroy`, `sync --apply`) is a two-step: the CLI prints a plan with an **id**; the owner must confirm that exact plan with `--yes --plan <id>` before anything is written `[READ: PRD §§7, 8, 9; §13 req 8; ops:using-ops v0.2.0 rule 4; charter F4]`. Applying a plan whose cloud inputs have changed since it was printed is **refused** with a fresh-plan instruction; no partial write `[READ: ops:using-ops v0.2.0 rule 3]`. An agent may print a plan but may not apply its own billed action — confirmation is the owner's `[READ: PRD §2, §16 risk table; charter DEC-4]`. `--dry-run` on a write verb previews changes without writing `[READ: ops:using-ops "Reading" / `--dry-run`]`. A denied cloud read is reported as `UNKNOWN` naming the call that was denied; it never becomes an absent or stopped machine `[READ: PRD §7, §13 req 9; ops:using-ops v0.2.0 rule 7]`. A machine that goes away moves to a terminal `destroyed` state with a reason and keeps its change log — there is **no delete** of the card file, and from wave 14 `destroy` is a real `terminate-instances` call behind the same gate rather than a synonym for `stop` `[READ: PRD §6 rule 4, §13 req 16; PRD §19 D10; internal/cmd/destroy.go:34-68]`. No key, token, password or literal credential is stored in a card, flag, note or `--how` text; a key pointer is a path, never its contents `[READ: ops:using-ops "Never store secrets"; PRD §8]`.

**Plan-id commitment (A9.1).** A plan id is the SHA-256 of a length-prefixed encoding of the operation, card id, adapter, account name, the sorted region set, the proposals and the observed facts with their `--how` `[READ: internal/adapter/plan.go:113-166]`. Region order is not part of the id, so a permutation is the same plan; a change to any region, fact or proposal yields a different id. `--plan <id>` therefore binds the region the billed call uses: the confirmed step re-derives the id from the current inputs and refuses a mismatch before the provider is touched. `destroy` additionally refuses a plan with zero or several regions *before* it prints one, because `terminate-instances` takes exactly one region `[READ: internal/cmd/destroy.go:47-56, :95-99; internal/adapter/aws_destroy.go:24-32]`.

**Refusal contract (A9.2).** Every gate and provider refusal is one `Refusal`: a stable code, a fixed message, a fixed fix line and a field name. It never echoes provider stderr, the argv, an environment value or an account/region/provider id, and it returns before the command's single `Sink.Write`, so the card is byte-identical after a denial `[READ: internal/adapter/refusal.go:18-57, :86-95; internal/cmd/destroy.go:137-152]`. Codes are additive and never renamed; `RefusalCodeStable` is the allowlist a caller may key on. One mapping owns the permission text: `PermissionDeniedRefusal` and `RefusalForDenial` return the same value for `provider_permission_denied` `[READ: internal/adapter/refusal.go:49-57]`.

**Destroy gate (A9.3).** `destroy` prints `destroy plan <id>: <summary>` and `0 files written` on the first step. Applying needs `--yes --plan <id>` plus a non-empty `--reason`; a secret-shaped reason is refused. The post-destroy card — terminal `destroyed`, the reason, `DestroyedAt`/`DestroyedBy` and one change-log entry — is rendered in memory *before* the billed call, so a gate that fires costs no provider call. The adapter terminates exactly the card's `observed.provider_id`, never a describe-and-pick, and the write happens only after the adapter returns the same plan id `[READ: internal/cmd/destroy.go:73-155; internal/adapter/aws_destroy.go]`. The verb is text-only and emits no `output.Field`; JMS-50 registers it on the root command without a `--json` flag, so it has no `Registry()` entry. The gate and the print-only path are pinned by `TestDestroyRegisteredOnRoot` and `TestDestroyFrontDoorGate` `[READ: internal/cmd/destroy.go:25-65; internal/cmd/root.go:28-52; internal/cmd/root_actions_test.go]`.

**Rejected.** A single-step billed command, auto-approval, or a `destroy` that skips the plan gate: ruled out by the PRD and carried ops rules `[READ]`. Treating a denied read as "gone": explicitly forbidden `[READ]`.

**Evidence.** Two-step rule quoted from `ops:using-ops`: "`hermes ops stop NAME` (or start) prints a plan; show it to the owner and wait for his word; only then `--yes --plan ID`" `[READ]`; PRD §9 workflow step 4 `[READ]`. At HEAD the gate is pinned by `TestPlanRequiresYesAndId`/`TestDestroyPlanGateAndSingleWrite`, the refusal text by `TestRefusalForDenialFixedText` and `TestRefusalNeverEchoesProviderText`, and the byte-identical card by `TestDestroyProviderRefusalsNoWrite` `[READ: internal/cmd/destroy_test.go:132-292; internal/adapter/refusal_test.go:88-179]`.

**Cost.** Plan ids must be stable enough to name a plan and invalidated when cloud inputs change; this needs a determinism test (A11) but no timing figure is asserted.

---

## A10. `init`, `new`, IDs, templates

**Choice.** `init` creates `~/.james/`, config, schema files and docs skeleton without moving or overwriting any existing card; it is idempotent and honours `--store`, `--dry-run`, `--yes` `[READ: PRD §§9, 10, §13 req 1; README]`. If stdin/stdout is not a terminal and `--yes` is absent, `init` previews all writes and writes nothing `[DESIGN, carried from the go-david reference A11]`. `new <adapter> <title>` scaffolds exactly one card with the next free ID and honours `--adapter`, `--dry-run` `[READ: README; PRD §10]`. Slug rule (proposed, D1-adjacent): lowercase, non-alphanumeric runs to `-`, trim ends, cut on a word boundary, `untitled` if empty `[DESIGN, rule copied from go-david reference A10]`. ID scheme: **ruled for `adopt`** (D8, 2026-12-02): `adopt`'s id is the slug of the human-chosen name and no filename carries a provider id; `new` keeps allocating `<adapter>-<slug>-<next-free-number>` `[READ: PRD §19 D8]`. IDs are never reused — a removed machine goes to `destroyed`, keeping its id and log `[READ: PRD §6 rule 4]`. Next-free-ID allocation collects existing card filenames and takes the next free value; atomic creation uses a same-directory temp file, mode preservation, `fsync` then no-clobber rename, so a failed create leaves no file `[DESIGN]`. Refusals: empty title, unknown adapter, target path exists, slug escapes the store, unsupported `schema_version`.

**`adopt` and the derived name (R21; D8 ruled 2026-12-02).** `james adopt <provider-id> --account <name> --region <id> [--name <name>]` creates one card for an instance `sync` discovered but no card owns. It is text-only — no `--json` flag, no `Registry()` entry — and is registered on the root command in the same change that adds it `[READ: internal/cmd/adopt.go; internal/cmd/root.go]`.

The read is the existing one. The verb calls `adapter.ObserveInstance` with the provider id, which is `readCLI`'s exact-id `describe-instances`: one call, never a list-and-pick, and the facts are the facts `sync` sees, so `adopt` cannot disagree with `sync` about a machine `[READ: internal/adapter/aws.go readCLI; internal/cmd/sync.go observeCard]`. The adapter's `Facts` map is the observe-owned card-field vocabulary (A4), so the EC2 `Name` tag cannot ride in it without leaking a field no writer owns into `propose.Diff`. Instead `adopt` reads the tag from the same payload through a recording process seam (`tagRecorder`), which parses with `awscli.ParseDescribe` and adds no call: one read yields the facts, the tag and the exact argv that produced both `[READ: internal/cmd/adopt.go]`.

The name is human-chosen: `--name`, else the instance's `Name` tag. Either is slugified by `model.Slug` — lower-case ASCII, every non-alphanumeric run to one `-`, ends trimmed, and **no** `untitled` fallback, unlike `ids.Slugify` — and the slug is the card id and the file stem, so the store writes `<slug>.yaml` and no filename carries a provider id (D8). An instance with no `Name` tag is refused with `untagged_instance`, a name that slugifies to nothing with `empty_name`, and a name another card's id or stem already uses with `name_taken` — never a suffix. A card that already carries the provider id is refused with `already_adopted` *before* the provider is called, so a second `adopt` of one id costs zero reads and zero writes; the publish is the same `link(2)` no-clobber writer `new` uses, so even a race cannot replace a card. A terminated instance is refused with `instance_terminated`: there is no cost to reclaim and a terminal card needs a reason. No credential value is read, recorded or printed; the card's change log carries the argv as its `--how`, which names the profile and the region, never a key `[READ: internal/cmd/atomic.go createNoClobber; internal/awscli/argv.go]`.

Evidence: `TestAdoptWritesOneCardFromOneRead` (one card, one provider call, the exact argv), `TestAdoptSecondRunRefusedByteIdentical` (R21.3: the store directory is byte-identical after the refused second run), `TestAdoptUntaggedInstanceRefused`, `TestAdoptNameOverrideWins`, `TestAdoptNameCollisionRefused`, `TestAdoptDeniedReadWritesNothing`, `TestSlug`, and `TestAdoptRegisteredOnRootTextOnly` (front door and `adopt --help` through `NewRootCmd`) `[READ: internal/cmd/adopt_test.go; internal/model/name_test.go; internal/cmd/plan_test.go]`.

**Rejected.** A central counter file or overwrite on `init`: PRD §13 req 1 forbids overwriting; a counter is a second truth. Allocating from a single global registry: IDs must not be reused and the store is local-only.

**Evidence.** `init`/`new` rows `[READ: README; PRD §10]`; never-overwrite rule `[READ: PRD §13 req 1]`; ID proposal `[READ: PRD §19 D8]`.

**Cost.** Atomic writes and idempotence need a case set (A11); the ID scheme may change when D8 is ruled, which touches filenames and the ID-versus-filename gate together.

---

## A11. Testing

**Choice.** Each rule in A3–A10 has a named test `[DESIGN]`; exact names are the ones implemented at task time, listed here as the required coverage:

| Rule | Test(s) |
|---|---|
| Strict decode (A3) | table-driven `TestDecodeRejects`: unknown field, duplicate key, alias/anchor, tab, non-mapping root, ambiguous scalar |
| Schema/Go drift (A3) | `TestSchemaDrift`: `required`, `enum`, `pattern`, `additionalProperties` equal Go tables |
| One writer per field (A4) | `TestSetRejectsObservedField`, `TestObserveRejectsDeclaredField`, `TestDerivedNeverTyped` |
| `--how` required (A5) | `TestObserveRequiresHow`, `TestHowRejectsGuess` |
| Named cost source (A5) | `TestUnknownRatePrintsQuestion`, `TestRateSourceEnum` |
| Stale / mismatch (A5, A6) | `TestStaleFromMaxAge`, `TestMismatchDeclaredVsObserved` |
| State gates / codes (A6) | `TestStateGates` table naming code+field for every A6 row; `TestCheckExitCodes` |
| Output envelope (A7) | per-verb golden text + JSON; `TestJsonEnvelopeAllVerbs` enumerates the root command |
| `next` fixed steps (A7) | `TestNextFixedSteps`, `TestNextWritesNothing` |
| Adapter contract (A8) | `TestStubThirdAdapter` runs the aws/digitalocean suite against a stub; `TestAdaptersSameFlags`; `TestNoSecretInFlagOrHow` |
| EC2 argv + CLI read (A8) | `TestAWSRunnerReadsThroughCLI` (exact argv and `--how`), `TestAWSRunnerDeniedReadStaysUnknown`, `TestAWSRunnerBadJSONIsAClassifiedFailure`, `TestAWSRunnerRefusesUnsafeReads`; all against an injected fake runner |
| Two-step actions (A9) | `TestPlanRequiresYesAndId`, `TestStalePlanRefused`, `TestNoDeleteDestroyedWithReason`, `TestDeniedReadIsUnknown` |
| Destroy gate (A9.3) | `TestDestroyPlanGateAndSingleWrite`, `TestDestroyExactArgvAndProviderID`, `TestDestroyProviderRefusalsNoWrite`, `TestDestroyRegionGuardNoPlan`, `TestDestroyRegisteredOnRoot` |
| Front door (JMS-50) | `TestDestroyFrontDoorGate`, `TestSSHFrontDoorReachable`, `TestTunnelFrontDoorReachable` |
| Refusal contract (A9.2) | `TestRefusalForDenialFixedText`, `TestRefusalNeverEchoesProviderText`, `TestRefusalMappingIsExhaustive`, `TestRefusalCodesAreStable` |
| JSON contract (A7) | per-verb golden text + JSON; `TestJsonEnvelopeAllVerbs` enumerates the root command; `TestContractCoversAllJSONVerbs`; `TestContractFieldsMatchSource`; `TestUnregisteredVerbsHaveNoContractEntry` (a root verb carrying `--json` must have an entry) |
| `init`/`new` (A10) | `TestInitIdempotent`, `TestInitNoOverwrite`, `TestInitDryRun`, `TestNewNextFreeId`, `TestAtomicCreateNoClobber` |
| Process seam (A12) | `TestCheckProgramAllowlist` (caller text cannot pick a binary), `TestNoSecretInArgvOrErrors`, `TestNewSSHVerbRunsExactArgv`, `TestNewTunnelVerbRunsExactArgv` |
| No side effects (A12) | `TestNoNetworkNoDaemonNoDb`, `TestStoreWritesStayUnderJames` |

The JSON contract covers exactly the root's `--json` verbs, including verbs nested under a command group: the catalog group adds `catalog list`, `catalog show` and `catalog refresh`, named by their full path in `Registry()`, while `catalog set-price` and `catalog apply` are text-only writes with no entry. `destroy`, `ssh` and `tunnel` are on the root command as text-only verbs (`destroy` has no `--json`; ssh/tunnel have `--print` but no envelope), so none has a `Registry()` entry: an entry would claim a wire surface nobody emits. `TestUnregisteredVerbsHaveNoContractEntry` un-exempts a verb the moment it carries `--json` on the root, so a future verb that emits `output.Field` must add the command, its contract entry, a golden and a `TestContractFieldsMatchSource` call site together. Catalog `refresh --from` takes a local PATH only: R19 bans network I/O outside the runner seam, so the CLI validates and deep-merges a local document and refuses a URL; the package's explicit `Refresh` provider path stays a library call with no verb. No live AWS or SSH call has been made (JMS-59) `[READ: internal/output/contract_test.go; docs/requirements/R30.yaml]`.

A new test is proven discriminating by breaking the behaviour under test, observing red, then restoring. A command is proven reachable through `NewRootCmd` with injected writers and front-door tests; the CLI harness uses Go's `testing` package with Cobra command objects, not a separate testscript dependency. The framework/harness choice is ruled (D3b): cobra v1.10.2 with pflag v1.0.9. `-race` runs in CI, not locally in this build lane.

**Rejected.** `os/exec` for every CLI case (heavy fixture setup); declaring a test green before it exists. The suite now exists in `internal/*` and is run by `go test -p 1 -count=1 ./...`.

**Evidence.** PRD §15 success measures — "a stub third adapter implementing the same contract passes the same test suite" and "zero [billed actions] fire on an ambiguous instruction" `[READ]`; §13 requirement coverage below.

**Cost.** Golden files must be updated deliberately whenever public output changes; the no-side-effects test must not flag a path the owner explicitly passes.

---

## A12. Robustness and no-side-effects

**Choice.** One process loads and validates the store; no daemon or cache is trusted. A single static binary with no database, daemon, network dependency at rest or language model `[READ: PRD §4 goal 8, §13 req 19]`. Reads are confined to `~/.james/` (or `--store`); store paths must be absolute-under-store or relative with no `..` escape; symlinked card files are refused. File size and front-matter size are capped `[DESIGN — cap values not measured, `UNKNOWN`]`, UTF-8/BOM/CRLF/NUL handled strictly. Writes (`init`, `new`, `set`, `observe`, plan application) go through same-directory temp file + `fsync` + atomic rename; no command writes outside `~/.james/` `[READ: PRD §4 goal 8, §13 reqs 1, 19]`. Cloud calls happen only inside adapter `observe`/`start`/`stop`/`destroy` and the `ssh`/`tunnel` command path, all through `internal/runner`; they are the only network use at runtime, and there is no network dependency at rest `[READ: PRD §19 D6]`. The secret rule of A9 is enforced here too: no credential content in any value, note or `--how` text.

**Process seam (A12.1).** `internal/runner` is the only non-test package that imports `os/exec`; the adapter, `awscli` and the command layer build argv lists and never start a child themselves `[READ: internal/runner/runner.go:1-16; verified with `grep -rn os/exec --include=*.go .` at HEAD: one import site plus two comments]`. The program is a fixed literal from a three-entry allowlist (`aws`, `ssh`, `sqlite3`) and caller text cannot select a binary; there is no shell, so no argv string is ever split `[READ: internal/runner/runner.go:29-72]`. `sqlite3` was added by JMS-57 for the one-time `import-ops` read of the frozen ops store and for nothing else: the argv is `sqlite3 -readonly file:<path>?immutable=1 ".mode json" "<select …>"`, built by `internal/opsimport`, with an explicit column list and no write path, so the open takes no lock and creates no `-wal`/`-shm`/`-journal` sidecar `[READ: internal/opsimport/opsimport.go:77-92; internal/runner/runner.go:63-73]`. It adds no Go database dependency: `internal/release`'s import guard still finds no `database/sql` importer and exactly one `os/exec` importer (R19 unchanged). A call is bounded by `CommandContext` and `WaitDelay`, the child is waited for, stdin defaults to the null device, and a surviving descendant cannot hang the caller `[READ: internal/runner/runner.go:21-27, :113-154]`. The child inherits the environment minus `PYTHON*` and `VIRTUAL_ENV`, so the Homebrew AWS CLI cannot import the caller's interpreter packages; PATH, HOME and `AWS_*` are kept `[READ: internal/runner/runner.go:87-104]`. Errors name only the fixed program, never an argument or an environment value `[READ: internal/runner/runner.go:111-153]`. No daemon or background child exists at rest.

**Rejected.** A derived cache trusted for display verbs: it becomes a second source of truth. Following symlinks out of the store: it escapes the local-only boundary.

**Evidence.** "The binary shall run without a database, daemon, network dependency at rest or language model" `[READ: PRD §13 req 19]`; "local-only, not versioned" `[READ: PRD §6 rule 6, §14]`.

**Cost.** Strict caps can reject a large card; limits are design choices and may need an escape hatch after 1.0. Symlink refusal costs workflows that link cards.

---

## A13. Release and install

**Choice.** `go install github.com/algoboy-kevin/go-james/cmd/james@latest` from a single module with no private dependencies `[READ: PRD §13]`. Version comes from `debug.ReadBuildInfo` (`vcs.revision`, `vcs.modified`) with a `-ldflags -X` fallback for builds without VCS metadata `[DESIGN, copied from go-david A14]`. Cross-compilation produces static binaries (`CGO_ENABLED=0`) for darwin/linux amd64+arm64 `[DESIGN]`. The release path (e.g. GoReleaser vs hand-written script) is **not ruled** here and was not probed: `UNKNOWN` `[UNVERIFIED]`; no release version or first cut line exists (D11 open) `[READ: PRD §19 D11]`. `--json` shape freeze and the ops plugin as a viewer belong to slice F, after 1.0 `[READ: PRD §18]`.

**Rejected.** Inventing a version number or a first cut line: D11 is explicitly open `[READ]`. Publishing a binary before the JSON contract is frozen: PRD §18 places the freeze in slice F.

**Evidence.** Module path `[READ: charter "Repo" line]`; "Semver starts at 1.0.0" `[READ: PRD §14]`; no version ruling `[READ: PRD §19 D11]`.

**Cost.** A release script must stay in step with version stamping and checksums; signing, notarisation and package-manager publishing are out of scope for 1.0 `[DESIGN, reference only]`.

---

## A14. Store locality, versioning and D2

**Choice.** `~/.james/` is **local-only and not versioned** in the repository: the repo holds CLI code and product documents, never machine facts `[READ: PRD §§6 rule 6, 14; charter "Store (ruled)" line]`. `james` finds the store by a fixed path or `--store` and never creates one outside `init` `[READ: PRD §6]`. `schema_version` in `~/.james/config.yaml` is an integer; an unsupported store is refused with the version to install `[READ: PRD §14]`. D2 (SQLite vs YAML/Markdown) is **re-opened by owner question, not re-ruled**: YAML/Markdown remains the ruled truth, SQLite only as a derived index if measurement justifies it `[READ: PRD §19 D2]`. This document therefore designs to files as truth and leaves any index as a future, measured decision — not a second truth. An export verb now exists: `james export` writes a deterministic, store-relative tar.gz of the store and is the 1.1.0 answer to req 17 `[READ: PRD §13 req 17; R17]`.

**Rejected.** Versioning machine cards in git, or adding a SQLite index now: both would make two stores of the same facts before D2 is ruled.

**Evidence.** Verbatim: "The store is local-only. It is not versioned in the repository; `james export` writes a portable, deterministic tar.gz backup of it, and `import` is not part of this release" `[READ: PRD §6 rule 6]`.

**Cost.** File-backed reads scale with card count; no timing is claimed (speed measure is `UNKNOWN` `[READ: PRD §15]`).

**Export (JMS-58, R17).** `james export [--out <path>] [--dry-run] [--force]` walks the fixed `~/.james` store and writes one gzip-compressed tar archive to a file; it never streams the archive to stdout and carries no `--json`, so its text surface is one completion line `[DESIGN]`. Only regular files are archived, under their store-relative names (`config.yaml`, `schema/*.json`, `machines/*.yaml`), so no absolute path enters the archive; the bytes are copied out of the store, so the export adds no log, environment dump or argv line and can carry no secret the store did not already hold `[DESIGN]`. Determinism is structural: `internal/store.WriteArchive` sorts entries, writes every tar header with the Unix epoch as mtime, `uid`/`gid` 0 and empty `uname`/`gname`, pins mode 644, and emits a gzip header with zero time, no name and no comment, so two runs over one store are byte-identical `[DESIGN]`; `internal/cmd/export_test.go:178` is that proof. `--out` defaults to `./james-export-<UTC timestamp>.tar.gz` and an existing file is refused (`out_exists`) unless `--force`; a symlink, a non-regular file or an unsafe relative name inside the store is refused rather than skipped `[DESIGN]`. The builder is stdlib only (`archive/tar`, `compress/gzip`), so R19's no-dependency, no-network, no-process rule is intact `[READ: PRD §13 req 19]`. Restore is `tar -xzf` over a clean `~/.james/`; `import` remains F6/R24 and is not designed here.

---

## Task decomposition and requirement coverage

Tasks `JM-1`…`JM-20` are **design tasks for this architecture**, distinct from board cards `JMS-<n>` (JMS-1 is this architecture card). Task IDs are `[DESIGN]`. Write roots are exclusive unless a dependency path exists between two tasks. Optional (S/C) requirements sit in tasks marked `optional: true` so the owner can cut them; M requirements sit in non-optional tasks. Slices map as: A = JM-1–JM-7 (plus validate), B = JM-8–JM-11, C = JM-12–JM-13, D = JM-14, E = JM-15–JM-16, F = JM-18/JM-20.

| Req (PRD §13) | Pri | Task(s) |
|---|---|---|
| 1 `init` no overwrite | M | JM-5 |
| 2 one file, declared via `set` | M | JM-2, JM-4, JM-7 |
| 3 `observe` requires `--how` | M | JM-4, JM-8 |
| 4 `validate` path/field/fix, exit non-zero | M | JM-3 |
| 5 `check` stale/mismatch/unsupported/unresolved | M | JM-9, JM-10 |
| 6 compute cost/stale/mismatch from named source | M | JM-9 |
| 7 `sync` read-only with proposals | M | JM-13 |
| 8 plan id + `--yes` exact id | M | JM-16 |
| 9 denied read → `UNKNOWN` | M | JM-13 |
| 10 `aws` + `digitalocean`, four ops, same flags | M | JM-12, JM-14 |
| 11 `--account` + repeatable `--region`, no secret | S | JM-14 (optional) |
| 12 `--json` versioned shape on every read verb | M | JM-1, JM-6, JM-18 |
| 13 `status` counts/cost/drift/stale/next | S | JM-11 (optional) |
| 14 `next` one action, fixed steps, no write | S | JM-11 (optional) |
| 15 `doctor` read-only health | S | JM-11 (optional) |
| 16 no delete; `destroyed` with reason + log | M | JM-4, JM-10, JM-16 |
| 17 export verb | S | JM-17 |
| 18 skip fresh read under `--max-age` | S | JM-9, JM-13 (optional) |
| 19 no db/daemon/network-at-rest/LM | M | JM-1, JM-19 |
| 20 third provider via contract, no new verb | S | JM-12 (optional) |

Task list (dependency order): JM-1 bootstrap (module, envelope, exit codes); JM-2 store + config + strict YAML; JM-3 schema + `validate`; JM-4 card model + field ownership; JM-5 `init`; JM-6 `new` + IDs + output; JM-7 `set`; JM-8 `observe`; JM-9 derived cost/stale/mismatch; JM-10 `check` + gates; JM-11 `status`/`next`/`doctor`/`list`/`show`; JM-12 adapter contract + stub third adapter; JM-13 AWS adapter + read-only `sync`/`propose` + `UNKNOWN`; JM-14 DigitalOcean adapter; JM-15 plan id model; JM-16 plan-gated `sync --apply`/`start`/`stop`; JM-17 export (shipped in JMS-58); JM-18 `--json` contract freeze (slice F); JM-19 static-binary/release skeleton; JM-20 viewer-facing JSON freeze (slice F).

**Not proven.** That this design compiles (no product code exists); that any library or framework choice survives a real build; that task sizes are right; that strict-decode and drift tests behave as described; that the adapter contract passes a real stub-adapter suite; that plan ids stay stable when the cloud changes; that performance holds with a cold cache (speed is `UNKNOWN` `[READ: PRD §15]`); that the shipped schemas are valid Draft 2020-12; that byte-for-byte `--json` parity with the README/PRD is achievable. `david validate docs/ARCHITECTURE.md` and `david check` were run on 2026-12-01 as part of the product-model migration; this file's front matter (item `DOC2`) is what keeps `david doctor` from listing it as unmanaged. Requirements 21–24 (1.1.0) are not in this decomposition: they are items `R21`–`R24` under `docs/requirements/`, with no architecture task yet.

---

## Open questions for parent

These are the PRD/charter open items, carried forward unchanged — none is silently decided here.

- **D1 (open)** — Exact card schema and field names. Default: one strict YAML file per machine, declared and observed fields kept separate. The field spellings in A4 are carried semantics, not a ruling.
- **D2 (re-opened, not re-ruled)** — SQLite vs YAML/Markdown for the local store. YAML/Markdown remains the ruled truth; SQLite only as a derived index if measurement justifies it. A14 designs to files as truth.
- **D3 (ruled)** — Language/CLI shape: Go, david-like. **D3b (ruled 2026-12-01)** — CLI framework cobra v1.10.2 + pflag v1.0.9 (A2), strict YAML go.yaml.in/yaml/v3 v3.0.6 (A3), Go `testing` harness with injected writers (A11); recorded in the charter D3b row and JMS-3's `RULING` comment.
- **D4 (ruled)** — v1 scope: read model + plan-gated start/stop/sync.
- **D5 (ruled)** — future plugin is a read-only viewer over `james --json`; james owns all writes.
- **D6 (ruled)** — cloud observation calls AWS/DO APIs directly.
- **D7 (ruled)** — `david init` was later and explicitly authorized; ran 2026-12-01 after wave 1 merged (`5e332b9`) with `--no-agents-md --yes`. No managed block in AGENTS.md; do not re-run it there.
- **D8 (open)** — machine ID scheme and filenames. PRD proposes `<provider>-<account>-<id>` with a slug.
- **D9 (carried)** — cost-rate source policy: named source only, `?` when unknown.
- **D10 (carried)** — destruction semantics: no delete, `destroyed` with reason; not re-ruled for james.
- **D11 (open)** — release version and first cut line. Version plan drafted 2026-12-01: 1.0.0 = fleet ledger + gated actions (reqs 1–20), 1.1.0 = cutover readiness (reqs 17, 21–24); cut, tag and owner acceptance still open.
