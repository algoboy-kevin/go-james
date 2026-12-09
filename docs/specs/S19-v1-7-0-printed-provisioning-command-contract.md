---
id: S19
title: "v1.7.0 printed provisioning command contract"
summary: "A draft card yields the exact provider command that would create a matching instance, with the card id in its tags."
state: approved
requirements: ["R56"]
needs: ["S11"]
paths: ["internal/cmd/new.go", "internal/adapter"]
blocked: false
body: "The contract for the printed launch command: what is resolved, what is refused, and how the instance comes back to the card."
---

## Contract

1. **Shape.** For AWS: one `aws ec2 run-instances` invocation with `--image-id` (resolved for the region and arch), `--instance-type` (from `size`), `--key-name` (from `key_pointer`), `--tag-specifications` carrying `james:id=<card id>`, and `--block-device-mappings` with the declared `storage_gb`/`volume_type` when the card declares a disk.
2. **Resolution.** Image: the adapter's `DescribeImages` cache (offline catalog first; a live resolve only when the catalog has none, and never a billed call). Missing input refuses: no `size`, no `key_pointer`, no image for the region, or a disk without a volume type.
3. **No provider write.** The verb performs zero mutating calls; a fake runner asserts the call log holds only reads (or nothing when the catalog answers).
4. **Round trip.** The tags are what closes the loop: `sync` matches an instance whose `james:id` tag equals a draft card's id and proposes `adopt` into that card, not a new card.
5. **Purity of output.** The command is printed to stdout as one block with `--` continued lines, copy-pasteable as-is; `--json` carries it as `{"command": ["aws","ec2","run-instances",...]}`.

## Open decisions

- **Is printing enough, or does it need `james adopt --existing`?** Ruling: printing plus tag matching is enough for 1.7; the create verb stays #117/JMS-52.
- **Which key pair if several exist?** Ruling: `key_pointer` is the only source; never guess from the account's key list.
- **Subnet and security group?** Ruling: 1.7 prints only what the card declares. An undeclared subnet/SG is omitted so the provider default applies, and the spec says so rather than inventing a choice.
