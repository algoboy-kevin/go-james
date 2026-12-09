# go-james

A file-backed CLI for cloud machines with a plan-gated action layer and a versioned JSON read surface. The same shape as `david` behind `hermes-product`, but with real provider paths and a shipped store.

Status: **v1.8.0 is the current release** — adapter-general provision rendering (the printed launch command is built by the adapter, not the CLI), card fields for the provider-side key and network placement, one staleness predicate behind every verb, price provenance per component, and a printed-command handoff that `sync` closes by adoption. See [CHANGELOG.md](CHANGELOG.md) for what shipped and what is still a known limit.

## Install

`james` is a standalone Go CLI, like `david` — there is no Hermes plugin to enable. "Enable" means putting the binary on `PATH` and creating the local store with `james init`.

```sh
# Recommended, with the v1.8.0 tag published:
go install github.com/algoboy-kevin/go-james/cmd/james@v1.8.0

# Verify (the go-installed binary reports v1.8.0):
which james && james version
```

`go install` puts the binary in `$(go env GOPATH)/bin`. If that directory is not on `PATH`, add it (zsh):

```sh
echo 'export PATH="$(go env GOPATH)/bin:$PATH"' >> ~/.zshrc
source ~/.zshrc
```

To build from the tag instead:

```sh
git clone --branch v1.8.0 --depth 1 https://github.com/algoboy-kevin/go-james.git
cd go-james
mkdir -p "$HOME/bin"
go build -o "$HOME/bin/james" ./cmd/james
echo 'export PATH="$HOME/bin:$PATH"' >> ~/.zshrc
source ~/.zshrc
which james && james version
```

A source build prints `james (devel)`; only a versioned `go install` or a `-ldflags -X ...stamped=v1.8.0` build prints `v1.8.0`. That is deliberate — the binary never invents a version number.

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

Re-run the same `go install ...@v1.8.0` (or `@latest`) command; there is no self-updater and no daemon. To undo: remove the `export PATH` line you added and delete the binary (`rm "$HOME/bin/james"` or the `go install` target). Workspace `schema_version` is versioned separately from the binary.

## Cold run: from nothing to a bound machine

Every step is a james verb except the one provider command james itself prints. No console, no source reading.

```sh
james init --yes
james new --adapter aws --account <profile> --region us-east-1 \
    --spec t4g.micro --key-pointer '~/.ssh/id_ed25519' --provider-key <ec2-key-pair> \
    --network-group <sg-id> --network-subnet <subnet-id> \
    --storage-gb 10 --volume-type gp3 'web 1'
```

Two things can still be missing at that point, and the verb names them instead of guessing:

```
  missing: image for aws/us-east-1/arm64
  supply:  run 'james catalog set-image --region us-east-1 --arch arm64 --ami <image-id> --how "<command that established it>"'
```

Record the image once per region and architecture, then the same `new` prints the exact launch command, tagged with the card id:

```sh
james catalog set-image --region us-east-1 --arch arm64 --ami <ami-id> \
    --how "aws ec2 describe-images --owners amazon --filters Name=name,Values=<filter>"
james new ... 'web 1'          # now prints `aws ec2 run-instances … --tag-specifications '…james:id=web-1…'`
```

Run that command (james launched nothing), then close the loop and answer whether the account is even allowed to do it:

```sh
james sync                     # reads each card in its own scope; proposes adopting the tagged instance
james adopt <instance-id> --existing web-1     # prints the adoption plan (writes nothing)
james adopt <instance-id> --existing web-1 --plan <plan-id> --yes
james preflight web-1          # per-action permission verdicts, before any billed verb
james check                    # cards, evidence, price provenance, staleness
```

Until an instance is bound the card is `state: draft`, not a stale machine: instance-derived judgements are withheld and the row states what is still missing.

## Command surface

The table below is the shipped surface as of v1.8.0; it follows the shape of david's Commands table. Every verb accepts `-h, --help`; every read verb accepts `--json` (a versioned `{"schema":1,...}` envelope). The invocation notes under the table are part of the contract too.

| Verb | What it does | Flags |
|---|---|---|
| `adapters` | list the adapters, the actions each supports, what it does not implement, and the actions that would need | `--json` |
| `adopt` | create one card from a provider instance, or initialize the scope of a legacy card once | `--account`, `--region`, `--name`, `--existing <card>` |
| `catalog` | the offline catalog: `list`, `show`, `set-price`, `set-image`, `show-image`, `refresh`, `apply` | see below |
| `check` | check cards: duplicate ids, unresolved refs, state gates, evidence, staleness and price provenance | `--json`, `--max-age`, `--strict` |
| `destroy` | plan a real `terminate-instances` destroy, or apply its exact plan | `--plan`, `--yes`, `--reason`, `--region`, `--how`, `--json` |
| `doctor` | report store health and unmanaged Markdown (read-only) | `--json` |
| `export` | write a portable, deterministic tar.gz backup of the local store | `--out`, `--force`, `--dry-run` |
| `import-ops` | create one card per machine from a frozen ops SQLite store | `--dry-run` |
| `init` | create the `~/.james/` skeleton and config without overwriting files | `--store`, `--dry-run`, `--yes` |
| `list` | print one line per machine card, filtered | `--adapter`, `--state`, `--account`, `--region`, `--stale`, `--keep`, `--json` |
| `new` | create a card draft with the next free id, its scope, and the exact launch command when every input resolves | `--adapter`, `--dry-run`, `--account`, `--region`, `--spec`, `--key-pointer`, `--provider-key`, `--network-group`, `--network-subnet`, `--storage-gb`, `--volume-type` |
| `next` | print the next action, why, which files to read and the fixed steps | `--json` |
| `observe` | record one or more observed fields with a required `--how` text | `--adapter`, `--how`, `--json` |
| `plan` | print the billed plan for `start`, `stop` or `destroy` as text or one JSON envelope; one read, no writes | `--account`, `--region`, `--how`, `--json` |
| `preflight` | probe the permissions a card's next billed verb requires, before any plan | `--json` |
| `set` | change one or more declared fields (or a `watch.*` member) in place, after the state gate passes | `--json` |
| `show` | print one card's detail or body; `--why` explains the day cost line by line | `--body`, `--json`, `--section`, `--why`, `--strict-prices` |
| `ssh` | open an explicit ssh session through the system `ssh` binary | `--key`, `--user`, `--port`, `--tty`, `--timeout`, `--print` |
| `status` | dashboard: counts by state, cost, drift, stale cards and next action; `--by-card` one row per card, `--card` one card | `--adapter`, `--card`, `--by-card`, `--json` |
| `sync` | compare cards with cloud APIs and print read-only proposals, one read per card scope | `--adapter`, `--account`, `--region`, `--max-age`, `--json` |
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
| `--strict-prices` | withhold every fixture-backed price as `?` (same as `JAMES_PRICE_STRICT=1`), for scripts and CI |
| `--json` | machine-readable envelope for the viewer and agents |

### Invocation notes

Verified against the shipped binary; exit codes are in ARCHITECTURE A7.

- **One card reference everywhere.** `id`, display name, file name, stem or `machines/<file>.yaml` resolve on every verb since v1.7.0, against the store root and from any working directory; a path that escapes `machines/` is refused.
- `new` requires `--adapter`; a missing or unknown adapter is refused. The provider-side key is `--provider-key` — **declared, never derived** from the local `--key-pointer`, because a guessed key-pair name fails at launch. Without it the verb prints no command and names the `james set` that supplies it.
- `new` prints the exact launch command for the card's adapter, tagged with the card id, only when the image, key, size and scope all resolve; otherwise it refuses and names the missing input plus the verb that supplies it. `--dry-run` writes nothing.
- `set` and `observe` accept more than one assignment in one call, applied atomically: either every field is written or none is. `observed.provider_id` is written by `observe` only.
- `start`, `stop`, `destroy` and `plan` take the card reference the read verbs accept. The account and region come from the card's creation-time `scope`: a flag that contradicts it is refused (`scope_mismatch`), and a card with no scope is refused (`provider_scope_missing`) before any provider call, with no config fallback (D-4). An omitted `--how` on an `aws` card defaults to the `ec2:DescribeInstances` read the plan performs; a non-aws card still refuses a missing `--how`.
- **A card with no bound instance is `state: draft`**, not stale. Instance-derived judgements (staleness, liveness, freshness, services) are withheld and the row says which launch inputs are missing. `list`, `status`, `doctor` and `check` all decide staleness through one predicate, so they cannot disagree.
- `plan <start|stop|destroy> <card> --json` prints one envelope with `plan_id`, `verb`, `card`, `scope`, `adapter`, `account`, `regions`, `instance_id`, `changes`, `cost_delta`, `expires_at`, `requires_approval`, `source` and `summary`. It performs exactly one provider read, names it in `source`, and writes no bytes. `expires_at` is advisory; the apply gate compares the plan id, which is stricter.
- **A price names its own source, per component.** `cost/day` and `show --why` mark a figure that came from the embedded seed fixture (`fixture price`), the provider (`probe`), the overlay (`overlay`) or a declared rate (`manual`). A fixture-backed component of `cost_delta` makes the whole delta `?` and refuses `--yes`: a fixture informs, it never authorises money. `status` totals exclude fixture-priced cards and count them (`excluded: N fixture-priced`). `--strict-prices` withholds them entirely.
- **A provider failure carries the provider's cause**: `<code>: InvalidInstanceID.NotFound — The instance ID 'i-…' does not exist`, with a fix selected from the cause. Text and `--json` render the same sentence, and a deterministic failure never advises a retry.
- `status --by-card --json` returns one row per card carrying `card` (the id), `path`, `adapter`, `account`, `region`, `state`, `per_day`, `stale`, `findings`, `name`, `mismatches`, `next` and `last_observed_at`; every text row names the card by id.
- `show --json`, `status --json` and `status --by-card --json` carry a top-level `derived` member (`liveness`, `freshness`, `service_set`) computed from the same read the text surface prints, `UNKNOWN` when the card declares no `watch:` block.
- `set` writes `watch.paths`, `watch.processes`, `watch.services` and `watch.freshness` for a card that declares what to probe: comma-separated lists, absolute paths only, freshness a positive Go duration. An empty value clears a member. `liveness`, `freshness` and `service_set` are derived and have no writer; `scope.account` and `scope.region` are written once at creation and are immutable.
- `preflight <card>` answers whether the account can perform the next billed verb — per action, with the scope it probed — on a draft card with no plan id. `POLICY.MISSING` exits non-zero, `POLICY.PARTIAL` exits 0 with a warning, and a capability the adapter does not implement is never downgraded to a policy gap.
- `adapters <name>` states what the adapter implements and what it does not (`not implemented: create`), with the actions an unimplemented verb would require.
- `validate` needs at least one path.
- `--store` is accepted only by `init`.
- `check` reports staleness only when a positive `--max-age` is passed, while `status` uses a 24h default.
- `catalog list` and `catalog show` accept `--json`; `show-image`, `set-price`, `set-image` and `apply` are text-only in this build. `catalog show <adapter>/<region>/<arch>` prints the recorded image with its source and date, and `catalog list` reports each spec's image state.
- `catalog refresh --from` takes a local path only: a URL source would need the network, which R19 confines to the runner seam.
- `export` writes an archive file; it never streams to stdout, so there is no `--json` form.
- `adopt` takes one provider id. It names the card from the instance's `Name` tag, refuses an untagged instance rather than inventing a name, and refuses a duplicate before spending a provider call.
- `import-ops` reads the source SQLite store read-only through `sqlite3` behind the runner seam; it copies no credential value and reports dropped values as a count.
- `ssh` and `tunnel` execute through the runner seam on the shipped binary; `--print` remains the dry preview and starts nothing. Both render the address the card observed — a card reference is never used as a hostname, and a card with no address refuses and names `james observe … address=<value>`.
- Every hint a verb prints (`fix:` lines, `supply:` lines, `next` steps) names a `james` invocation that resolves in the command tree; a source test walks each literal so a dead instruction cannot ship.

## Adapters

An adapter is one provider implementation. Every adapter exposes the same contract — `observe` (read-only cloud call), `propose` (differences against the cards), the two-step, plan-gated `start`, `stop` and `destroy`, and `provision` (render the provider command that would create the card, with what it could not resolve and what it assumes). Adding a provider later means implementing that contract, not inventing a new command tree; no provider's vocabulary lives in the CLI layer.

| Adapter | What it does | Flags |
|---|---|---|
| `aws` | Reads EC2 instances: state, address, size, launch time and running/stopped cost inputs; renders `run-instances` for a draft card | `--account <profile>`, `--region <region>` (repeatable) |
| `digitalocean` | Reads Droplets: state, address, size, region and cost inputs; has no printed create command in this build | `--account <context>`, `--region <slug>` (repeatable) |

Credentials are named profiles/contexts only; no key, token or password appears in a flag, note or `--how` text.

### Choosing the AWS profile once

`sync`, `list`, `status`, `check` and `adopt` resolve the AWS profile in this order:

1. `--account <profile>` on the command line — wins over the store config;
2. the `account` of the `aws` entry in `~/.james/config.yaml`;
3. `default` — so an existing store keeps the profile earlier builds used.

**Billed verbs do not use that chain.** `start`, `stop`, `destroy` and `plan` take the account and region from the card's creation-time `scope`, which `new` and `adopt` write once; a scopeless card is refused rather than billed against a global default (D-4). `sync` reads each card in the scope it declares, and a card that declares none is one finding rather than an aborted run. `adopt <provider-id> --existing <card>` initializes the scope of a card created before v1.3.0, once.

`james init` writes `adapters: []`. To stop passing `--account` on every call, replace that line with:

```yaml
adapters:
  - name: aws
    account: <your-aws-profile>
    regions: [<your-region>]
```

Use the profile name you already have in `~/.aws/config`; it is a name, never a key, token or password. `james validate ~/.james/config.yaml` accepts a valid profile name and refuses a credential-shaped value (`secret_value_refused`) or a name that cannot be a `--profile` slot (`profile_name_invalid`). `ssh` and `tunnel` take a host, key pointer and user, not an account, so they are unaffected.
