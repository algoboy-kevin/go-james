# go-james

A file-backed product CLI for cloud machines, intended as the backend for a future replacement of the `hermes-ops` plugin — the same shape as `david` behind `hermes-product`.

Status: the 1.0.0 CLI is built on `development` but **not cut or released** — no tag, no release notes and no owner acceptance yet; see [PRD §19](docs/PRD.md#open) for the known limitations.

## Proposed command surface

The table below is the shipped surface as of 1.0.0 on `development`; it follows the shape of david's Commands table. Every verb accepts `-h, --help`, and every read verb accepts `--json` (a versioned `{"schema":1,...}` envelope). The invocation notes under the table are part of the contract too.

| Verb | What it does | Flags |
|---|---|---|
| `adapters` | list the available adapters and the flags each accepts | `--json` |
| `check` | check machine cards: duplicate IDs, unresolved refs, state gates, evidence and staleness | `--json`, `--max-age`, `--strict` |
| `doctor` | report store health and unmanaged Markdown (read-only) | `--json` |
| `init` | create the `~/.james/` skeleton and config without overwriting files | `--store`, `--dry-run`, `--yes` |
| `list` | print one line per machine card | `--adapter`, `--state`, `--json` |
| `new` | scaffold one machine card with the next free ID | `--adapter`, `--dry-run` |
| `next` | print the next action, why, which files to read and the fixed steps | `--json` |
| `observe` | record an observed field with a required `--how` text | `--adapter`, `--how`, `--json` |
| `set` | change a declared field in place, after the state gate passes | `--json` |
| `show` | print one card's detail or body | `--body`, `--json`, `--section` |
| `status` | dashboard: counts by state, cost, drift, stale cards and next action | `--adapter`, `--json` |
| `sync` | compare cards with cloud APIs and print read-only proposals | `--adapter`, `--account`, `--region`, `--max-age`, `--json` |
| `sync --apply` | apply an exact proposal after owner confirmation | `--plan`, `--yes` |
| `start` / `stop` | plan a billed action, then apply the printed plan after confirmation | `--plan`, `--yes` |
| `validate` | check machine cards against their schemas | `--format`, `--json` |
| `version` | print the version | `--json` |

Global flags:

| Flag | Description |
|---|---|
| `--adapter <name>` | select one adapter, or `all` for every configured adapter |
| `--account <name>` | named credential profile/context; never a token on the command line |
| `--region <id>` | cloud region/scope; repeatable |
| `--max-age <duration>` | skip a fresh cloud read when the last observation is recent enough |
| `--json` | machine-readable envelope for the viewer and agents |

### Invocation notes

Verified against the shipped binary; exit codes are in ARCHITECTURE A7.

- `new` requires `--adapter`; a missing or unknown adapter is refused.
- `set` takes a card path; `show` and `observe` are looser and also accept a file name, a stem or a card id.
- `validate` needs at least one path.
- `--store` is accepted only by `init`.
- `check` reports staleness only when a positive `--max-age` is passed, while `status` uses a 24h default.

## Adapters

An adapter is one provider implementation. Every adapter exposes the same four operations — `observe` (read-only cloud call), `propose` (differences against the cards), `start` and `stop` (both two-step and plan-gated) — and accepts the same flag names. Adding a provider later means implementing that contract, not inventing a new command tree.

| Adapter | What it does | Flags |
|---|---|---|
| `aws` | Reads EC2 instances: state, address, size, launch time and running/stopped cost inputs | `--account <profile>`, `--region <region>` (repeatable) |
| `digitalocean` | Reads Droplets: state, address, size, region and cost inputs | `--account <context>`, `--region <slug>` (repeatable) |

Credentials are named profiles/contexts only; no key, token or password appears in a flag, note or `--how` text.
