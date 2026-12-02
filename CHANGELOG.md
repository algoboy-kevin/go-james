# Changelog

All notable changes to `go-james`. Versions follow semantic versioning; the
version a binary reports comes from the build (`-ldflags -X` or the module
version), never from a constant in the source.

## Unreleased — configurable AWS profile (JMS-68)

**Contract change.** `sync`, `start`, `stop`, `destroy` and `adopt` no longer
require `--account`: the profile is resolved once per command from `--account`,
else the `account` of the `aws` entry in `~/.james/config.yaml`, else `default`.
The resolved name is what `internal/awscli` writes into the `--profile` slot, so
a store that configures `kevin` reads and bills `kevin` without a flag. A name
that is not shaped like an AWS profile is refused as `profile_name_invalid`
before any argv exists; `profile_not_supported` is no longer emitted (every
valid profile is accepted) but keeps its stable string. `james validate` refuses
a credential-shaped `adapters[].account` as `secret_value_refused`. R25, R27 and
R28 statements/criteria and their evidence were amended to match the shipped
argv; `ssh` and `tunnel` take host/key/user and are unchanged.

**Version.** This amends a shipped contract (the billed argv and a refusal
reason), so a patch bump (1.1.1) would be wrong. 1.2.0 is the likely release; the
owner rules the version. No tag, release notes or owner acceptance exist yet.

## v1.1.0 — first cut

`1.1.0` is the **first release**: it contains the whole 1.0.0 fleet-ledger scope
and the 1.1.0 cutover-readiness scope, because 1.0.0 was never tagged.

**Honest limit.** No live AWS, SSH or URL call has been made against this build.
Every provider path is proven with injected fake runners, and the real-binary
checks ran against a fake `aws` on `PATH`. The live smoke (start → stop →
destroy on a throwaway instance) is scheduled, not done.

### Machines and the ledger (1.0.0 scope)

- File-backed store: cards as YAML + Markdown under `~/.james/`, written
  atomically, never clobbered.
- `init`, `new`, `set`, `show`, `list`, `validate`, `check`, `doctor`, `status`,
  `next`, `observe`, `sync`, `adapters`, `version`.
- Declared vs observed vs derived fields with the ownership rule enforced: only
  `set` writes declared fields, only `observe` writes observed fields with a
  `--how`, and derived values have no writer at all.
- One process seam: every external program is argv built by a pure package and
  executed by `internal/runner` behind a program allowlist. Exactly one
  `os/exec` importer, no network, no database dependency.
- Versioned `{"schema":1,…}` JSON envelope for read verbs, with a contract that
  is checked against the source.

### Cutover readiness (1.1.0 scope)

- **`sync` reads real AWS through the CLI** (`--profile`, repeatable
  `--region`), and `start` / `stop` / `destroy` bill through the same shared argv
  builder — a plan id hashes the region set, so a hand-rolled argv would bill a
  different region than the plan named.
- **Front door.** `destroy`, `ssh` and `tunnel` are registered on the root
  command. A verb that exists only in the library is not shipped: registering it
  and updating the root-verb and envelope tests is part of the same change.
- **Plan-gated billing.** Every billed action prints a plan, applies only with
  `--yes --plan <id>`, and a refused call writes nothing — proven by comparing
  the card bytes, not by inference across units.
- **Key pointers.** `key_pointer` accepts a store-relative path or `~/…`,
  refuses absolute paths, traversal and key contents, and expands `~` only when
  the value becomes an ssh argv (`exec` runs no shell). Every accepted shape
  reaches ssh as `-i`; the accepted set and the used set are the same set.
- **`adopt`** turns an instance `sync` discovered into one card, named from the
  instance's `Name` tag — an untagged instance is refused rather than given an
  opaque id, and a duplicate is refused before the provider is called.
- **`export`** writes a deterministic, portable tar.gz of the store: sorted
  entries, zeroed timestamps and ownership, pinned compression, symlinks and
  traversal refused, partial output removed on failure.
- **`import-ops`** reads a frozen ops SQLite store read-only through `sqlite3`
  behind the runner seam (no DB dependency), creates one card per machine, and
  copies no credential value — asserted on whole-file bytes, with drops counted
  rather than printed.
- **Computed liveness.** `liveness`, `freshness` and `service_set` are derived on
  read from observed facts or a declared `watch` block, reported `UNKNOWN` with a
  stable code when a probe is denied, and refused as typed values.
- **Offline catalog.** `new --spec` fills a draft without a provider call, and
  the catalog verbs (`list`, `show`, `set-price`, `refresh`, `apply`) are on the
  root; `refresh --from` is path-only in this release.
- **Traceability.** Every requirement's acceptance criterion cites the test line
  that proves it, and `david check` resolves each citation against the source.

### Known limits at this cut

- No live provider call yet (see above).
- `status --json` reports derived *findings* but not the derived rows; read them
  from `status`/`show` text until that lands.
- A declarable `watch` block is written by hand in YAML — `set` does not accept
  its fields yet.
- `catalog refresh` cannot fetch a URL; it merges a local file only.
- `key_pointer` is shape-checked by `validate`, not credential-shape-checked.
