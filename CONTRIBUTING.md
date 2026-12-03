# Contributing to james

This project builds `james`, a file-backed cloud-machines CLI. Read [docs/PRD.md](docs/PRD.md) first (what the product is and refuses to be), then [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) (how it is to be built). Agents also read [AGENTS.md](AGENTS.md). The charter lives outside this public repository at `/Users/kevin/Documents/Github/quantlab/products/go-james.md`.

## Branches

| Branch | Holds | Who changes it |
|---|---|---|
| `main` | released state; every commit is a tagged release or a patch on one | only by a release merge |
| `development` | the next release | docs-only changes directly; code only by pull request |
| `jms/JMS-<n>-<slug>` | one task (one card on the `go-james` board) | the task's branch, deleted after merge |

## What counts as docs-only

A change is **docs-only** when every changed path matches this allowlist:

- `docs/**`
- `*.md` in the repository root (`README.md`, `CONTRIBUTING.md`, `AGENTS.md`)
- `LICENSE`

Everything else is **code**, even when it is Markdown or JSON: `go.mod`, `go.sum`, `.github/**`, `scripts/**`, `internal/**`, `cmd/**`, the JSON Schemas and templates compiled into the binary. When in doubt it is code.

## The rule

- **Docs-only changes** are committed directly to `development`.
- **Code changes** need a pull request into `development`: one PR per task, from a branch `jms/JMS-<n>-<slug>`, where `JMS-<n>` is the card key on the `go-james` board.
- Nobody pushes code directly to `development` or `main`, and nobody uses `--no-verify` to get past a hook.
- A task is small enough to review in one sitting. Starting point to tune, not a law: keep a PR near 400 changed lines excluding tests and golden files, and split the task when it grows past that.

## A task, start to finish

1. The task card names the goal, the files the task may change (its write roots), the gates to run and the acceptance conditions. Read the card with `hermes kanban --board go-james show <id>`; the card body is the brief and wins over your instinct about what else needs fixing. Change only those files.
2. Work on the task branch. Record the baseline of each gate before editing.
3. Run the gates (below) and keep their real output — quote it, do not summarise it.
4. Open a pull request into the wave branch the task belongs to (`wave/<N>-<slug>`). Title: `type(scope): summary (JMS-<n>)`. Body: the card key, the gates run with their results, and what the change does **not** prove.
5. After review and green gates the PR is **squash-merged into the wave branch**, so the wave carries one commit per task and `development` receives one merge commit per wave.
6. The card closes with the merge commit.

Types: `feat`, `fix`, `refactor`, `test`, `docs`, `chore`, `build`, `ci`.

## Gates

Run from the repository root; all must pass before a PR.

Today, with no product code and no `david` workspace:

```
# heading/link sanity on a changed architecture doc
grep -cE '^## A[0-9]+\.' docs/ARCHITECTURE.md   # 14
# secret scan of the changed file (no output means clean)
grep -nEi '(AKIA[0-9A-Z]{16}|gho_[A-Za-z0-9]{20,}|(password|token|api[_-]?key)[[:space:]]*[:=][[:space:]]*[^[:space:]`]+)' <file>
```

Once code exists, all four must pass:

```
gofmt -l .            # prints nothing
go vet ./...
go build ./...
go test -race ./...
```

After the owner authorizes `david init` on this repository, also `david validate` (0 problems), `david check` (0 errors) and `david doctor` (no unmanaged Markdown). Do not run `david init` before that authorization; do not loosen an assertion, skip a test or edit a gate to make it pass. A failing gate is a finding.

## Go conventions

- **Framework at the surface, standard library inside pure packages.** The CLI framework and test harness are open (D3b in the PRD/architecture); no framework is ruled yet. When one is ruled, prefer a maintained framework for flags/help instead of hand-rolling a dispatcher. Inside `internal/**` add a dependency only when it removes real complexity, and justify it in the PR: what it does, its licence, when it was last released, and why the standard library is not enough.
- **No dependency on other personal or private repositories.** `james` is standalone. Copy a small helper rather than import it.
- **No network, no database, no daemon, no language model** at runtime, and no network dependency at rest. Cloud calls happen only inside adapters. A command opens no file outside `~/.james/` (or `--store`) except a card file it is given.
- **Static binary:** build with `CGO_ENABLED=0`. Releases target macOS and Linux on arm64 and amd64.
- Pure logic (strict decode, field ownership, state gates, proposals, derived values, `next`) lives in packages with no I/O; the command layer does the I/O. No package-level mutable state.
- Wrap errors with context (`fmt.Errorf("read %s: %w", path, err)`). Every user-facing error names the file, the field and the fix.
- Tests are table-driven; command behaviour is covered by golden-file and CLI tests. Prove a new test is discriminating: break the code under test and watch it fail.
- Output is part of the public surface: compact one-line text by default and a versioned `--json` shape. Do not change either without a minor or major version bump.

## Evidence and safety

- Declared fields are written only by `set`; observed fields only by `observe` with a truthful `--how`. No field has two writers; derived values are computed, never typed.
- A billed action is two-step: print a plan, show it to the owner, and only then apply that exact plan with `--yes --plan <id>`. An agent never approves its own billed action.
- No key, token, password or credential content in a card, flag, note, `--how` text or commit message.
- A denied cloud read is `UNKNOWN`, not "gone". There is no delete; a retired machine takes the terminal `destroyed` state with a reason.

## Product documents and the local store

`docs/PRD.md` and `docs/ARCHITECTURE.md` are the durable product contract; `~/.james/` holds machine facts and is local-only, never versioned in this repository. Do not create plan, progress or report files here — a task's report goes on its card or in the PR body. Do not restate a PRD "shall" as new truth; the requirement file owns it.

## Releases

1. All gates green on `development`, plus a fresh `david validate` and `david check` once `david init` exists.
2. One pull request `development` → `main`; its body is the release notes, the gate output and the list of what was not verified.
3. Merge with `--no-ff` so the release is one visible merge, tag `vX.Y.Z` on `main`, then merge `main` back into `development`.
4. A fix to a released version is a patch, and it follows the wave model rather than the tag:
   1. cut `wave/<N>-<slug>` from `development`;
   2. every task branches `jms/JMS-<n>-<slug>` from the wave branch and opens its PR **into the wave branch**;
   3. after every task PR is merged and the full suite is green on the wave, one PR `wave/<N>` → `development`;
   4. the release PR `development` → `main` is what publishes; `vX.Y.Z` is tagged on that merge commit, never on `development`;
   5. merge `main` back into `development`.

   Known limitations are written into the release notes, never silently dropped.
