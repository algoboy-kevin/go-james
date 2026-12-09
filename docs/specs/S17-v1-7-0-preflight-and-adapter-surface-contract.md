---
id: S17
title: "v1.7.0 preflight and adapter surface contract"
summary: "`james preflight <card>` exposes the S10 probe table before any plan; `james adapters <name>` exposes the capability and action tables."
state: implemented
requirements: ["R53", "R54"]
needs: ["S10"]
paths: ["internal/gates", "internal/cmd", "internal/adapter"]
blocked: false
body: "The contract for the two read-only surfaces: permissions before a plan, and capabilities before a guess."
---

## Contract

1. **`preflight <card>`.** Resolves the card without requiring `provider_id`; for each verb the adapter implements *on that card's shape*, prints one line: verb, verdict, action, scope. It runs the same probe calls as S10 (`start|stop|terminate-instances --dry-run`, `describe-volumes --max-items 1`) and never `iam:SimulatePrincipalPolicy`.
2. **Exit.** 0 when no verdict is MISSING; 1 when any is; 2 for a usage error. The envelope mirrors the same shape under `--json`.
3. **Purity.** No plan id, no card write (hash-identical before and after), no cache - re-probing per invocation is the accepted cost, as it was for the plan gate.
4. **`adapters <name>`.** Prints implemented verbs with their required actions, then `not implemented: <verb>` for each entry in `gates.UnimplementedVerbs()`, then `would require: <actions>` for the unimplemented verb when the table holds them. `--json` carries the same structure. An unknown adapter name refuses listing the known ones.
5. **One source of truth.** Both surfaces read the tables in `internal/gates`; a test extends `UnimplementedVerbs()` and asserts the printed list and the `CAPABILITY.NOT_SUPPORTED` verdict both change.

## Open decisions

- **Which verbs does `preflight` probe on a draft?** Ruling: those the card's adapter implements for its declared intent - for a draft that is the launch set (R56's command implies RunInstances), plus observation (DescribeInstances/DescribeVolumes).
- **Does `preflight` require credentials?** Yes, the probes are real calls; a missing credential is `AWS.PROFILE_MISSING`-class, not a permission verdict.
- **May `adapters` list planned-but-unbuilt verbs?** Ruling: yes, under `not implemented`, never mixed into the supported list.
