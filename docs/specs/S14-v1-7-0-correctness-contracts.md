---
id: S14
title: "v1.7.0 correctness contracts"
summary: "Three small contracts: declared disk in every view, card references resolved against the store, and a rendered price carrying its source."
state: implemented
requirements: ["R48", "R49", "R50"]
needs: []
paths: ["internal/cmd", "internal/status", "internal/catalog"]
blocked: false
body: "One document for the three v1.7.0 correctness fixes (folded from the v1.6.1 patch by owner ruling 2026-12-09): each is a few lines of contract and they share one rule - a view may not contradict the store."
---

## Contract

1. **Disk.** `list --json` adds `storage_gb` (integer) and `volume_type` (string) from `declared`, both omitted when undeclared. `specs` remains the stored observation string; nothing derives it. `show` keeps `storage: <n> GB <type>` / `storage: unknown` and already agrees.
2. **References.** Every write verb resolves a card reference through the resolver the read verbs use. The resolved absolute path must sit inside the store's `machines/` directory; anything else is refused before a write. A miss names the reference as typed and the store root searched.
3. **Prices.** Every cost component carries its own source, from the enum `fixture | probe | overlay | manual`
   - the same words `james catalog list` prints for a seeded versus overlay row. Rendering:
   - a `fixture` component is named individually: `cost/day: 0.29 (storage: fixture price - run james
     catalog price-probe gp3 --region us-east-1)`. A card whose every component is fixture marks the total
     instead (`cost/day: 0.29 (fixture price - run ...)`) and still names one command.
   - `--json` `price_source` is an **object keyed by component**
     (`{"instance":"overlay","storage":"fixture"}`), never a scalar - a scalar cannot describe a mixed card
     and reads as all-or-nothing.
   - **A fixture never authorises money.** `cost_delta` - the figure a plan renders before `--yes` - is `?`
     when any of its components is fixture-backed, and `--yes` is refused on such a plan with a fix naming
     `catalog price-probe`. `cost_delta` is the only number that gates an approval, so it is the only one
     that must fail closed.
   - **Fleet totals carry the taint.** `status` sums only non-fixture cards and prints `excluded: N
     fixture-priced`; a total that silently includes a fixture estimate is a wrong budget.
   - **Strict mode.** `--strict-prices` (and `JAMES_PRICE_STRICT=1`) withholds every fixture-backed figure
     as `?`, raises one `check` finding per affected card, and changes no exit code otherwise. It exists
     for scripts and CI; the default stays informative because a draft must still be costed.
   - A cost whose components are all `probe`, `overlay` or `manual` renders with no marker and no extra
     text beyond the `price_source` object, byte-identical to v1.6.0.
4. **No behaviour drift otherwise.** Read verbs, exit codes and the envelope shape are unchanged; the only new keys are the three named above.

## Open decisions

- **Does `specs` deserve the marker instead?** Ruling: no - it is a stored observation and must stay quotable; declared facts travel as fields. Revisit only if a consumer needs one human string.
- **Refuse a fixture price instead of marking it?** Ruling: mark. A fresh store must still render something, and refusing would break every draft in a seeded region.
- **`check` error or warning?** Ruling: warning in the default mode, a finding (not a refusal) under `--strict-prices` too - a data-quality signal, not a broken card.
- **Is the enum closed?** Ruling: closed at four values. A fifth source must be added to the enum and to `catalog list` together; the test in R50.7 fails otherwise.
- **Does the fixture taint reach `--json` consumers of `status`?** Yes: the totals object carries `excluded_fixture: N` beside the sum, so a dashboard cannot silently show the wrong budget.
