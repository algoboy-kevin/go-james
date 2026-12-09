---
id: DOC4
title: "JSON contract register"
kind: "DOC"
summary: "Versioned --json envelope register for the read-only viewer"
state: "current"
links: ["R12"]
body: |
  # JSON contract register — schema v1

  This document registers the frozen `--json` surface a viewer renders. Its
  authority is `docs/PRD.md` §10 (command surface) and §12 (agent guidance),
  together with the schema pinned in `internal/output/contract.go` and one
  rendered envelope per verb under `testdata/json/`. It is a pointer, not a copy:
  `internal/output/viewer.go` derives every row below from `output.Registry()`
  and `output.SchemaVersion` at call time, and `internal/output/viewer_test.go`
  fails if the register, the frozen contract or this document disagree.

  | verb | envelope keys | source |
  |---|---|---|
  | adapters | schema, command, ok, providers, flags, capabilities | `internal/output/contract.go`, `testdata/json/adapters.json` |
  | catalog list | schema, command, ok, specs, findings | `internal/output/contract.go`, `testdata/json/catalog list.json` |
  | catalog refresh | schema, command, ok, specs, source, findings | `internal/output/contract.go`, `testdata/json/catalog refresh.json` |
  | catalog show | schema, command, ok, spec, source, findings | `internal/output/contract.go`, `testdata/json/catalog show.json` |
  | check | schema, command, ok, findings | `internal/output/contract.go`, `testdata/json/check.json` |
  | destroy | schema, command, ok, plan_id, verb, card, scope, adapter, account, regions, instance_id, changes, cost_delta, price_source, expires_at, requires_approval, source, summary | `internal/output/contract.go`, `testdata/json/destroy.json` |
  | doctor | schema, command, ok, store_ok, card_count, unmanaged_count, schema_version, unmanaged, duplicate_ids, findings, health_findings | `internal/output/contract.go`, `testdata/json/doctor.json` |
  | list | schema, command, ok, cards, findings | `internal/output/contract.go`, `testdata/json/list.json` |
  | next | schema, command, ok, action | `internal/output/contract.go`, `testdata/json/next.json` |
  | observe | schema, command, ok, card, field, how | `internal/output/contract.go`, `testdata/json/observe.json` |
  | plan | schema, command, ok, plan_id, verb, card, scope, adapter, account, regions, instance_id, changes, cost_delta, price_source, expires_at, requires_approval, source, summary | `internal/output/contract.go`, `testdata/json/plan.json` |
  | preflight | schema, command, ok, card, adapter, verdicts | `internal/output/contract.go`, `testdata/json/preflight.json` |
  | set | schema, command, ok, card, field, value | `internal/output/contract.go`, `testdata/json/set.json` |
  | show | schema, command, ok, card, body, section, cost_per_day, cost, price_source, findings, derived | `internal/output/contract.go`, `testdata/json/show.json` |
  | ssh | schema, command, ok, argv, host, port, user, key_path | `internal/output/contract.go`, `testdata/json/ssh.json` |
  | status | schema, command, ok, total, counts, costs, cost_total, excluded_fixture, stale, mismatches, findings, derived_findings, next, derived | `internal/output/contract.go`, `testdata/json/status.json` |
  | status by-card | schema, command, ok, cards, findings, next | `internal/output/contract.go`, `testdata/json/status by-card.json` |
  | sync | schema, command, ok, adapter, account, regions, max_age, proposals, skipped, findings | `internal/output/contract.go`, `testdata/json/sync.json` |
  | tunnel | schema, command, ok, argv, host, port, user, key_path, forward | `internal/output/contract.go`, `testdata/json/tunnel.json` |
  | validate | schema, command, ok, findings | `internal/output/contract.go`, `testdata/json/validate.json` |
  | version | schema, command, ok, version | `internal/output/contract.go`, `testdata/json/version.json` |

  The ops plugin is a read-only viewer over these envelopes and edits no facts (D5 / PRD §11).

  ## The `list` row carries the machine's shape

  Every object in the `cards` member of the `list` envelope carries `size` and
  `specs`, copied verbatim from that card's `observed` section. A card that
  never observed them reports `""` for both — never `null`, never a catalog
  value, never a default. The row's members are listed here rather than in the
  registry `Fields`, because they are read-model copies of two stored fields and
  not a new envelope field. The human `list` text surface is unchanged: the two
  members exist on the JSON row only, so a v1.3.0 consumer of the text output
  sees the same bytes.

  ## Two optional card members

  `show --json` renders the whole card, so two optional members appear under
  `card` with no envelope work of their own:

  - `card.declared.desired_builds` — a map from a workload name to the version
    it should run. `set` writes one entry per invocation
    (`james set <card> desired_builds.<name>=<version>`); an empty value removes
    that entry, and clearing the last entry drops the member. It cannot be
    written while `card.declared.desired_build` is non-empty.
  - `card.observed.workloads` — an ordered list of `{name, version}`, in the
    order the workloads were observed. `observe` writes one entry per
    invocation (`james observe <card> workloads.<name>=<version> --how "<read>"`);
    an empty value removes that entry. It cannot be written while
    `card.observed.running_build` is non-empty.

  A workload name matches `^[a-z0-9][a-z0-9_-]*$`. Both members are omitted
  from a rendered card when empty, so a card that carries neither is
  byte-identical to a v1.3.0 card — including its `show --json` line.

  ## The schema version stays 1

  The envelope header field stays `schema: 1`. This change is additive: no
  member is renamed, retyped or removed, and the shipped v1.3.0 readers
  (`list`, `status`, `show`) keep working against a v1.4.0 store. A version
  bump is reserved for a shape that breaks a v1.3.0 reader (spec S9 §7).
---
