# AGENTS.md

Instructions for AI coding agents working in this repository. The full rules are in [CONTRIBUTING.md](CONTRIBUTING.md); this file is the short version. The product requirements are in [docs/PRD.md](docs/PRD.md) and the technical design in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md).

## What this repository is

`james` is a Go CLI that keeps cloud-machine facts as YAML/Markdown cards in a **local** `~/.james/` store. The store is not versioned here: this repository holds CLI code and product documents only. Billed actions are a two-step (print a plan, then apply that exact plan with the owner's confirmation). A future ops plugin will be a read-only viewer over `james <verb> --json`; it owns no facts and writes nothing.

The CLI code and product documents are the contract. Do not invent requirements. Where they are silent or conflict, stop and report — do not pick silently. Open decisions D1, D2, D8 and D11 are listed in both documents and are not yours to settle; D3b is ruled (cobra/pflag and go.yaml.in/yaml/v3).

## Workflow rules (read before touching anything)

- **Docs-only changes** (`docs/**`, root `*.md`, `LICENSE`) go straight to the `development` branch.
- **Code changes** need a pull request into `development`: one PR per task, from a branch `jms/JMS-<n>-<slug>`.
- Never push to `main`. Never push code directly to `development`. Never use `--no-verify`.
- Change only the files your task card names (its write roots). Do not do tempting adjacent cleanups; note them in your report.
- Do not commit, push or open a PR unless your card says you may. By default the parent reviews your work and does the git steps.
- Do not create plan, progress or report files in the repository. Your report is your final message or goes on your card.
- Commit message and PR title: `type(scope): summary (JMS-<n>)`.
- `david init` ran on 2026-12-01 with `--no-agents-md --yes`; this hand-written file deliberately has no managed `david` block. Do not run `init` again here or add a managed block without a new owner ruling. The current product gates are `david validate`, `david check`, `david doctor` and `david status`.

## Go rules (short)

- The CLI framework is ruled (D3b): cobra v1.10.2 with pflag v1.0.9; strict YAML uses go.yaml.in/yaml/v3 v3.0.6. Standard library inside pure packages; every new dependency is justified in the PR (purpose, licence, last release, why the standard library is not enough).
- Do not depend on another personal or private repository. Copy a small helper instead.
- No network, database, daemon or language model at runtime; static binary (`CGO_ENABLED=0`). Cloud calls happen only inside adapters.
- Pure logic in packages with no I/O; no package-level mutable state. Wrap errors with context; user-facing errors name the file, the field and the fix.
- Table-driven tests; prove a new test is discriminating by breaking the code under test.
- No key, token, password or credential content in a card, flag, note or `--how` text — only a path or a named credential profile.

## Gates

Before any code exists, docs-only work must pass link/heading sanity and a secret scan of the changed file:

```
grep -cE '^## A[0-9]+\.' docs/ARCHITECTURE.md   # 14
grep -nEi '(AKIA[0-9A-Z]{16}|gho_[A-Za-z0-9]{20,}|(password|token|api[_-]?key)[[:space:]]*[:=][[:space:]]*[^[:space:]`]+)' docs/ARCHITECTURE.md   # no matches
```

After code exists, all must pass before a PR:

```
gofmt -l .
go vet ./...
go build ./...
go test -race ./...
```

With the david workspace present, also `david validate` (0 problems) and `david check` (0 errors). Never loosen an assertion, skip a test or edit a gate to get green. A failing gate is a finding: report the real output.

## When you are unsure

Report instead of improvising: a false premise in your card, a gate you cannot satisfy, a path outside your write roots, a decision still open in D1/D2/D8/D11, or a conflict between the card and the PRD/Architecture.
