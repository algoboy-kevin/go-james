---
id: S9
title: "v1.4.0 observed workloads and the list-row shape"
summary: "Approved v1.4.0 contract: per-workload observed versions keyed by name, and size/specs on every list row."
state: approved
requirements: ["R37", "R38"]
needs: []
paths: ["internal/model/card.go", "internal/schema/machine.schema.json", "internal/cmd/list.go", "internal/cmd/set.go", "internal/cmd/observe.go"]
blocked: false
body: "go-james#109 (a card records one workload) and go-james#108 (list rows carry no shape). This spec pins the member names, the writer syntax, the stable codes and the places that must stay byte-identical."
---

## Contract

### 1. Two new members, both optional

```yaml
declared:
  desired_builds:            # map, workload name -> desired version
    gms: v0.1.2-dev-aff9ff8
    gmd: v0.3.1
observed:
  workloads:                 # ordered list, the order they were observed in
    - name: gms
      version: v0.1.2-dev-aff9ff8
    - name: gmd
      version: v0.3.1
```

`desired_builds` is a set of expectations, so it is a map (YAML renders keys sorted, so
order carries no meaning). `workloads` is a record of what was seen, so it is a list and
the file order is preserved; nothing sorts it.

Both are omitted from the rendered card when empty, so a card that has neither is
byte-identical to a v1.3.0 card.

### 2. The value member is `version`

It holds a git tag for a first-party engine (`v0.1.2-dev-aff9ff8`) and a semver for a
third-party service (`11.2.0`). `build` already means the scalar `running_build`, and
`tag` is a git word that third-party versions do not obey.

### 3. The name is the key

`^[a-z0-9][a-z0-9_-]*$` — a process or service name (`gms`, `gmd`, `grafana`,
`prometheus`), the same vocabulary `watch.services` uses. A name outside that shape is
refused with `workload_name_invalid`; two entries with the same name are refused at
validation with `workload_name_duplicate`.

### 4. Writer syntax

```
james set <card> desired_builds.<name>=<version>
james observe <card> workloads.<name>=<version> --how "<read>"
```

- An empty value removes that one entry (`desired_builds.gms=` / `workloads.gms=`); clearing
  the last entry removes the whole member.
- One entry is written or replaced; the other entries are untouched and their order is kept.
- `fields` resolves `<member>.<name>` to the member's owner row, so ownership, the refusal
  text and the retry command all keep one source.

### 5. One truth

A card cannot carry both a scalar build and a workload list:

- `running_build` non-empty with `workloads` non-empty → refused on write and reported by
  `validate` as `workloads_conflict`;
- the declared pair (`desired_build` / `desired_builds`) follows the same rule for the same
  reason: two expectations with no rule for which one wins is a card that cannot be checked.

The refusal names both members and writes nothing.

### 6. Findings

- `build_mismatch` (existing `MismatchCode`) is reported once per drifted workload, with
  `field: observed.workloads.<name>.version` and a message naming the workload.
- `workload_absent` is reported for a name in `desired_builds` with no entry in
  `observed.workloads`: not seen and at-the-desired-version must never collapse.
- A card with neither member produces exactly today's findings.

### 7. Envelopes

- `list --json` rows gain `size` and `specs`, copied verbatim from the card's `observed`
  section, `""` when unobserved — never `null`, never a catalog guess, never a default.
- `show` already renders the whole card, so `workloads` and `desired_builds` appear with no
  envelope work.
- `schema` stays `1`. This wave is additive: no member is renamed, retyped or removed, and
  the shipped v1.3.0 readers (`list`, `status`, `show`) keep working against a v1.4.0 store.
  A schema bump is reserved for a shape that breaks a v1.3.0 reader; `docs/json-contract.md`
  records the two new members and says so.

### 8. What must not change

- `james list`'s text surface is byte-identical.
- A single-workload card's `--json` output is byte-identical.
- `set` stays the only writer of `declared.*`, `observe` the only writer of `observed.*`,
  and the pure model reads no clock.

## Verification

Criteria R37.1–R37.4 and R38.1–R38.8 in the requirement files, each passed with a quoted
test line; `david gate --phase 1.4.0` accepted before the wave merges.
