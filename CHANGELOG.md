# Changelog

All notable changes to `go-james`. Versions follow semantic versioning; the
version a binary reports comes from the build (`-ldflags -X` or the module
version), never from a constant in the source.

## v1.8.0 — features (2026-12-09)

Opened 2026-12-09 from issue #145 (which folded #146): the last james change for a while. Eleventh defects
found by exercising every verb on v1.7.0, plus the structural change that removes their cause: provision
rendering moves behind the adapter contract, so no provider's vocabulary lives in `internal/cmd`.

Eleven requirements, 33 criteria. All eleven defects are violations of requirements v1.7.0 shipped, so they
enter as fixes against those contracts, not as new scope.

### Structure

- **F28 / R58 + R59** — `Adapter.Provision(card, ProvisionInput) (Provision, error)` renders the handoff
  command; the card carries `provider_key`, `network_group` and `network_subnet`, so the key name is declared
  instead of guessed from a local file stem and the network default is stated instead of silent.

### Surfaces

- **F29 / R60** — every hint that names a `james` invocation is rendered from the command registry, and a
  test walks each one; no price-source value survives that no writer can produce (`catalog price-probe` was
  printed by v1.7.0 and does not exist).
- **F29 / R61** — a summary counts what it printed: `check: no findings` while printing a warning is gone.
- **F30 / R62** — one staleness predicate behind `list`, `status`, `doctor` and `check` (`doctor` called a
  draft stale while the other three did not).
- **F30 / R63** — `ssh --print` renders the observed address; a card id is never a hostname.
- **F30 / R68** — `status` names every row by card id.

### Facts

- **F31 / R64** — a provider failure carries the provider's code and message and a fix derived from the
  cause (`InvalidInstanceID.NotFound`, not "retry").
- **F31 / R65** — `catalog list` and `catalog show` agree on a price's per-region source (`user overlay` for a
  seed fixture is gone).
- **F31 / R66** — `catalog show <adapter>/<region>/<arch>` returns the recorded image, and `catalog list`
  reports each spec's image state.
- **F31 / R67** — `sync` reads each card in the scope it declares; a scopeless card is one finding, not an
  aborted run.

### Gates at the cut

```
gofmt -l . · go build ./... · go vet ./...   clean / ok
go test -p 1 -count=1 ./...                  22 packages, rc=0, no FAIL
go test -race -p 1 -count=1 ./...            22 packages, rc=0, no FAIL
david validate                               123 files, 0 problems
david check                                  0 errors, 18 warnings (pre-existing classes)
david gate --phase 1.8.0                     accepted — 33 criteria
```

Card PRs: #147 #148 #149 #150 #151 #152 #153 #154 #155 #156 #157, plus two parent commits on the wave
(`fix(tunnel)` for the same host defect ssh had, `fix(provision)` for a declared network placement).

### Amendments and known issues at cut

- **R46.4 is amended by R64** (2026-12-09): the non-`--json` text surface is still byte-identical except
  for a classified provider failure, whose fix is now selected from the cause instead of the generic help
  line. The message line did not move. The witness was renamed from `…TextSurfaceIsUnchanged` to
  `TestPlanProviderFailureTextCarriesTheCause`, because a test named "unchanged" that asserts changed text is
  the class this release exists to remove.
- **R58.2 is amended**: "byte-identical to v1.7.0" holds for the inputs v1.7.0 knew; a declared
  `network_group`/`network_subnet` now appears as `--security-group-ids`/`--subnet-id`, which is new output
  by design.
- **`provider_key` is now required to print a command.** A card scaffolded on v1.7.0 refuses with
  `missing: provider_key` and `supply: james set <id> provider_key=…` until that one `set` runs — the stem
  guess that used to satisfy it produced a command that failed at launch.
- **`resolveHint` resolves verbs and flags, not positional arity.** The scanner caught a hint with two
  positionals by reading the verb's `Use`; a future hint could still pass the sweep with a wrong arity.
- **Runtime-built hints are invisible to the source scan** (`newHint(op, name)`, the exit help line); their
  verbs come from closed sets, but the sweep cannot see the composed string.
- **`internal/next/next.go:191`** carries a hint-shaped sentence (`… with james observe --how`) that is prose
  with card-specific fields; it is allowlisted with a reason rather than rewritten.
- **R62's residual**: `internal/gates/state.go` still builds the stale finding from a stamp string and
  `next.go:53` passes a draft set. `StaleFindings` reconciles both, so the four verbs cannot disagree, but
  the finding is not yet *constructed* by the predicate.
- Carried from v1.7.0, still open: `set --json` refuses a batch; the write resolver accepts a display name
  that `findCard` does not; no `DescribeImages` read exists.

## v1.7.0 — features (2026-12-09)

Opened 2026-12-09 from go-james#133. Test for the whole release: a cold run - empty store, no console,
no source reading - takes a card from `new` to a bound, `check`-clean, costed, permission-verified
machine using only james verbs plus the one provider command james itself printed. Carries three fixes
folded from the planned v1.6.1 patch (R48-R50).

### Features (planned, not landed)

- **F23 / R51** (JMS-105) — a card with no bound instance is `state: draft`: staleness, liveness,
  freshness and service-set judgements are withheld, and the card reports what is missing to launch.
- **F24 / R52** (JMS-106) — every verb addresses a card the same way (id, name, file name, stem,
  store-relative path), and `set`/`observe` take an atomic batch: seven invocations become one.
- **F25 / R53 + R54** (JMS-107) — `james preflight <card>` answers "can this account do what this card
  needs" with no `provider_id` and no plan id; `james adapters aws` states the supported verbs, the
  unimplemented ones, and the actions each requires, from the tables the binary already holds.
- **F26 / R55** (JMS-108) — `show --why` explains a day cost line by line (rate x time, amount, source)
  so the parts sum to the total and every `?` names the missing input.
- **F27 / R56 + R57** (JMS-109, JMS-113) — `new` prints the exact provider command that would create a
  matching instance, tagged with the card id, so running it and `sync` proposes adopting it into that
  card; `catalog set-image` records the image that command needs, with the source that established it,
  because the image table ships empty and an AMI id is not something to seed.

### Fixes (planned, not landed)

Folded from the planned v1.6.1 patch by owner ruling 2026-12-09: none of the three is new behaviour, and
shipping them in the minor keeps one release number instead of two. The patch number never existed and no
tag was ever created for it.

- **JMS-102 / R48 / F20** — `list --json` rows carried no `storage_gb`/`volume_type` and their `specs`
  string ended `/ unspecified disk` for a card whose `cost_per_day` already charged for a 10 GB gp3 disk
  (#132). Rows gain the declared fields; `specs` stays the stored observation verbatim. Commit: pending.
- **JMS-103 / R49 / F21** — `set` and `observe` resolved a card path against `$PWD`, so
  `james set machines/<id>.yaml f=v` only worked with the shell inside `~/.james`. References resolve
  against the store root and may not escape `machines/`. Commit: pending.
- **JMS-104 / R50 / F22** — the seed is partly calibrated with nothing marking which rows are which
  (`t4g.micro` us-east-1 seeds 0.0136/h against a real 0.0084/h, +62%; `gp3` is exact), and a day cost
  built on it rendered identically to a probed one. Each component now carries its source from
  `fixture | probe | overlay | manual`: text names the fixture-backed component and the `catalog
  price-probe` command that fixes it, `--json` carries `price_source` as an object keyed by component,
  a fixture-backed `cost_delta` is `?` and `--yes` is refused on it, `status` excludes fixture-priced
  cards from fleet totals and says how many, and `--strict-prices` / `JAMES_PRICE_STRICT=1` withholds
  every fixture figure for scripts and CI. Commit: pending.

### In scope not yet landed

- **Priced probe of the AWS Price List API** (#133 item 6). Measured before deferring: the bulk offer
  file for one region is **445 MB** (`ap-northeast-1/index.json`, 445,489,848 bytes, refreshed daily),
  all regions **9.19 GB** (9,188,093,875 bytes), and the small query API needs SigV4. Not a card until
  someone designs the read; no R# is written for it.

### Gates at the cut

```
gofmt -l . · go build ./... · go vet ./...   clean / ok
go test -p 1 -count=1 ./...                  22 packages, rc=0, no FAIL
david validate                               105 files, 0 problems
david check                                  0 errors, 12 warnings (pre-existing classes)
david gate --phase 1.7.0                     accepted on CI (#143) — 44 criteria
```

Wave merge `2fc42a5` (PR #143). Card PRs: #134 #135 #136 #137 #138 #139 #140 #141 #142, plus two parent
commits on the wave (`fix(validate)` for the batch change entry, `fix(status)` for the draft row).

### Known issues at cut

- **`set --json` refuses a batch** (`set id a=1 b=2 --json` → usage error, nothing written). A batch
  payload needs a `--json` command entry and goldens in `internal/output`, which is a contract change;
  text carries the batch today.
- **The write resolver accepts a card's display name while `findCard` does not**, so `set "<display name>"`
  works and `show "<display name>"` does not. The two share four of five forms.
- **No `DescribeImages` read exists.** The image table is operator-recorded (R57); `new` refuses rather
  than guess, and `internal/awscli` builds no image argv.
- **A fixture-backed `cost_delta` is now `?` and `--yes` is refused on it** (R50.2). Deliberate, but it is a
  behaviour change on the apply path: a store leaning on a seeded region cannot apply a plan until a real
  price is set.
- Stderr fix lines stay generic (`run 'james --help'`) by R46.4, while the JSON envelope's fix is
  actionable. Unifying them would move the frozen human surface.
- `RefusalForDenial`'s `bad_json` text is unreachable from the four billed legs (kept, unused).
- #117's create verb is still JMS-52, blocked on the owner's provisioning ruling. F27 is the scoped-down
  substitute for this release; a real create verb is not in scope.

## v1.6.0 — features (2026-12-09)

Wave 22, four cards, one theme: james stops claiming what it did not prove. `development` at `d49e629`, one wave pull request (#130).

### What lands

- **R41 / F15 / S10 — permission preflight (JMS-100, #119).** `POLICY.MISSING` errors at `check` and `plan` with no plan id and names the exact action and scope; `POLICY.PARTIAL` warns and leaves the field `unknown` (a card that can start but not `DescribeVolumes` still plans, with `per_day: ?`); `CAPABILITY.NOT_SUPPORTED` names a scope gap and is never downgradable. `--best-effort` is per verb, stamps the plan `permissions: unverified` and still requires `--yes`. The probe is the real least-privilege call (`start/stop/terminate --dry-run`, `describe-volumes --max-items 1`), never `iam:SimulatePrincipalPolicy`; no probe cache — the result is a `change_log` observation whose TTL is the plan's `expires_at`; `check` probes only a card that declares a billed intent.
- **R44 / F17 / S11 — the catalog prices a volume type (JMS-99, #118).** `volume_types` joins the embedded seed with its own `source` and `date`; `set-price` grows `--per-gb-month` beside `--hourly`; `catalog show gp3` prints `volume us-east-1: 0.0800/GB-month (source, date)`; a card declaring `storage_gb: 10` + `volume_type: gp3` shows `per_day: 2.43` instead of `?`. An unpriced type stays `?` — never `0`, never a guess.
- **R46 / F18 / S12 — a `--json` failure is JSON (JMS-93).** `plan|start|stop|destroy --json` on an adapter failure now prints one envelope on stdout where v1.5.0 printed nothing: `{"schema":1,"command":"plan","ok":false,"error":{"code":"aws_failed",…}}`. A tree-walking test covers all 19 `--json` verbs, so a new verb cannot skip it. The stderr text is byte-identical to v1.5.0.
- **R47 / F19 / S13 — a billed verb only claims what the provider returned (JMS-62).** `describe`, `start`, `stop` and `terminate` share one `validateStdout` gate: rc 0 with an unparseable body refuses `bad_json` and writes nothing, instead of stamping `state=running` on an instance nobody proved. `CurrentState` from a transition reply is deliberately not read.

### Gates at the cut

```
gofmt -l .                        → nothing
go build ./... · go vet ./...      → ok / clean
go test -p 1 -count=1 ./...        → 21 packages, rc=0, no FAIL
david validate                     → 0 problems
david check                        → 0 errors, 10 warnings (pre-existing classes)
david gate --phase 1.6.0           → accepted
```

20/20 criteria proven with quoted lines: R41.1–6, R44.1–4, R46.1–5, R47.1–5.

### Known issues at cut

- **#117's create verb stays JMS-52** (blocked, `needs_input`): provisioning scope is still the owner's ruling. R41's preflight means a denied `ec2:RunInstances` will fail the *plan* when it lands.
- **The stderr fix line is still generic** (`run 'james --help'`) while the JSON envelope's fix is actionable. R46.4 freezes the human surface byte-for-byte, so only the envelope was upgraded; unifying them is a separate change that would move human output.
- **`RefusalForDenial`'s `bad_json` text is now unreachable** from the four billed legs (it is still used by its own table). Left in place; a cleanup card, not this release.
- **#73** (operations journal) and **#81** (card comments) are untouched.

### Not proven

No live AWS call: every probe and adapter path is exercised through fakes. `ec2:DescribeVolumes` in a real IAM policy, and `run-instances --dry-run` against a real account, remain unexercised — that is what closing #117 would force.

## v1.5.0 — features (2026-12-09)

Two defects james inflicted on itself are fixed, and three capability changes ride with them. Wave 21,
one pull request (#124) into `development`.

### Fixes

- **R39 (JMS-94, #115)** — `plan start|stop|destroy` refuses a card whose `observed.provider_id` is
  empty with `PLAN.NO_PROVIDER_ID`, mints no plan id, and names `james observe … provider_id=…` as the
  fix. On v1.4.0 that plan bound a `james new` draft to another card's host and rewrote its declared
  size. (The first fix line named `james set`, which refuses observed fields — found by JMS-97 and
  corrected in `788585c`.)
- **R40 (JMS-95, #116)** — `james new` seeds a `change_log` `how` the evidence gate accepts, so a
  freshly scaffolded card passes `james check` with zero findings instead of failing its own gate.

### Features

- **R43 / F16 (JMS-98, #118)** — a card declares and observes `storage_gb`/`volume_type`; `show`
  renders `storage: 10 GB gp3` through one rule (`model.DiskLabel`, `unknown` when undeclared);
  `per_day` carries the volume when a rate is known; the import path stops dropping the legacy
  `storage_gb` it already decoded.
- **R42 (JMS-97, #117 carve-out)** — `james new` no longer implies it creates a machine, and prints
  the real next step (`observe … provider_id=`, `sync`, or `adopt`).
- **R41 / F15 / S10 (JMS-96, #119 — contract only)** — permission preflight contract approved:
  `POLICY.MISSING` errors at plan with no plan id, `POLICY.PARTIAL` warns and leaves the field
  unknown, `CAPABILITY.NOT_SUPPORTED` names a scope gap instead of an IAM gap; per-verb
  `--best-effort`, no probe cache, action-only fix lines, `check` probes only for a declared billed
  intent. **No code** — the codes are JMS-100.

### Gates at the cut

`development` at `c7f7d54` (wave 21, PR #124): `gofmt -l .` empty; `go build ./...` and
`go vet ./...` clean; `GOFLAGS=-mod=readonly go test -p 1 -count=1 ./...` green across 21 packages;
`david validate` 74 files / 0 problems; `david check` 0 errors / 8 warnings (the pre-existing
`evidence_level_low` ones plus the frozen-`AGENTS.md` and guide warnings); `david gate --phase 1.5.0`
**accepted**. Eleven criteria passed with quoted lines — R39.1–R39.3, R40.1–R40.3, R42.1–R42.3,
R43.1–R43.2 — and R39/R40/R42/R43 are `done` with F16 `shipped`.

The store caught what CI cannot: merging the cards shifted line citations in `new_test.go`,
`start_test.go`, `destroy_test.go` and `set_test.go`, and `david check` went from 0 errors to 7. All
rebased (`2c26018`, `94ade36`), plus `R30`'s body, which still described the `catalog:<id>@<date>`
provenance this release removes.

### Known issues at cut

- R44 (catalog volume pricing) and R41's implementation (the `POLICY.PARTIAL` warning) are `1.6.0`: a
  declared disk renders `per_day: ?` until they land. Cards JMS-99 and JMS-100.
- R41/F15 have no implementation yet — `grep -rn "POLICY\.\|CAPABILITY\." internal/` is empty.
- #117's create verb stays JMS-52. #73 (operations journal) and #81 (card comments) are untouched.
- A card that declares a disk still shows `… / unspecified disk` in its observed `specs`: that string
  is a stored observation copied verbatim (R37/S9 §7), not derived from the declared value. Open
  question for the owner.
- `james set` takes a path (`machines/<card>.yaml`), while `show`/`list`/`check` and the billed verbs
  take a card id.

### Not proven

No live AWS read — the adapter paths are untouched this release. `james adopt` end-to-end and a live
`DescribeVolumes` are unproven.

## v1.4.0 — features (2026-12-04)

Two requirements (R37, R38) delivered as wave 20. A card can record one version per workload, keyed
by workload name, and every `list --json` row carries the machine's `size` and `specs`. Both changes
are additive: `schema` stays `1` and no v1.3.0 reader changes.

**Gates at the cut.** `development` at `ba0e0e2` (wave 20, PRs #111 and #112): `gofmt -l .` empty,
`go vet ./...` and `go build ./...` clean, `GOFLAGS=-mod=readonly go test -p 1 -count=1 ./...` green,
`david validate` 64 files / 0 problems, `david check` 0 errors / 7 warnings (the frozen `AGENTS.md`
and guide warnings plus the five pre-existing `evidence_level_low` ones), `david gate --phase 1.4.0`
**accepted**, R37.1–R37.4 and R38.1–R38.8 passed with quoted lines. Both required CI checks and the
acceptance-gate job concluded pass on #111 and on #112 before each merged.

**Binary acceptance** on `make release VERSION=v1.4.0` against a throwaway `HOME`: `james v1.4.0`;
`new` wrote neither new member; `observe <card> workloads.gms=…` and `workloads.gmd=…` each wrote one
entry; `observe <card> size=t4g.large` and `specs="2 vCPU / 7802 MiB"` reached the `list --json` row
verbatim; `set <card> desired_builds.gms=v0.2.0` wrote the map and `set … desired_builds.gms=` removed
it; `show --json` carried `desired_builds` and `workloads`; `check` reported one `mismatch` on
`observed.workloads.gms.version` and `workload_absent` for a declared-but-unobserved workload;
`observe running_build=…` on a card with workloads was refused `workloads_conflict`; `validate`
reported no findings.

**Two defects the acceptance run found, both fixed in the wave:** `set <card> desired_builds.gms=`
died in the usage refusal, so S9 §4's clearing write was unreachable (`keyedClear`, #111); and
`show --json` did not project the two new members at all, because `show` builds a hand-written
projection (`showDeclared`/`showObserved`) rather than encoding the model (#112). Both now have
tests, and both would have been invisible to the unit suite alone.

### Features

- **A card records every workload it runs, keyed by name (R38).** `observed.workloads` is an ordered
  list of `{name, version}` and `declared.desired_builds` is a name-keyed map; each writer takes one
  key at a time (`james observe <card> workloads.gms=<version> --how "…"`,
  `james set <card> desired_builds.gms=<version>`), replacing an entry in place and never reordering
  the list. A name outside `^[a-z0-9][a-z0-9_-]*$` is refused as `workload_name_invalid`, two entries
  with one name as `workload_name_duplicate`, and a scalar build plus a workload collection on one
  card as `workloads_conflict`. `check` reports one `build_mismatch` per drifted workload with
  `field: observed.workloads.<name>.version`, and `workload_absent` for a desired workload that was
  never observed. (go-james#109)
- **List rows carry the machine's shape (R37).** Every `list --json` row gained `size` and `specs`,
  copied verbatim from the card's `observed` section and `""` when the card never observed them —
  never `null`, never a catalog guess. The human `james list` text surface is byte-identical, so the
  fleet tile feed stops needing one `show` per tile. (go-james#108)

### In scope not yet landed

Nothing. Ports (grafana 3000 / prometheus 9090), container identity, a fleet-tile renderer and the
card-comments half of #81 stay out of 1.4.0 by recorded ruling (S9, R37/R38 boundaries).

### Known limits at cut

- The clearing write is proven through the front door for both halves: `set <card>
  desired_builds.gms=` and `observe <card> workloads.gms= --how …` remove that one entry, and clearing
  the last entry drops the member so the card renders as it did before v1.4.0.
- The wave is proven on throwaway stores with the real verbs; no live host was carded with four
  workloads, so the four-workload acceptance in R38 is exercised as a fixture, not against a running
  machine.
- `running_build` and `desired_build` keep their v1.3.0 behaviour untouched; a card that carries
  either of them still produces exactly today's findings (no `workload_absent`, no per-key mismatch).
- The pre-existing `david check` warnings are unchanged: `agents_block_missing` and `guide_outdated`
  on the frozen `AGENTS.md` and the local guides, plus five `evidence_level_low` warnings
  (R4.2, R8.1, R13.1, R13.3, R28.1).

## v1.3.0 — features (2026-12-04)

Six requirements (R31-R36) over fifteen task PRs, delivered as wave 19. Card scope became the single
source of account and region for billed verbs; plans, view rows and derived values became
machine-readable; the carried v1.2.1 debt closed.

**Gates at the cut.** `development` at `0045942` (wave 19, PR #101): `gofmt -l .` empty, `go vet ./...`
and `go build ./...` clean, `GOFLAGS=-mod=readonly go test -p 1 -count=1 ./...` green, `david validate`
60 files / 0 problems, `david check` 0 errors / 7 warnings, `david gate --phase 1.3.0` **accepted**.
Both required CI checks and the acceptance-gate job concluded pass on PR #101 before it merged.

**Binary acceptance** on `make release VERSION=v1.3.0` against a throwaway `HOME`: `james v1.3.0`;
`new` wrote `scope: {account: default, region: us-east-1}`; `set <card> watch.paths=/srv/app,/var/log`
wrote the block and a `change_log` entry; `watch.freshness=0s` and `watch.paths=relative/path` refused
with exit 1; `set liveness=up` and `set scope.account=other` refused; `show --json` emitted
`derived: {liveness: UNKNOWN, freshness: UNKNOWN, service_set: [UNKNOWN]}`; `status --by-card --json`
rows carried all thirteen members; `validate` reported no findings and `check --json` was `ok: true`;
`plan start <card>` left the card's md5 unchanged.

### Features

- **Card scope is written once at creation and consumed by billed verbs (R31).** `new` and `adopt`
  persist one account and one region; `adopt --existing` initializes a legacy card once; `start`,
  `stop`, `destroy` and `plan` refuse `scope_mismatch` or `provider_scope_missing` before any provider
  call, with no config fallback. (JMS-78, JMS-87, JMS-79) Commits: `a69ae76`, `610df92`, `4a39d6c`.
- **Append-only incarnation history (R32).** The card keeps `incarnations` (`n`, `provider_id`) and a
  successful billed apply appends one entry when the observed id is new to the card; `import-ops` seeds
  one entry from the id it reads and still writes no scope. (JMS-77, JMS-88) Commits: `ee379a1`, `d95e44f`.
- **Machine-readable plans (R33).** `plan <start|stop|destroy> <card> --json` carries `plan_id`, `verb`,
  `card`, `scope`, `adapter`, `account`, `regions`, `instance_id`, `changes`, `cost_delta`,
  `expires_at`, `requires_approval`, `source` and `summary`; `--json` on `destroy` and on
  `ssh`/`tunnel --print`. The plan id is byte-identical to the id the billed verb prints, one provider
  read is performed and named, and no byte is written. (JMS-80, JMS-90) Commits: `f16c798`, `20118f2`.
- **One-read per-card view and a scannable CLI (R34).** `status --by-card --json` rows carry the card's
  name, its own mismatches, its own next action and its last observation; `status --card` filters to
  one; `list` filters compose; `show` gained a summary head and lower-case JSON keys. (JMS-81, JMS-89,
  JMS-82, JMS-83) Commits: `2b2a350`, `35cdc7a`, `a64d9bf`, `e9674f1`.
- **Watch is declarable from the CLI and derived values are visible in JSON (R35).** `set` writes
  `watch.paths|processes|services|freshness` under a set-only owner class; `show --json` and
  `status --json` carry an always-present additive `derived` member, `UNKNOWN` when nothing is
  declared, while `derived_findings` is unchanged. (JMS-63) Commits: `7d830b3`.
- **Carried debt from v1.2.1 closed (R36).** One credential predicate on both sides of `set` and
  `validate`, a host-independent awscli fixture test, and a test that runs the documented CLI
  invocations from a temp store. (JMS-85, JMS-86, JMS-84) Commits: `300fa44`, `00766f0`, `14db75d`.

### Fixes

- The wave's CI ran a hand-rolled Python wrapper in front of the acceptance gate; it now calls the
  released `david gate --phase <version>` verb directly, scoped to `development`-base PRs. (JMS-91,
  JMS-92) Commits: `63fad9b`, `7dad213`.

### In scope not yet landed

Nothing. The operations/session journal (#73) and the card-comments half of #81 are out of 1.3.0 by
recorded ruling, and JMS-62 (billed verbs ignoring a bad JSON response body) stays open on the board.

### Known limits at cut

- No live billed action (`start`/`stop`/`destroy`) was applied to a real instance; every plan/apply
  proof uses the fake adapter and runner. JMS-59 remains the owner-run live smoke.
- The incarnation producer records the id the apply's own observation yields: a provider that replaces
  the instance *during* the billed call is recorded on the next observe/apply, not in that write.
- `cost_delta` is `0.00` for every priced card, because the one cost rule reads declared rates and no
  billed plan changes a declared field; a nonzero reclaim needs a per-state rate the card does not
  carry. `UNKNOWN` is emitted when either side is unpriced.
- `expires_at` is advisory (plan stamp + 15 minutes). The apply gate compares the plan id, which is
  stricter, so nothing refuses on the timestamp.
- No live probe backs `derived` or the `watch.*` acceptances; the fake runner proves the wiring, not a
  remote machine.
- `plan <verb> <card> --json` on a failing provider read prints a bare text error with a generic fix
  instead of the API envelope (JMS-93, found in this cut's audit and carded, not fixed).
- Five `evidence_level_low` warnings (R4.2, R8.1, R13.1, R13.3, R28.1) and the accepted
  `agents_block_missing`/`guide_outdated` warnings are unchanged. `AGENTS.md` is frozen by owner rule,
  so the missing david block cannot be added.

### Notes

- R33.3 was amended rather than faked: issue #76 asked `plan` to perform no provider call, which is
  impossible without breaking the one-id contract between `plan` and the billed verb. The criterion now
  requires the envelope to name its single read, and the deviation is recorded on the issue.
- README now describes the shipped surface: the billed verbs take their account and region from card
  scope (no `--account`, no required `--region`), and the profile-resolution chain is documented as
  applying to read verbs only.
- `david`: all 36 requirements `done`, 101/101 criteria passed, F13 `shipped`.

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
