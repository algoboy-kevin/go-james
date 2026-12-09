---
id: S22
title: "v1.8.0 provider and catalog facts contract"
summary: "Provider causes survive refusals, catalog views agree on provenance, images are discoverable, and sync reads each card's own scope."
state: implemented
requirements: ["R64","R65","R66","R67"]
needs: ["S14"]
paths: ["internal/adapter","internal/cmd/catalog.go","internal/cmd/sync.go"]
blocked: false
body: "The contract for facts that cross a boundary: what a refusal carries, what a catalog view may say about a price or image, and which scope a read uses."
---


## Contract

1. **A refusal carries the provider's sentence.** The typed refusal gains `ProviderCode` and
   `ProviderMessage`, populated from the provider's own error (`InvalidInstanceID.NotFound` and its message
   from `aws`), and renders as `<code>: <provider code> — <provider message>`. The `fix:` is selected from the
   cause: `NotFound` names the repair (`james sync` / `james adopt --existing`), a permission denial names the
   missing action, and only a genuinely transient failure may say retry.

2. **Text and JSON render one sentence.** Both paths format the same `Refusal` value; the text path appends
   it to the `james:` line and the JSON path puts it in `error.message`. A test asserts equality of the
   sentence, not merely the code.

3. **A price names its region's source.** `catalog list` reads the same per-region entry `catalog show`
   reads and prints that entry's `source`. The overlay file's header (`user overlay`) describes the file, not
   a price, and is never printed as a price's provenance.

4. **An image is addressed by its key.** The image table's key is `<adapter>/<region>/<arch>`; `catalog show`
   accepts that key exactly as `set-image` writes it, and prints id, source and date. `catalog list` reports
   each spec's image state for its region and arch, naming the recording verb when absent.

5. **A read uses the card's scope.** `sync` builds an adapter per card from `card.Scope` (account and region);
   the `--region` flag applies only to a card that declares none, and such a card produces one finding naming
   it. A run never aborts because one card cannot say where it lives.
