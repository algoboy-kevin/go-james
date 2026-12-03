#!/usr/bin/env python3
"""Acceptance gates for a david-backed repository. Stdlib only.

Version: 1 (2026-12-03). Mirror this file into a repo's scripts/david_gate.py
when CI needs it; CI runners do not have the Hermes skill directory.

pre-dispatch: prove the target phase has registered requirements and that the
candidate cards cite them before any subagent is spawned.

pre-merge: prove every criterion in the target phase is passed before a wave
PR is merged. Green code gates are not acceptance gates.
"""

import argparse
import json
import os
import re
import subprocess
import sys

PASS = "PASS"
FAIL = "FAIL"


def run(cmd, cwd, stdin=None):
    p = subprocess.run(cmd, cwd=cwd, input=stdin, text=True, capture_output=True)
    return p.returncode, (p.stdout or ""), (p.stderr or "")


def david_json(args, cwd):
    code, out, err = run(["david"] + args + ["--json"], cwd)
    if code != 0:
        raise RuntimeError(f"david {' '.join(args)} failed: {(err or out).strip()[:400]}")
    return json.loads(out)


def refs_from_body(body):
    refs = set()
    for m in re.finditer(r"\b([RF])(\d+)(?:\s*-\s*(\d+))?\b", body or ""):
        kind, start, end = m.group(1), int(m.group(2)), m.group(3)
        for n in range(start, (int(end) if end else start) + 1):
            refs.add(f"{kind}{n}")
    return refs


def load_cards(board, cards_file):
    if cards_file:
        raw = open(cards_file).read() if cards_file != "-" else sys.stdin.read()
        data = json.loads(raw)
    elif board:
        code, out, err = run(
            ["hermes", "kanban", "--board", board, "list", "--json"], os.getcwd()
        )
        if code != 0:
            raise RuntimeError(f"kanban list failed: {(err or out).strip()[:400]}")
        data = json.loads(out)
    else:
        return None
    cards = data.get("cards", data) if isinstance(data, dict) else data
    return [c for c in cards if isinstance(c, dict) and c.get("id")]


def item_map(items):
    return {x["ref"]: x for x in items}


def base_gates(repo, strict, findings):
    code, out, err = run(["david", "validate"], repo)
    m = re.search(r"(\d+)\s+problems", out)
    problems = int(m.group(1)) if m else (0 if code == 0 else -1)
    if code != 0 or problems != 0:
        findings.append(f"david validate: {problems} problems; {(err or out).strip()[:300]}")
    else:
        print(f"  david validate: {out.strip()}")

    args = ["david", "check"] + (["--strict"] if strict else [])
    code, out, err = run(args, repo)
    m = re.search(r"(\d+)\s+errors", out)
    errors = int(m.group(1)) if m else (0 if code == 0 else -1)
    if code != 0 or errors != 0:
        findings.append(f"david check: {errors} errors; {(err or out).strip()[:600]}")
    else:
        print(f"  david check: {out.strip().splitlines()[-1]}")


def phase_requirements(repo, phase, findings):
    try:
        items = david_json(["list", "--phase", phase], repo)["items"]
    except (RuntimeError, ValueError, KeyError) as exc:
        findings.append(f"cannot read david items for phase {phase}: {exc}")
        return [], {}
    reqs = [x for x in items if x.get("kind") == "requirement"]
    if not reqs:
        findings.append(
            f"phase {phase} has no registered requirements — register the spec in david "
            "before dispatching or merging"
        )
    return reqs, item_map(david_json(["list"], repo)["items"])


def pre_dispatch(args):
    findings = []
    print(f"pre-dispatch: phase {args.phase}")
    reqs, known = phase_requirements(args.repo, args.phase, findings)
    print(f"  phase requirements: {len(reqs)}")
    base_gates(args.repo, args.strict, findings)

    cards = load_cards(args.board, args.cards)
    if cards is None:
        print("  no board supplied — card citation check skipped")
    else:
        if args.task:
            wanted = set(args.task)
            cards = [c for c in cards if c.get("id") in wanted]
            missing = wanted - {c["id"] for c in cards}
            if missing:
                findings.append(f"cards not found on board: {sorted(missing)}")
        else:
            cards = [
                c
                for c in cards
                if c.get("status") in ("ready", "todo", "running")
            ]
        payload = {"schema": 1, "cards": []}
        for c in cards:
            refs = refs_from_body(c.get("body"))
            if not refs:
                findings.append(
                    f"{c.get('id')} ({c.get('title','')[:60]}): no product: F#/R# citation"
                )
            for ref in sorted(refs):
                if ref not in known:
                    findings.append(f"{c.get('id')}: cites unknown david item {ref}")
                elif ref.startswith("R") and known[ref].get("links", {}).get("criteria_total", 0) == 0:
                    findings.append(f"{c.get('id')}: cites {ref} which has no criteria")
            payload["cards"].append(
                {"id": c["id"], "status": c.get("status", "todo"), "body": c.get("body", "")}
            )
        code, out, err = run(["david", "sync", "--cards", "-", "--json"], args.repo, json.dumps(payload))
        if code != 0:
            findings.append(f"david sync --cards failed: {(err or out).strip()[:400]}")
        else:
            sync = json.loads(out)
            rec = sync.get("reconcile", {})
            unknown = rec.get("cards_cite_unknown_items", 0)
            if unknown:
                findings.append(f"david sync: {unknown} card(s) cite unknown items")
            citing = sync.get("citing_items", 0)
            if citing != len(cards):
                findings.append(
                    f"david sync: only {citing} of {len(cards)} candidate cards cite a david item"
                )
            print(f"  david sync: {citing}/{len(cards)} cards cite a registered item")
    return findings


def pre_merge(args):
    findings = []
    print(f"pre-merge: phase {args.phase}")
    reqs, _ = phase_requirements(args.repo, args.phase, findings)
    base_gates(args.repo, args.strict, findings)
    failed = 0
    for r in reqs:
        links = r.get("links", {})
        total = links.get("criteria_total", 0)
        passed = links.get("criteria_passed", 0)
        if passed < total:
            failed += total - passed
            findings.append(f"{r['ref']}: {passed}/{total} criteria passed")
    _, next_out, _ = run(["david", "next"], args.repo)
    print(f"  david next: {next_out.strip().splitlines()[0] if next_out.strip() else '-'}")
    print(f"  criteria not passed: {failed}")
    if failed:
        findings.append(
            f"phase {args.phase} has {failed} criterion/criteria not passed — "
            "fix and record with david pass before merging"
        )
    return findings


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    sub = ap.add_subparsers(dest="command", required=True)
    for name in ("pre-dispatch", "pre-merge"):
        p = sub.add_parser(name)
        p.add_argument("--repo", default=".", help="david-backed repository")
        p.add_argument("--phase", required=True, help="target release phase, e.g. 1.3.0")
        p.add_argument("--strict", action="store_true", help="treat david warnings as errors")
        if name == "pre-dispatch":
            p.add_argument("--board", help="kanban board slug to read candidate cards from")
            p.add_argument("--cards", help="cards JSON file, or - for stdin")
            p.add_argument("--task", action="append", default=[], help="only check these card ids")
    args = ap.parse_args()
    try:
        findings = pre_dispatch(args) if args.command == "pre-dispatch" else pre_merge(args)
    except Exception as exc:  # noqa: BLE001 - gate must always produce a verdict
        findings = [f"gate error: {exc}"]
    if findings:
        print(f"\n{FAIL}: {len(findings)} finding(s)")
        for f in findings:
            print(f"  - {f}")
        return 1
    print(f"\n{PASS}: {args.command} gate for phase {args.phase}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
