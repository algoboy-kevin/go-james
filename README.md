# go-james

A file-backed CLI for cloud machines with a plan-gated action layer and a versioned JSON read surface. The same shape as `david` behind `hermes-product`, but with real provider paths and a shipped store.

Status: **v1.3.0 is the current release** — creation-time card scope as the single source of account/region, append-only incarnation history, machine-readable plans, one-read per-card views and the viewer-facing JSON surfaces. v1.2.0 was the first tag in this repository; 1.0.0 and 1.1.0 were never tagged. See [CHANGELOG.md](CHANGELOG.md) for what shipped and what is still a known limit.

## Install

`james` is a standalone Go CLI, like `david` — there is no Hermes plugin to enable. "Enable" means putting the binary on `PATH` and creating the local store with `james init`.

```sh
# Recommended, with the v1.3.0 tag published:
go install github.com/algoboy-kevin/go-james/cmd/james@v1.3.0

# Verify (the go-installed binary reports v1.3.0):
which james && james version
```

`go install` puts the binary in `$(go env GOPATH)/bin`. If that directory is not on `PATH`, add it (zsh):

```sh
echo 'export PATH="$(go env GOPATH)/bin:$PATH"' >> ~/.zshrc
source ~/.zshrc
```

To build from the tag instead:

```sh
git clone --branch v1.3.0 --depth 1 https://github.com/algoboy-kevin/go-james.git
cd go-james
mkdir -p "$HOME/bin"
go build -o "$HOME/bin/james" ./cmd/james
echo 'export PATH="$HOME/bin:$PATH"' >> ~/.zshrc
source ~/.zshrc
which james && james version
```

A source build prints `james (devel)`; only a versioned `go install` or a `-ldflags -X ...stamped=v1.3.0` build prints `v1.3.0`. That is deliberate — the binary never invents a version number.

### Enable for agents and non-interactive shells

`~/.zshrc` is read by interactive shells (your terminal and agents that start one). Cron jobs, GUI apps and non-interactive `sh -c` do not read it; for those, put the same export in `~/.zshenv`:

```sh
echo 'export PATH="$(go env GOPATH)/bin:$PATH"' >> ~/.zshenv
```

Then create the store once:

```sh
james init --yes        # creates ~/.james/{config.yaml,schema/,machines/}
james list --json       # empty store, exit 0
```

To stop passing `--account` on every AWS call, set the profile name in `~/.james/config.yaml` as shown under [Adapters](#adapters). The value is a profile name, never a credential.

### Update and undo

Re-run the same `go install ...@v1.3.0` (or `@latest`) command; there is no self-updater and no daemon. To undo: remove the `export PATH` line you added and delete the binary (`rm "$HOME/bin/james"` or the `go install` target). Workspace `schema_version` is versioned separately from the binary.

## Command surface

The table below is the shipped surface as of v1.3.0; it follows the shape of david's Commands table. Every verb accepts `-h, --help`, and every read verb accepts `--json` (a versioned `{"schema":1,...}` envelope). The invocation notes under the table are part of the contract too.

| Verb | What it does | Flags |
|---|---|---|
| `adapters` | list the available adapters and the flags each accepts | `--json` |
| `adopt` | create one card from a provider instance, or initialize the scope of a legacy card once | `--account`, `--region`, `--name`, `--existing <card>` |
| `catalog` | the offline instance catalog: `list`, `show`, `set-price`, `refresh`, `apply` | see below |
| `check` | check machine cards: duplicate IDs, unresolved refs, state gates, evidence and staleness | `--json`, `--max-age`, `--strict` |
| `destroy` | plan a real `terminate-instances` destroy, or apply its exact plan | `--plan`, `--yes`, `--reason`, `--region`, `--how`, `--json` |
| `doctor` | report store health and unmanaged Markdown (read-only) | `--json` |
| `export` | write a portable, deterministic tar.gz backup of the local store | `--out`, `--force`, `--dry-run` |
| `import-ops` | create one card per machine from a frozen ops SQLite store | `--dry-run` |
| `init` | create the `~/.james/` skeleton and config without overwriting files | `--store`, `--dry-run`, `--yes` |
| `list` | print one line per machine card, filtered | `--adapter`, `--state`, `--account`, `--region`, `--stale`, `--keep`, `--json` |
| `new` | create a machine card draft with the next free ID and its creation-time scope | `--adapter`, `--dry-run`, `--account`, `--region`, `--spec` |
| `next` | print the next action, why, which files to read and the fixed steps | `--json` |
| `observe` | record an observed field with a required `--how` text | `--adapter`, `--how`, `--json` |
| `plan` | print the billed plan for `start`, `stop` or `destroy` as text or one JSON envelope; one read, no writes | `--account`, `--region`, `--how`, `--json` |
| `set` | change a declared field (or a `watch.*` member) in place, after the state gate passes | `--json` |
| `show` | print one card's detail or body; the text head names address, next and last observed | `--body`, `--json`, `--section` |
| `ssh` | open an explicit ssh session through the system `ssh` binary | `--key`, `--user`, `--port`, `--tty`, `--timeout`, `--print` |
| `status` | dashboard: counts by state, cost, drift, stale cards and next action; `--by-card` one row per card, `--card` one card | `--adapter`, `--card`, `--by-card`, `--json` |
| `sync` | compare cards with cloud APIs and print read-only proposals | `--adapter`, `--account`, `--region`, `--max-age`, `--json` |
| `sync --apply` | apply an exact proposal after owner confirmation | `--plan`, `--yes` |
| `tunnel` | forward a local port to a host through the system `ssh` binary (`-N -L`) | `--local`, `--remote`, `--key`, `--user`, `--port`, `--timeout`, `--print` |
| `start` / `stop` | plan a billed action, then apply the printed plan after confirmation | `--plan`, `--yes`, `--region`, `--how` |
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
- `start`, `stop`, `destroy` and `plan` take the card reference the read verbs accept (`id`, stem, file name or `machines/<file>.yaml`). Since v1.3.0 the account and region come from the card's creation-time `scope`: a flag that contradicts it is refused (`scope_mismatch`), and a card with no scope is refused (`provider_scope_missing`) before any provider call, with no config fallback (D-4). `--region` is therefore no longer required on a billed verb. An omitted `--how` on an `aws` card defaults to the `ec2:DescribeInstances` read the plan performs; a non-aws card still refuses a missing `--how`.
- `plan <start|stop|destroy> <card> --json` prints one envelope with `plan_id`, `verb`, `card`, `scope`, `adapter`, `account`, `regions`, `instance_id`, `changes`, `cost_delta`, `expires_at`, `requires_approval`, `source` and `summary`. It performs exactly one provider read, names it in `source`, and writes no bytes. `cost_delta` is the per-day difference of the one cost rule, and `UNKNOWN` when either side is unpriced. `expires_at` is advisory; the apply gate compares the plan id, which is stricter.
- `status --by-card --json` returns one row per card carrying `card`, `path`, `adapter`, `account`, `region`, `state`, `per_day`, `stale`, `findings`, `name`, `mismatches`, `next` (that card's own advice) and `last_observed_at`; `status --card <id>` filters to one card in text and JSON.
- `show --json`, `status --json` and `status --by-card --json` carry a top-level `derived` member (`liveness`, `freshness`, `service_set`) computed from the same read the text surface prints, `UNKNOWN` when the card declares no `watch:` block. `derived_findings` and `show --section derived` are unchanged.
- `set` writes `watch.paths`, `watch.processes`, `watch.services` and `watch.freshness` for a card that declares what to probe: comma-separated lists, absolute paths only, freshness a positive Go duration. An empty value clears a member. `liveness`, `freshness` and `service_set` are derived and have no writer; `scope.account` and `scope.region` are written once at creation and are immutable.
- `validate` needs at least one path.
- `--store` is accepted only by `init`.
- `check` reports staleness only when a positive `--max-age` is passed, while `status` uses a 24h default.
- `catalog list` / `show` / `refresh` accept `--json`; `set-price` and `apply` are writes and stay text-only (`set-price --region --hourly [--monthly]`, `apply <spec-id> <card> --region`).
- `catalog refresh --from` takes a local path only, as of v1.3.0: a URL source would need the network, which R19 confines to the runner seam.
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

`sync`, `list`, `status`, `check` and `adopt` resolve the AWS profile in this order:

1. `--account <profile>` on the command line — wins over the store config;
2. the `account` of the `aws` entry in `~/.james/config.yaml`;
3. `default` — so an existing store keeps the profile earlier builds used.

**Billed verbs do not use that chain.** `start`, `stop`, `destroy` and `plan` take the account and region from the card's creation-time `scope`, which `new` and `adopt` write once; a scopeless card is refused rather than billed against a global default (D-4), and `adopt <provider-id> --existing <card>` initializes the scope of a card created before v1.3.0, once.

`james init` writes `adapters: []`. To stop passing `--account` on every call, replace that line with:

```yaml
adapters:
  - name: aws
    account: <your-aws-profile>
    regions: [<your-region>]
```

Use the profile name you already have in `~/.aws/config`; it is a name, never a key, token or password. `james validate ~/.james/config.yaml` accepts a valid profile name and refuses a credential-shaped value (`secret_value_refused`) or a name that cannot be a `--profile` slot (`profile_name_invalid`). `ssh` and `tunnel` take a host, key pointer and user, not an account, so they are unaffected.
