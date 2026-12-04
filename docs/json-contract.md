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
  | adapters | schema, command, ok, providers, flags | `internal/output/contract.go`, `testdata/json/adapters.json` |
  | catalog list | schema, command, ok, specs, findings | `internal/output/contract.go`, `testdata/json/catalog list.json` |
  | catalog refresh | schema, command, ok, specs, source, findings | `internal/output/contract.go`, `testdata/json/catalog refresh.json` |
  | catalog show | schema, command, ok, spec, source, findings | `internal/output/contract.go`, `testdata/json/catalog show.json` |
  | check | schema, command, ok, findings | `internal/output/contract.go`, `testdata/json/check.json` |
  | destroy | schema, command, ok, plan_id, verb, card, scope, adapter, account, regions, instance_id, changes, cost_delta, expires_at, requires_approval, source, summary | `internal/output/contract.go`, `testdata/json/destroy.json` |
  | doctor | schema, command, ok, store_ok, card_count, unmanaged_count, schema_version, unmanaged, duplicate_ids, findings, health_findings | `internal/output/contract.go`, `testdata/json/doctor.json` |
  | list | schema, command, ok, cards, findings | `internal/output/contract.go`, `testdata/json/list.json` |
  | next | schema, command, ok, action | `internal/output/contract.go`, `testdata/json/next.json` |
  | observe | schema, command, ok, card, field, how | `internal/output/contract.go`, `testdata/json/observe.json` |
  | plan | schema, command, ok, plan_id, verb, card, scope, adapter, account, regions, instance_id, changes, cost_delta, expires_at, requires_approval, source, summary | `internal/output/contract.go`, `testdata/json/plan.json` |
  | set | schema, command, ok, card, field, value | `internal/output/contract.go`, `testdata/json/set.json` |
  | show | schema, command, ok, card, body, section, cost_per_day, findings, derived | `internal/output/contract.go`, `testdata/json/show.json` |
  | ssh | schema, command, ok, argv, host, port, user, key_path | `internal/output/contract.go`, `testdata/json/ssh.json` |
  | status | schema, command, ok, total, counts, costs, stale, mismatches, findings, derived_findings, next, derived | `internal/output/contract.go`, `testdata/json/status.json` |
  | status by-card | schema, command, ok, cards, findings, next | `internal/output/contract.go`, `testdata/json/status by-card.json` |
  | sync | schema, command, ok, adapter, account, regions, max_age, proposals, skipped, findings | `internal/output/contract.go`, `testdata/json/sync.json` |
  | tunnel | schema, command, ok, argv, host, port, user, key_path, forward | `internal/output/contract.go`, `testdata/json/tunnel.json` |
  | validate | schema, command, ok, findings | `internal/output/contract.go`, `testdata/json/validate.json` |
  | version | schema, command, ok, version | `internal/output/contract.go`, `testdata/json/version.json` |

  The ops plugin is a read-only viewer over these envelopes and edits no facts (D5 / PRD §11).
---
