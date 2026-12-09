---
id: S20
title: "v1.8.0 provision rendering contract"
summary: "One adapter method renders a provider-shaped provision command from an adapter-neutral card, returning the command, the missing inputs and the assumptions."
state: implemented
requirements: ["R58","R59"]
needs: ["S19"]
paths: ["internal/adapter","internal/cmd/new.go","internal/model","internal/schema/machine.schema.json"]
blocked: false
body: "The contract for provision rendering: the method, its input, its three results, and what the CLI layer may and may not know about a provider."
---


## Contract

1. **One method.** Every adapter implements

   ```go
   Provision(card model.Card, in ProvisionInput) (Provision, error)
   ```

   `ProvisionInput` is the resolution the CLI layer already performed, because an adapter may not read a file
   (`A8`: no file I/O in `internal/adapter`):

   ```go
   type ProvisionInput struct {
       Op    string // the operation the command performs; "create" today
       Image string // resolved image id/slug for card scope and arch; "" when none is recorded
       Arch  string // architecture the image was resolved for
   }
   ```

   `Provision` is a value, so a provider can add fields it needs without a new method:

   ```go
   type Provision struct {
       Operation string        // what running the command does; never empty
       Command   string        // one shell line in the provider's own vocabulary; "" iff Missing is non-empty
       Missing   []MissingInput
       Notes     []string      // assumptions the operator must see before running it
   }

   type MissingInput struct {
       Field string // the card field that would satisfy it: provider_key, network_group, image, storage_gb
       Fix   string // an exact james invocation that supplies it, resolved from the command registry
   }
   ```

2. **Where a provider literal may live.** Only under `internal/adapter`. The CLI layer constructs no flag of
   any provider for a provision command: it resolves the image, picks the operation, calls the adapter and
   prints. The acceptance grep in R58.3 fails the build if a literal reappears in `internal/cmd`.

3. **Adapter-neutral inputs.** `provider_key`, `network_group` and `network_subnet` are declared card fields.
   The mapping is the adapter's business:

   | field | aws | digitalocean |
   |---|---|---|
   | `provider_key` | `--key-name <name>` (EC2 key pair) | `ssh_keys: [<fingerprint>]` |
   | `network_group` | `--security-group-ids` | `firewalls` id |
   | `network_subnet` | `--subnet-id` | `vpc_uuid` |

   A field left empty is a `MissingInput` for the adapter that needs it and a `Note` for the adapter that
   picks a default, never a guess from another local field. `key_pointer` names a local file; it may satisfy
   an adapter that uploads a key (`digitalocean`) and may never be turned into a provider key name.

4. **Missing beats guessing.** If `Command` cannot be produced correctly, the adapter returns the missing
   inputs and an empty `Command`. `james new` refuses, prints each `Missing.Fix`, and exits non-zero. There is
   no degraded command and no stem fallback.

5. **Notes are the standard the block already meets.** An assumption the command makes — root device name,
   default network, implied account — is stated in `Notes` or the command is not printed. The `/dev/xvda`
   note v1.7.0 emits is the model, not the exception.

6. **Byte-identical output.** For a card that declares every input, the rendered block is byte-identical to
   v1.7.0's AWS block (same line breaks, same note). The change is where the string is built, not what it
   looks like.

7. **No provider write.** `Provision` is pure: a fake runner asserting zero mutating calls is part of the
   test, because the method sits next to operations that bill.
