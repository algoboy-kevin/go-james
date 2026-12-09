---
id: "F21"
title: "Card references ignore the working directory"
layer: "cli"
state: shipped
needs: []
optional_needs: []
specs: ["S14"]
requirements: ["R49"]
paths: ["internal/cmd/set.go", "internal/cmd/observe.go", "internal/store"]
blocked: false
body: "v1.7.0: `set`/`observe` resolved a card path against `$PWD`, so they only worked inside `~/.james`."
---

## Outcome

A card reference means the same thing everywhere: resolved against the store root, refused when it escapes it, and named in the error when it matches nothing.
