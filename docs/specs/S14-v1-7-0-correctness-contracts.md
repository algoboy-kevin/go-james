---
id: S14
title: "v1.7.0 correctness contracts"
summary: "Three small contracts: declared disk in every view, card references resolved against the store, and a rendered price carrying its source."
state: approved
requirements: ["R48", "R49", "R50"]
needs: []
paths: ["internal/cmd", "internal/status", "internal/catalog"]
blocked: false
body: "One document for the three v1.7.0 correctness fixes (folded from the v1.6.1 patch by owner ruling 2026-12-09): each is a few lines of contract and they share one rule - a view may not contradict the store."
---

## Contract

1. **Disk.** `list --json` adds `storage_gb` (integer) and `volume_type` (string) from `declared`, both omitted when undeclared. `specs` remains the stored observation string; nothing derives it. `show` keeps `storage: <n> GB <type>` / `storage: unknown` and already agrees.
2. **References.** Every write verb resolves a card reference through the resolver the read verbs use. The resolved absolute path must sit inside the store's `machines/` directory; anything else is refused before a write. A miss names the reference as typed and the store root searched.
3. **Prices.** A rendered cost carries the union of its inputs' `source` values. If any is `synthetic-seed-fixture`, text renders `cost/day: 0.29 (fixture price)` and `--json` adds `"price_source": "fixture"`. Otherwise the field is `"user"` (set-price) or `"provider"` (API read) and the text is unchanged. `check` emits one warning per card that prices from a fixture, naming the input.
4. **No behaviour drift otherwise.** Read verbs, exit codes and the envelope shape are unchanged; the only new keys are the three named above.

## Open decisions

- **Does `specs` deserve the marker instead?** Ruling: no - it is a stored observation and must stay quotable; declared facts travel as fields. Revisit only if a consumer needs one human string.
- **Refuse a fixture price instead of marking it?** Ruling: mark. A fresh store must still render something, and refusing would break every draft in a seeded region.
- **`check` error or warning?** Ruling: warning - a data-quality signal, not a broken card.
