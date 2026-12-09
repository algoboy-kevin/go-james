---
id: "F29"
title: "Every hint and summary resolves"
layer: "cli"
state: shipped
needs: []
optional_needs: []
specs: ["S21"]
requirements: ["R60","R61"]
paths: ["internal/cmd","internal/status/provenance.go"]
blocked: false
body: "v1.8.0: no output names a verb that does not exist, and no summary contradicts the findings it printed."
---

## Outcome

Hints are rendered from the command registry, so a `run 'james …'` line always resolves; `check`'s summary counts the findings it printed, so text and `--json` cannot disagree.
