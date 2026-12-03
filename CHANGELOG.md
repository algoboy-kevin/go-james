# Changelog

All notable changes to `go-james`. Versions follow semantic versioning; the
version a binary reports comes from the build (`-ldflags -X` or the module
version), never from a constant in the source.

## v1.2.1 — patch (2026-12-03)

Fixes only; no requirement statement was weakened. R27/R28 are clarified (a billed action targets the
card's instance), R23.3 now names the read side as well, and the read-model criteria keep their
existing evidence with re-pointed citations.

**Gates at the cut.** `development` at `f76e756` (wave 18 merged, PR #88): `gofmt -l .` empty,
`go vet ./...` and `go build ./...` pass, `go test -p 1 -count=1 ./...` green in every package except
the pre-existing `internal/awscli` case listed under Known limits, `go test -race` green in
`adapter`/`cmd`/`validate`/`status`/`output`, `david validate` 52 files / 0 problems, `david check`
0 errors / 7 warnings. Both required CI checks passed on the wave PR (#88) before it merged.

One reviewed end-to-end read on the owner's real store, no billed call: `james start <card>
--region ap-northeast-1` prints a plan naming `instance i-080a2beab250eb953`; v1.2.0 could not resolve
the card name at all, and the plan it eventually printed named no instance.

### Fixes

- **A billed start or stop now targets the card's own instance**, and the printed plan names the
  instance id. Fixes a released defect where a region holding one instance was billed whatever card
  was named. (JMS-75) Commit: `add1be9`.
- **Billed verbs accept the card reference every read verb accepts** (`id`, stem, file name or
  `machines/<file>.yaml`); a reference outside the store is refused before any read. (JMS-74) Commit: `e48c375`.
- **The documented plan step runs.** `--how` defaults to the describe the plan actually performs
  (aws adapter only) and the required `--region` is documented; PRD §9 step 4, the §10 table and
  README match the binary. (JMS-74) Commit: `e48c375`.
- **Read-model:** derived findings carry their card path on `show` and `status`; a priced
  `status --json` cost row no longer carries an all-empty `finding` object. (JMS-73) Commit: `56b58c4`.
- **`validate` applies the credential-shape rule to `key_pointer`** (deferred at the v1.2.0 cut). (JMS-66) Commit: `e8c8cc9`.
- **`david validate` returns to 0 problems:** `docs/features/F9.md` and
  `docs/supporting/DOC3-docs-index.md` close their front-matter fences. (JMS-71) Commit: `0ed2e5f`.
- **CONTRIBUTING's patch-branch rule states the wave model** instead of branching from the tag. (JMS-72) Commit: `74a3be8`.

### In scope

Nothing else. The nine enhancement issues filed 2026-12-03 are 1.3.0 scope and are not part of this patch.

### Known limits

- No live `start`/`stop`/`destroy` has been applied on a throwaway instance; the plan gate was
  exercised read-only (JMS-59, owner-run).
- The bad-JSON billed-response decision is still open (JMS-62).
- `internal/awscli TestParseDescribePluginFixture` fails on any host where the `hermes-ops` plugin
  payload is readable: it parses that live payload and then asserts an instance id hardcoded from the
  inline copy. CI is green only because the path is absent there. Pre-existing at `6e88f5e`; needs its
  own card.
- `set` still accepts a `password=`-shaped `key_pointer` that `validate` now reports, because the
  shared prefix rule returns false for any value containing `=`. One predicate on both sides is 1.3.0
  work (recorded in R23's body).
- The 5 `evidence_level_low` warnings (R4.2, R8.1, R13.1, R13.3, R28.1) and the accepted
  `agents_block_missing` warning are unchanged by this patch.

## v1.2.0 — first release (2026-12-02)

`v1.2.0` is the **first tag** in this repository. It contains the planned 1.0.0
fleet-ledger scope, the planned 1.1.0 cutover-readiness scope, and two contract
changes made before the cut (configurable AWS profile, wired ssh/tunnel runner).
1.0.0 and 1.1.0 were never tagged, so there is no earlier released contract to
break; the minor bump records that R25/R27/R28/R29 were amended after the 1.1.0
scope was drafted. A patch number would have been wrong.

**Gates at the cut.** `development` at `4ecdf75` (Wave 17 merged): gofmt clean,
`go vet`/`go build` pass, 21/21 packages ok with `go test -p 1 -count=1 ./...`,
`david validate` 52 files / 0 problems, `david check` 0 errors / 1 expected
`agents_block_missing` warning (AGENTS.md is owner-frozen; see go-david #59).
`david status`: 30/30 requirements done, **83/83 criteria passed**, 12/12
features shipped. Both required CI checks passed on the wave PR (#68).

### Machines and the ledger (planned 1.0.0 scope)

- File-backed store: cards as YAML + Markdown under `~/.james/`, written
  atomically, never clobbered.
- `init`, `new`, `set`, `show`, `list`, `validate`, `check`, `doctor`, `status`,
  `next`, `observe`, `sync`, `adapters`, `export`, `version`.
- Declared vs observed vs derived fields with one writer rule: only `set` writes
  declared fields, only `observe` writes observed fields with a `--how`, and
  derived values have no writer at all.
- One process seam: every external program is argv built by a pure package and
  run by `internal/runner` behind an allowlist (`aws`, `ssh`, `sqlite3`). Exactly
  one non-test `os/exec` importer, no network, no database dependency.
- Versioned `{"schema":1,…}` JSON envelope for read verbs, checked against the
  source by a contract test.

### Cutover readiness (planned 1.1.0 scope)

- **`sync` reads real AWS through the CLI** and `start`/`stop`/`destroy` bill
  through the same argv builder; a plan id hashes the region set, so a
  hand-rolled argv cannot bill a region the plan did not name.
- **Front door.** `destroy`, `ssh`, `tunnel`, `adopt`, `import-ops` and the
  `catalog` group are registered on the root command. A verb that exists only
  in the library is not shipped.
- **Plan-gated billing.** Every billed action prints a plan, applies only with
  `--yes --plan <id>`, and refuses with a stable code and an unchanged card.
- **Key pointers.** `key_pointer` accepts a store-relative path or `~/…`,
  refuses absolute paths, traversal and key contents, and expands `~` only when
  the value becomes an ssh argv (`exec` runs no shell).
- **`adopt`** creates one card from a `sync`-discovered instance, named from the
  `Name` tag; `import-ops` reads a frozen ops SQLite store read-only through
  `sqlite3` and copies no credential value.
- **`export`** writes a deterministic, portable tar.gz of the store.
- **Computed liveness.** `liveness`, `freshness` and `service_set` are derived
  on read from observed facts or a declared `watch` block; denied probes report
  `UNKNOWN` with a stable code and mutate nothing.
- **Offline catalog.** `new --spec` fills a draft with zero provider calls;
  `list`, `show`, `set-price`, `refresh` and `apply` are on the root.
- **Traceability.** Every criterion cites a resolving test line and `david check`
  resolves all 83.

### Contract changes made before the cut (JMS-68, JMS-69)

- **Configurable AWS profile.** `sync`, `start`, `stop`, `destroy` and `adopt`
  resolve the account once per command: `--account` → `adapters[name=aws].account`
  in `~/.james/config.yaml` → `default`. The resolved name is what
  `internal/awscli` writes into `--profile`, so no flag is needed. A bad name is
  `profile_name_invalid` before any argv exists; `profile_not_supported` is no
  longer emitted. `james validate` refuses a credential-shaped profile name as
  `secret_value_refused`. R25/R27/R28/R7 were amended to match.
- **Wired ssh/tunnel runner.** Root registration now uses the executable
  constructors with `runner.ExecRunner{}`, so the shipped binary actually runs
  `ssh` and `tunnel` through the one process seam. `--print` remains runner-free
  and byte-identical; nil-runner refusals remain for injected builds. R29.4 and
  R29.5 add built-binary front-door evidence after the original criteria proved
  only the argv with an injected runner.

### Live acceptance (JMS-67, JMS-70, 2026-12-02)

Against the real stopped EC2 `i-080a2beab250eb953` (profile `kevin`,
`ap-northeast-1`) using the release-candidate build:

- detection matched AWS state, id, size, AZ and tags via `james sync` with no
  `--account`;
- billed `start` and `stop` applied only with the exact printed plan id, and a
  wrong plan id returned a stable refusal with byte-identical card files;
- `james ssh` returned real remote output (`aarch64`, uptime, listening ports);
- `james tunnel` forwarded local `18080` to the host's `127.0.0.1:3000` (HTTP
  302 to `/login`);
- the instance was returned to `stopped` with its public IP released, and the
  ops card was updated in the same turn.

Evidence logs are attached to JMS-67 and JMS-70. No live provider call was made
for `destroy`, `sync --apply`, `check`/`list` AWS reads or catalog URL refresh.

### Known limits at this cut

Explicitly deferred with measured acceptance still open; these are not silent
drops:

- **Live `destroy`** was not exercised. The original throwaway-destroy smoke
  (JMS-59) remains blocked; start/stop/ssh/tunnel were covered by JMS-70 instead.
- **`sync --apply`** was not applied live. On a fresh draft its plan step prints
  a billed STOP for an already-stopped instance; `observe` was used for the test.
- **`check`/`list` AWS read path** remains store-only (R26); `sync` is the read
  verb that consumes the AWS adapter.
- **`catalog refresh`** cannot fetch a URL; it merges a local file only.
- **`status --json`** reports derived findings but not the derived rows; read
  them from `status`/`show` text until JMS-63 lands.
- **A declarable `watch` block** is still written by hand in YAML; `set` does not
  accept its fields until JMS-63.
- **`key_pointer`** is shape-checked by `validate` but not credential-shape-
  checked until JMS-66.
- **Billed start/stop response body** is deliberately ignored while read and
  destroy refuse bad JSON; JMS-62 records the decision for a later cut.
- **Version stamp from a source build** prints `james (devel)`; a versioned
  `go install` prints `v1.2.0`. No separate VERSION file exists.
- **No binary archives or install script** are published in v1.2.0; install via
  `go install` or build from the tag as documented in the README.

### Follow-up work (not in this cut)

JMS-62 (billed response body decision), JMS-63 (declarable watch + derived JSON),
JMS-66 (credential-shape validation), JMS-59 (destroy live smoke) and JMS-52
(1.2.0 provisioning scope) remain on the board. None is a release gate for
`v1.2.0`.
