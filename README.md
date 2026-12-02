# go-james

A file-backed product CLI for cloud machines, intended as the backend for a future replacement of the `hermes-ops` plugin — the same shape as `david` behind `hermes-product`.

Status: **1.1.0 is the first cut** — the fleet ledger (1.0.0 scope) plus cutover readiness, released as tag `v1.1.0`. No live AWS or SSH call has been made against it yet (JMS-59), so the provider paths are proven only through injected fake runners; see [PRD §19](docs/PRD.md#open) for the remaining limitations and [CHANGELOG.md](CHANGELOG.md) for what moved.

## Proposed command surface

The table below is the shipped surface as of 1.1.0; it follows the shape of david's Commands table. Every verb accepts `-h, --help`, and every read verb accepts `--json` (a versioned `{"schema":1,...}` envelope). The invocation notes under the table are part of the contract too.

| Verb | What it does | Flags |
|---|---|---|
| `adapters` | list the available adapters and the flags each accepts | `--json` |
| `adopt` | create one card from an instance `sync` found but no card owns | `--account`, `--region`, `--name` |
| `catalog` | the offline instance catalog: `list`, `show`, `set-price`, `refresh`, `apply` | see below |
| `check` | check machine cards: duplicate IDs, unresolved refs, state gates, evidence and staleness | `--json`, `--max-age`, `--strict` |
| `destroy` | plan a real `terminate-instances` destroy, or apply its exact plan | `--plan`, `--yes`, `--reason`, `--account`, `--region`, `--how` |
| `doctor` | report store health and unmanaged Markdown (read-only) | `--json` |
| `export` | write a portable, deterministic tar.gz backup of the local store | `--out`, `--force`, `--dry-run` |
| `import-ops` | create one card per machine from a frozen ops SQLite store | `--dry-run` |
| `init` | create the `~/.james/` skeleton and config without overwriting files | `--store`, `--dry-run`, `--yes` |
| `list` | print one line per machine card | `--adapter`, `--state`, `--json` |
| `new` | scaffold one machine card with the next free ID | `--adapter`, `--dry-run` |
| `next` | print the next action, why, which files to read and the fixed steps | `--json` |
| `observe` | record an observed field with a required `--how` text | `--adapter`, `--how`, `--json` |
| `set` | change a declared field in place, after the state gate passes | `--json` |
| `show` | print one card's detail or body | `--body`, `--json`, `--section` |
| `ssh` | open an explicit ssh session through the system `ssh` binary | `--key`, `--user`, `--port`, `--tty`, `--timeout`, `--print` |
| `status` | dashboard: counts by state, cost, drift, stale cards and next action | `--adapter`, `--json` |
| `sync` | compare cards with cloud APIs and print read-only proposals | `--adapter`, `--account`, `--region`, `--max-age`, `--json` |
| `sync --apply` | apply an exact proposal after owner confirmation | `--plan`, `--yes` |
| `tunnel` | forward a local port to a host through the system `ssh` binary (`-N -L`) | `--local`, `--remote`, `--key`, `--user`, `--port`, `--timeout`, `--print` |
| `start` / `stop` | plan a billed action, then apply the printed plan after confirmation | `--plan`, `--yes` |
| `validate` | check machine cards against their schemas | `--format`, `--json` |
| `version` | print the version | `--json` |

Global flags:

| Flag | Description |
|---|---|
| `--adapter <name>` | select one adapter, or `all` for every configured adapter |
| `--account <name>` | named credential profile/context; optional when the store config names one; never a token on the command line |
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
- `catalog list` / `show` / `refresh` accept `--json`; `set-price` and `apply` are writes and stay text-only (`set-price --region --hourly [--monthly]`, `apply <spec-id> <card> --region`).
- `catalog refresh --from` takes a local path only in 1.1.0: a URL source would need the network, which R19 confines to the runner seam.
- `export` writes an archive file; it never streams to stdout, so there is no `--json` form.
- `adopt` takes one provider id. It names the card from the instance's `Name` tag, refuses an untagged instance rather than inventing a name, and refuses a duplicate before spending a provider call.
- `import-ops` reads the source SQLite store read-only through `sqlite3` behind the runner seam; it copies no credential value and reports dropped values as a count.
- `ssh` and `tunnel` execute through the runner seam on the shipped binary; `--print` remains the dry preview and starts nothing.

## Adapters

An adapter is one provider implementation. Every adapter exposes the same operations — `observe` (read-only cloud call), `propose` (differences against the cards), and the two-step, plan-gated `start`, `stop` and `destroy` — and accepts the same flag names. Adding a provider later means implementing that contract, not inventing a new command tree.

| Adapter | What it does | Flags |
|---|---|---|
| `aws` | Reads EC2 instances: state, address, size, launch time and running/stopped cost inputs | `--account <profile>`, `--region <region>` (repeatable) |
| `digitalocean` | Reads Droplets: state, address, size, region and cost inputs | `--account <context>`, `--region <slug>` (repeatable) |

Credentials are named profiles/contexts only; no key, token or password appears in a flag, note or `--how` text.

### Choosing the AWS profile once

`sync`, `start`, `stop`, `destroy` and `adopt` resolve the AWS profile in this order:

1. `--account <profile>` on the command line — wins over the store config;
2. the `account` of the `aws` entry in `~/.james/config.yaml`;
3. `default` — so an existing store keeps the profile earlier builds used.

`james init` writes `adapters: []`. To stop passing `--account` on every call, replace that line with:

```yaml
adapters:
  - name: aws
    account: kevin
    regions: [ap-northeast-1]
```

`kevin` is the profile name from `~/.aws/config`; the value is never a key, token or password. `james validate ~/.james/config.yaml` accepts a profile name and refuses a credential-shaped value (`secret_value_refused`) or a name that cannot be a `--profile` slot (`profile_name_invalid`). `ssh` and `tunnel` take a host, key pointer and user, not an account, so they are unaffected.
