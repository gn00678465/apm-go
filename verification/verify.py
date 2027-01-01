from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from collections import Counter
from concurrent.futures import ThreadPoolExecutor
from functools import lru_cache
from pathlib import Path
from typing import Any

CONFIG = "verification/config.json"
REPLAY = "verification/replay.json"
TEMPLATE = "verification/proof-contract.md"
CATEGORIES = ("security", "schema", "cross_module", "public_api", "core_ui")
PLACEHOLDER = re.compile(r"<填寫[^>]*>")
REASON = re.compile(r"^Test-Change-Reason:\s*(\S.*?)\s+(?:—|--)\s+(\S.*?)\s*$", re.M)
ANSWER = re.compile(r"^Recurrence-Check:\s*(\S+)\s+(?:—|--)\s+(\S.*?)\s*$", re.M)
ESCAPED = re.compile(r"^Escaped:\s*(\S+)(?:\s+(?:—|--)\s+(\S.*?))?\s*$", re.M)
STATUS = ("fixed", "open", "accepted")
FOUND = ("review", "main_ci", "smoke", "later_work", "user")
TAIL_LINES = 30


class UsageError(Exception):
    pass


def git(*args: str, ok: tuple[int, ...] = (0,)) -> bytes:
    done = subprocess.run(["git", "-c", "core.quotepath=false", *args], stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    if done.returncode not in ok:
        raise UsageError(f"git {' '.join(args)}: {done.stderr.decode('utf-8', 'replace').strip()}")
    return done.stdout


def git_text(*args: str) -> str:
    return git(*args).decode("utf-8", "replace").strip()


def resolve(ref: str) -> str:
    try:
        return git_text("rev-parse", "--verify", "-q", f"{ref}^{{commit}}")
    except UsageError:
        raise UsageError(f"{ref} is not a commit") from None


def default_base() -> str:
    for ref in ("origin/main", "origin/master", "main", "master"):
        try:
            resolve(ref)
            return ref
        except UsageError:
            continue
    raise UsageError("no origin/main or main; pass --base REF")


@lru_cache(maxsize=None)
def glob_regex(pattern: str) -> re.Pattern[str]:
    out, i = [], 0
    while i < len(pattern):
        if pattern.startswith("**/", i):
            out.append("(?:.*/)?")
            i += 3
        elif pattern.startswith("**", i):
            out.append(".*")
            i += 2
        elif pattern[i] == "*":
            out.append("[^/]*")
            i += 1
        elif pattern[i] == "?":
            out.append("[^/]")
            i += 1
        else:
            out.append(re.escape(pattern[i]))
            i += 1
    return re.compile("".join(out) + r"\Z", re.S)


def matches(path: str, patterns: list[str]) -> bool:
    return any(glob_regex(p).match(path) for p in patterns)


def decode(raw: bytes) -> str:
    return raw.decode("utf-8", "replace").replace("\r\n", "\n")


def read_blobs(rev: str, paths: list[str]) -> dict[str, str]:
    if not paths:
        return {}
    request = "".join(f"{rev}:{p}\n" for p in paths).encode("utf-8")
    raw = subprocess.run(["git", "cat-file", "--batch"], input=request, stdout=subprocess.PIPE, check=True).stdout
    out: dict[str, str] = {}
    at = 0
    for path in paths:
        end = raw.index(b"\n", at)
        header = raw[at:end]
        at = end + 1
        if header.endswith(b" missing"):
            continue
        kind, size = header.split()[-2:]
        body = raw[at:at + int(size)]
        at += int(size) + 1
        if kind == b"blob":
            out[path] = decode(body)
    return out


class Change:
    def __init__(self, base: str, commit: str | None) -> None:
        self.base = base
        self.commit = resolve(commit) if commit else None
        head = self.commit or resolve("HEAD")
        self.head = head
        try:
            self.merge_base = git_text("merge-base", resolve(base), head)
        except UsageError:
            raise UsageError(f"{base} and {commit or 'HEAD'} have no common commit") from None
        listing = git("diff", "--no-renames", "--name-status", "-z", self.merge_base, *([self.commit] if self.commit else []))
        fields = [f.decode("utf-8", "surrogateescape") for f in listing.split(b"\0") if f]
        self.status = dict(zip(fields[1::2], fields[0::2]))
        if not self.commit:
            extra = git("ls-files", "--others", "--exclude-standard", "-z").split(b"\0")
            self.status.update({f.decode("utf-8", "surrogateescape"): "A" for f in extra if f})
        broken = [p for p in self.status if "\n" in p]
        if broken:
            raise UsageError(f"a changed file has a line break in its name: {broken[0]!r}")
        paths = sorted(self.status)
        self.old = read_blobs(self.merge_base, [p for p in paths if self.status[p] != "A"])
        self.new = self.read([p for p in paths if self.status[p] != "D"])

    def read(self, paths: list[str]) -> dict[str, str]:
        if self.commit:
            return read_blobs(self.commit, paths)
        return {p: decode(Path(p).read_bytes()) for p in paths if Path(p).is_file()}

    def files(self) -> list[str]:
        if self.commit:
            listing = git("ls-tree", "-r", "-z", "--name-only", self.commit)
        else:
            listing = git("ls-files", "-z", "--cached", "--others", "--exclude-standard")
        names = sorted({f.decode("utf-8", "surrogateescape") for f in listing.split(b"\0") if f})
        return names if self.commit else [n for n in names if Path(n).exists()]


def load_json(text: str, source: str) -> dict[str, Any]:
    try:
        data = json.loads(text)
    except ValueError as exc:
        raise UsageError(f"{source} is not valid JSON: {exc}") from None
    if not isinstance(data, dict):
        raise UsageError(f"{source} must hold one JSON object")
    return data


def validate(cfg: dict[str, Any], source: str) -> None:
    def fail(text: str) -> None:
        raise UsageError(f"{source}: {text}")

    if cfg.get("version") != 1:
        fail("version must be 1")
    unknown = set(cfg.get("risk", {})) ^ set(CATEGORIES)
    if unknown:
        fail(f"risk must hold exactly {', '.join(CATEGORIES)}; check {', '.join(sorted(unknown))}")
    for name, rule in cfg["risk"].items():
        if not rule.get("why"):
            fail(f"risk.{name} needs a why")
        if not rule.get("none") and not rule.get("paths") and not rule.get("removed_lines"):
            fail(f"risk.{name} needs paths or removed_lines, or none: true when the project has no such surface")
    for key in ("protected_tests", "required_proofs", "low_risk"):
        for entry in cfg.get(key, []):
            if not entry.get("why"):
                fail(f"each {key} entry needs a why")
    tamper = cfg.get("tamper", {})
    for key in ("test_files", "functions", "assertions", "skips", "suppressions", "source_files"):
        if not isinstance(tamper.get(key), list):
            fail(f"tamper.{key} must be a list")
    patterns = [p for key in ("functions", "assertions", "skips", "suppressions") for p in tamper[key]]
    patterns += [r["pattern"] for rule in cfg["risk"].values() for r in rule.get("removed_lines", [])]
    patterns += [cfg[k] for k in ("ran_nothing", "ran_something", "did_not_build", "fix_commits") if cfg.get(k)]
    for pattern in patterns:
        try:
            re.compile(pattern)
        except re.error as exc:
            fail(f"{pattern!r} is not a regular expression: {exc}")


def load_rules(change: Change, override: str | None, register: str | None = None) -> tuple[dict[str, Any], dict[str, Any], str]:
    if override:
        text, replay, source = Path(override).read_text(encoding="utf-8"), None, override
    else:
        found = read_blobs(resolve(change.base), [CONFIG, REPLAY])
        source = f"{change.base}:{CONFIG}"
        if CONFIG not in found:
            found = change.read([CONFIG, REPLAY])
            source = f"{CONFIG} of this change ({change.base} has none yet)"
        if CONFIG not in found:
            raise UsageError(f"{change.base} has no {CONFIG}: set up the verification flow first")
        text, replay = found[CONFIG], found.get(REPLAY)
    cfg = load_json(text, source)
    validate(cfg, source)
    if register:
        return cfg, read_register(Path(register).read_text(encoding="utf-8"), register), source
    return cfg, read_register(replay, f"{change.base}:{REPLAY}"), source


def read_register(text: str | None, source: str) -> dict[str, Any]:
    register = load_json(text, source) if text else {}
    classes, cases = register.get("classes", {}), register.get("cases", [])
    if not isinstance(classes, dict) or not isinstance(cases, list):
        raise UsageError(f"{source} needs an object of classes and a list of cases")
    return {"classes": classes, "cases": cases}


def rules_of(register: dict[str, Any]) -> dict[str, dict[str, Any]]:
    return {name: c["rule"] for name, c in register["classes"].items() if c.get("rule")}


def own_register(change: Change) -> dict[str, Any]:
    return read_register(change.read([REPLAY]).get(REPLAY), REPLAY)


def base_register(change: Change) -> dict[str, Any]:
    return read_register(read_blobs(resolve(change.base), [REPLAY]).get(REPLAY), f"{change.base}:{REPLAY}")


def any_regex(patterns: list[str]) -> re.Pattern[str] | None:
    return re.compile("|".join(f"(?:{p})" for p in patterns), re.M) if patterns else None


def count(rx: re.Pattern[str] | None, text: str) -> int:
    return sum(1 for line in text.split("\n") if rx.search(line)) if rx else 0


def split_tests(text: str, functions: re.Pattern[str] | None) -> dict[str, str]:
    blocks: dict[str, list[str]] = {"": []}
    name = ""
    for line in text.split("\n"):
        hit = functions.search(line) if functions else None
        if hit:
            name = next((g for g in hit.groups() if g), line.strip())
            blocks.setdefault(name, [])
        blocks[name].append(line)
    return {k: "\n".join(v).rstrip() for k, v in blocks.items()}


def has_test(text: str, name: str, cfg: dict[str, Any]) -> bool:
    return name in split_tests(text, any_regex(cfg["tamper"]["functions"]))


def check_register(change: Change, cfg: dict[str, Any], register: dict[str, Any]) -> list[str]:
    problems: list[str] = []
    classes, cases = register["classes"], register["cases"]
    files = change.read(sorted({t["path"] for c in cases for t in c.get("tests", [])}))
    seen: Counter[str] = Counter()
    for case in cases:
        name = str(case.get("id") or "a case without an id")
        for key in ("problem", "pull_request", "class"):
            if not case.get(key):
                problems.append(f"{name} needs {key}" + (", or the word unknown" if key == "pull_request" else ""))
        if case.get("found") not in FOUND:
            problems.append(f"{name}: found must be one of {', '.join(FOUND)}")
        if case.get("status") not in STATUS:
            problems.append(f"{name}: status must be one of {', '.join(STATUS)}")
        if case.get("class") and case["class"] not in classes:
            problems.append(f"{name}: there is no class {case['class']}; add it to classes")
        if case.get("status") == "fixed" and not case.get("tests"):
            problems.append(f"{name} is fixed but names no test")
        if case.get("status") == "accepted" and not case.get("note"):
            problems.append(f"{name} is accepted without a note that says who decided it and why")
        for test in case.get("tests", []):
            if not has_test(files.get(test["path"], ""), test["name"], cfg):
                problems.append(f"{name}: {test['path']} has no {test['name']}")
        seen[case.get("class")] += 1
    problems += [f"two cases have the id {i}" for i, n in Counter(c.get("id") for c in cases).items() if n > 1]
    template = change.read([TEMPLATE]).get(TEMPLATE)
    for name, entry in classes.items():
        if not entry.get("mistake"):
            problems.append(f"class {name} needs mistake: what is done wrong, in one sentence")
        rule = entry.get("rule")
        if seen[name] > 1 and not rule:
            problems.append(f"class {name} has {seen[name]} cases; give it a rule, so that the next one is stopped before the merge")
        if rule:
            problems += [f"the rule of class {name} needs {key}" for key in ("paths", "ask", "run") if not rule.get(key)]
            if template is not None and not re.search(rf"^{re.escape(name)}\s*[:：]", template, re.M):
                problems.append(f"class {name} has a rule, but {TEMPLATE} has no line \"{name}:\" in recurring-mistakes")
            try:
                re.compile(rule.get("added_lines", ""))
            except re.error as exc:
                problems.append(f"the rule of class {name}: {exc}")
    return problems


def named_paths(cfg: dict[str, Any], register: dict[str, Any]) -> list[tuple[str, str]]:
    named = [(f"{CONFIG}: protected_tests", e["path"]) for e in cfg.get("protected_tests", []) if not e.get("may_be_empty")]
    for key in ("required_proofs", "low_risk"):
        named += [(f"{CONFIG}: {key}", p) for e in cfg.get(key, []) for p in e.get("paths", [])]
    for name, rule in cfg["risk"].items():
        named += [(f"{CONFIG}: risk.{name}", p) for p in rule.get("paths", [])]
        named += [(f"{CONFIG}: risk.{name}", p) for r in rule.get("removed_lines", []) for p in r["paths"]]
    for name, rule in rules_of(register).items():
        named += [(f"{REPLAY}: the rule of class {name}", p) for p in rule.get("paths", []) + rule.get("always", [])]
    return list(dict.fromkeys(named))


def check_drift(change: Change, register: dict[str, Any]) -> dict[str, list[str]]:
    texts = change.read([CONFIG, TEMPLATE])
    if CONFIG not in texts:
        gone = change.status.get(CONFIG) == "D"
        return {"problems": [f"this change deletes {CONFIG}"] if gone else [], "warnings": []}
    cfg = load_json(texts[CONFIG], CONFIG)
    validate(cfg, CONFIG)
    files = change.files()
    problems = [f"{where} names {p}, and no file matches it; write where the code is now, or remove it"
                for where, p in named_paths(cfg, register) if not any(glob_regex(p).match(f) for f in files)]
    for key in ("test_files", "source_files"):
        if cfg["tamper"][key] and not any(matches(f, cfg["tamper"][key]) for f in files):
            problems.append(f"{CONFIG}: tamper.{key} matches no file")
    block = re.search(r"^```protected-tests[ \t]*\n(.*?)^```", texts.get(TEMPLATE, ""), re.M | re.S)
    if block and not PLACEHOLDER.search(block.group(1)):
        listed = {line.strip() for line in block.group(1).splitlines() if line.strip()}
        wanted = {e["path"] for e in cfg.get("protected_tests", [])}
        problems += [f"{CONFIG}: protected_tests has {p}, but {TEMPLATE} does not list it" for p in sorted(wanted - listed)]
        problems += [f"{TEMPLATE} lists {p}, but protected_tests does not have it" for p in sorted(listed - wanted)]
    sorted_out = [p for rule in cfg["risk"].values() for p in rule.get("paths", [])] + [p for e in cfg.get("low_risk", []) for p in e["paths"]]
    product = [f for f in files if not matches(f, cfg["tamper"]["test_files"])]
    modules: dict[str, bool] = {}
    for pattern in cfg.get("modules", []):
        depth = pattern.count("/") + 1
        for f in product:
            parts = f.split("/")
            name = "/".join(parts[:depth])
            if len(parts) > depth and glob_regex(pattern).match(name):
                modules[name] = modules.get(name, False) or matches(f, sorted_out)
    warnings = [f"{name} is in no risk category; add it to one in {CONFIG}, or to low_risk with a why" for name, known in sorted(modules.items()) if not known]
    return {"problems": problems, "warnings": warnings}


def find_recurring(change: Change, cfg: dict[str, Any], register: dict[str, Any]) -> list[dict[str, Any]]:
    log = git("log", "--format=%B%x00", f"{change.merge_base}..{change.head}").decode("utf-8", "replace")
    answers = dict(ANSWER.findall(log))
    product = [p for p in sorted(change.status) if not matches(p, cfg["tamper"]["test_files"])]
    hits = []
    for name, rule in rules_of(register).items():
        paths = [p for p in product if matches(p, rule["paths"])]
        if rule.get("added_lines"):
            rx = re.compile(rule["added_lines"])
            left: Counter[str] = Counter()
            where: dict[str, str] = {}
            for p in paths:
                for line in change.new.get(p, "").split("\n"):
                    if rx.search(line):
                        left[line.strip()] += 1
                        where.setdefault(line.strip(), p)
                left.subtract(line.strip() for line in change.old.get(p, "").split("\n") if rx.search(line))
            lines = [line for line, n in left.items() if n > 0]
            evidence = f"{where[lines[0]]}: {lines[0]}" if lines else None
        else:
            lines = paths
            evidence = paths[0] if paths else None
        deciding = [p for p in product if matches(p, rule.get("always", []))]
        if deciding and not evidence:
            lines, evidence = deciding, deciding[0]
        if evidence:
            answer = answers.get(name)
            hits.append({"class": name, "mistake": register["classes"][name]["mistake"], "evidence": evidence, "count": len(lines),
                         "ask": rule["ask"], "run": rule["run"], "answer": answer, "test": find_test(change, cfg, answer) if answer else None})
    return hits


def find_test(change: Change, cfg: dict[str, Any], answer: str) -> dict[str, str] | None:
    for name in re.findall(r"\w+", answer)[:1]:
        listing = git("grep", "-l", "-z", "-w", "-F", "-e", name, *([change.commit] if change.commit else ["--untracked"]), ok=(0, 1))
        found = [f.decode("utf-8", "surrogateescape") for f in listing.split(b"\0") if f]
        paths = [f.partition(":")[2] if change.commit else f for f in found]
        for path, text in change.read([p for p in paths if matches(p, cfg["tamper"]["test_files"])]).items():
            if has_test(text, name, cfg):
                return {"path": path, "name": name}
    return None


def changed_cases(before: dict[str, Any], after: dict[str, Any]) -> list[dict[str, Any]]:
    old = {c.get("id"): c for c in before["cases"]}
    return [c for c in after["cases"] if old.get(c.get("id")) != c]


def new_cases(change: Change) -> list[dict[str, Any]]:
    if REPLAY not in read_blobs(resolve(change.base), [REPLAY]):
        print(f"{change.base} has no {REPLAY} yet; run `verify.py replay` once for the whole register")
        return []
    return changed_cases(base_register(change), own_register(change))


def check_escape(change: Change, cfg: dict[str, Any], before: dict[str, Any], after: dict[str, Any]) -> str | None:
    if not cfg.get("fix_commits") or changed_cases(before, after):
        return None
    log = git("log", "--no-merges", "--format=%B%x00", f"{change.merge_base}..{change.head}").decode("utf-8", "replace")
    messages = [m.strip() for m in log.split("\0")]
    fixes = [m.split("\n")[0] for m in messages if re.search(cfg["fix_commits"], m.split("\n")[0])]
    if not fixes:
        return None
    known = {c.get("id") for c in after["cases"]}
    for name, why in ESCAPED.findall(log):
        if name in known or (name == "none" and why):
            return None
    return f"this change fixes something ({fixes[-1]})"


def check_tamper(change: Change, cfg: dict[str, Any], register: dict[str, Any], own: dict[str, Any]) -> dict[str, Any]:
    rules = cfg["tamper"]
    functions, asserts, skips, mutes = (any_regex(rules[k]) for k in ("functions", "assertions", "skips", "suppressions"))
    flags: list[dict[str, str]] = []
    notes: list[str] = []

    def flag(kind: str, path: str, detail: str) -> None:
        if not any(f["kind"] == kind and f["path"] == path and f["detail"] == detail for f in flags):
            flags.append({"kind": kind, "path": path, "detail": detail})

    tests = [p for p in sorted(change.status) if matches(p, rules["test_files"])]
    before = {p: split_tests(change.old.get(p, ""), functions) for p in tests}
    after = {p: split_tests(change.new.get(p, ""), functions) for p in tests}
    arrived: dict[str, int] = {}
    for p in tests:
        for name, body in after[p].items():
            if name and name not in before[p]:
                arrived[name] = max(arrived.get(name, 0), count(asserts, body))
                if count(skips, body):
                    notes.append(f"new test with a skip: {p} {name}")

    for p in tests:
        for name, body in before[p].items():
            had = count(asserts, body)
            now = after[p].get(name)
            label = name or "top of the file"
            if now is None:
                if had and arrived.get(name, -1) < had:
                    flag("removed_test", p, f"{label} is gone with {had} assertion(s)")
                continue
            has = count(asserts, now)
            if has < had:
                flag("removed_assertion", p, f"{label}: {had} assertion(s), now {has}")
            if count(skips, now) > count(skips, body):
                flag("added_skip", p, label)

    for p in sorted(change.status):
        if matches(p, rules["source_files"]) and change.status[p] not in ("A", "D"):
            if count(mutes, change.new.get(p, "")) > count(mutes, change.old.get(p, "")):
                flag("added_suppression", p, "a check is switched off")
        if change.status[p] != "A":
            for entry in cfg.get("protected_tests", []):
                if matches(p, [entry["path"]]):
                    flag("protected_test", p, entry["why"])

    kept = {c.get("id") for c in own["cases"]}
    for case in register["cases"]:
        if case.get("id") not in kept:
            flag("forgotten_case", REPLAY, f"{case.get('id')}: {case.get('problem')}")
        for test in case.get("tests", []):
            p, name = test["path"], test["name"]
            if p in before and name in before[p] and before[p][name] != after[p].get(name):
                flag("protected_test", p, f"{name} guards {case['id']}: {case['problem']}")
    for name, rule in rules_of(register).items():
        now_rule = own["classes"].get(name, {}).get("rule") or {}
        if any(now_rule.get(key) != rule.get(key) for key in ("paths", "added_lines", "always", "run")):
            flag("changed_rule", REPLAY, f"the rule of class {name}")
    return {"flags": flags, "notes": notes}


def read_reasons(change: Change) -> dict[str, str]:
    log = git("log", "--format=%B%x00", f"{change.merge_base}..{change.head}").decode("utf-8", "replace")
    return {path.strip("`"): reason for path, reason in REASON.findall(log)}


def assess_risk(change: Change, cfg: dict[str, Any]) -> list[dict[str, str]]:
    product = [p for p in sorted(change.status) if not matches(p, cfg["tamper"]["test_files"])]
    hits = []
    for name in CATEGORIES:
        rule = cfg["risk"][name]
        found = next((p for p in product if matches(p, rule.get("paths", []))), None)
        if found:
            hits.append({"category": name, "evidence": found})
            continue
        for lines in rule.get("removed_lines", []):
            rx = re.compile(lines["pattern"])
            gone: Counter[tuple[str, str]] = Counter()
            for p in product:
                if matches(p, lines["paths"]):
                    folder = p.rpartition("/")[0]
                    gone.update((folder, line.strip()) for line in change.old.get(p, "").split("\n") if rx.search(line))
                    gone.subtract((folder, line.strip()) for line in change.new.get(p, "").split("\n") if rx.search(line))
            left = [key for key, n in gone.items() if n > 0]
            if left:
                hits.append({"category": name, "evidence": f"{left[0][0]}: {left[0][1]}"})
                break
    return hits


def contract_section(text: str) -> str | None:
    out: list[str] = []
    inside = fenced = False
    for line in text.replace("\r\n", "\n").split("\n"):
        if re.match(r"\s*(```|~~~)", line):
            fenced = not fenced
        elif not fenced and re.match(r"#{1,6}\s", line):
            if inside:
                break
            if re.match(r"#{1,6}\s+Proof Contract\s*$", line):
                inside = True
                continue
        if inside:
            out.append(line)
    return "\n".join(out).strip() if inside else None


def read_contract(path: str, cfg: dict[str, Any], register: dict[str, Any], sha256: str | None) -> dict[str, Any]:
    try:
        section = contract_section(Path(path).read_text(encoding="utf-8-sig"))
    except OSError as exc:
        raise UsageError(f"cannot read the contract: {exc}") from None
    if section is None:
        return {"sha256": None, "problems": ["there is no Proof Contract section"], "commands": [], "risk": None}
    digest = hashlib.sha256(section.encode("utf-8")).hexdigest()
    blocks = {k: [x.strip() for x in v.split("\n") if x.strip() and not x.strip().startswith("#")]
              for k, v in re.findall(r"^```([\w-]+)[ \t]*\n(.*?)^```", section, re.M | re.S)}
    prose = re.sub(r"^```.*?^```[ \t]*$", "", section, flags=re.M | re.S)
    problems = []
    if PLACEHOLDER.search(section):
        problems.append(f"still to fill in: {PLACEHOLDER.search(section).group(0)}")
    if len(re.sub(r"[\s*\-:：]", "", prose)) < 20:
        problems.append("the inputs, outputs and errors are not described")
    if not blocks.get("proof-commands"):
        problems.append("proof-commands lists no command")
    risk = (blocks.get("risk") or [None])[0]
    if risk not in ("low", "high") or len(blocks["risk"]) != 1:
        problems.append("risk must be low or high")
        risk = None
    listed = set(blocks.get("protected-tests", []))
    dropped = [e["path"] for e in cfg.get("protected_tests", []) if e["path"] not in listed]
    if dropped:
        problems.append(f"protected-tests lacks {', '.join(dropped)}")
    answered = dict(re.findall(r"^([^\s:：]+)\s*[:：]\s*(\S.*)$", "\n".join(blocks.get("recurring-mistakes", [])), re.M))
    problems += [f"recurring-mistakes lacks a line \"{name}: <answer>\" ({rule['ask']})" for name, rule in rules_of(register).items() if name not in answered]
    if sha256 and sha256 != digest:
        problems.append("the contract changed after work started")
    extra = [p for p in sorted(listed) if p not in {e["path"] for e in cfg.get("protected_tests", [])}]
    return {"sha256": digest, "problems": problems, "commands": blocks.get("proof-commands", []), "risk": risk,
            "extra_protected": extra}


def shell() -> str:
    found = shutil.which("sh")
    if not found and os.name == "nt":
        root = Path(git_text("--exec-path")).parents[2]
        found = next((str(p) for p in (root / "bin/sh.exe", root / "usr/bin/sh.exe") if p.is_file()), None)
    if not found:
        raise UsageError("sh is not on PATH")
    return found


def stop(proc: subprocess.Popen[bytes]) -> None:
    if os.name == "nt":
        subprocess.run(["taskkill", "/F", "/T", "/PID", str(proc.pid)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    else:
        try:
            os.killpg(proc.pid, signal.SIGKILL)
        except ProcessLookupError:
            pass
    proc.wait()


def run_command(name: str, command: str, log: Path, cfg: dict[str, Any], folder: Path | None = None) -> dict[str, Any]:
    limit = cfg.get("timeout_sec", 1800)
    started = time.monotonic()
    error = None
    with log.open("wb") as out:
        proc = subprocess.Popen([shell(), "-c", command], stdout=out, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL, cwd=folder,
                                start_new_session=os.name != "nt")
        try:
            code = proc.wait(timeout=limit)
            if code:
                error = f"exit {code}"
        except subprocess.TimeoutExpired:
            stop(proc)
            error = f"no result after {limit} seconds"
        except BaseException:
            stop(proc)
            raise
    text = decode(log.read_bytes())
    nothing, something = cfg.get("ran_nothing"), cfg.get("ran_something")
    if not error and nothing and re.search(nothing, text, re.M) and not (something and re.search(something, text, re.M)):
        error = "the command ran no test"
    result = {"name": name, "run": command, "pass": error is None, "seconds": round(time.monotonic() - started, 1), "log": log.name}
    if error:
        result["error"] = error
        result["output"] = text.rstrip().split("\n")[-TAIL_LINES:]
    return result


def run_all(items: list[dict[str, str]], logs: Path, prefix: str, cfg: dict[str, Any]) -> dict[str, Any]:
    steps = []
    for i, item in enumerate(items, 1):
        step = run_command(item["name"], item["run"], logs / f"{prefix}-{i}.log", cfg)
        steps.append(step)
        print(f"{'ok   ' if step['pass'] else 'FAIL '} {step['name']} ({step['seconds']}s)" + (f": {step['error']}" if "error" in step else ""), flush=True)
        for line in step.get("output", []):
            print(f"      {line}")
    return {"pass": all(s["pass"] for s in steps), "seconds": round(sum(s["seconds"] for s in steps), 1), "steps": steps}


def new_proof_file(folder: Path) -> Path:
    number = 1 + max([int(p.stem[6:]) for p in folder.glob("proof-*.json") if p.stem[6:].isdigit()], default=0)
    while True:
        target = folder / f"proof-{number:04d}.json"
        try:
            target.open("x").close()
            return target
        except FileExistsError:
            number += 1


def earlier_flag(folder: Path) -> str | None:
    for path in sorted(folder.glob("proof-*.json")):
        try:
            proof = json.loads(path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return f"{path.name} cannot be read"
        if proof["tamper_check"]["flags"] or proof["contract"]["problems"]:
            return f"{path.name} was flagged"
    return None


def classify(change: Change, args: argparse.Namespace, contract: dict[str, Any] | None = None,
             raised: str | None = None) -> tuple[dict[str, Any], dict[str, Any]]:
    cfg, register, source = load_rules(change, args.config, args.register)
    own, before = own_register(change), base_register(change)
    if contract:
        cfg = {**cfg, "protected_tests": cfg.get("protected_tests", [])
               + [{"path": p, "why": "named in the contract"} for p in contract["extra_protected"]]}
    tamper = check_tamper(change, cfg, before, own)
    reasons = read_reasons(change)
    for f in tamper["flags"]:
        f["reason"] = reasons.get(f["path"])
    tamper["missing_reasons"] = sorted({f["path"] for f in tamper["flags"] if not f["reason"]})
    hits = assess_risk(change, cfg)
    why = [f"{h['category']}: {h['evidence']}" for h in hits]
    if contract and contract["risk"] == "high":
        why.append("the contract says high")
    if contract and contract["problems"]:
        why.append("the contract is not complete")
    if tamper["flags"]:
        why.append("an existing test was weakened or a protected test changed")
    if raised:
        why.append(f"flagged earlier: {raised}")
    recurring = find_recurring(change, cfg, register)
    faults = check_register(change, cfg, own)
    escape = check_escape(change, cfg, before, own)
    drift = check_drift(change, own)
    tier = "high" if why else "low"
    probe = list(why) + [f"{h['class']} is not covered by a test: {h['answer']}" for h in recurring if h["answer"] and not h["test"]] + (["asked for with --probe"] if args.probe else [])
    result = {
        "base": change.base, "merge_base": change.merge_base, "commit": change.head, "rules": source,
        "tamper_check": tamper, "risk": {"tier": tier, "categories": [h["category"] for h in hits], "reasons": why},
        "probe": {"required": bool(probe), "reasons": probe},
        "recurring": recurring, "register": {"problems": faults, "unregistered_fix": escape}, "drift": drift,
        "rule_files": [p for p in sorted(change.status) if p.startswith("verification/")],
        "pass": not tamper["missing_reasons"] and all(h["answer"] for h in recurring) and not faults and not escape
        and not drift["problems"],
    }
    return result, cfg


def report(result: dict[str, Any]) -> None:
    print(f"rules: {result['rules']}")
    print(f"risk_tier: {result['risk']['tier']}")
    for reason in result["risk"]["reasons"]:
        print(f"risk_reason: {reason}")
    for f in result["tamper_check"]["flags"]:
        print(f"tamper: {f['kind']} {f['path']} ({f['detail']}); reason: {f['reason'] or 'MISSING'}")
    for path in result["tamper_check"]["missing_reasons"]:
        print(f"fix: put the test back in {path}, or commit with the line: Test-Change-Reason: {path} -- <why>")
    for note in result["tamper_check"]["notes"]:
        print(f"note: {note}")
    for h in result["recurring"]:
        answer = f"test {h['test']['name']}" if h["test"] else h["answer"] or "MISSING"
        print(f"recurring: {h['class']} ({h['mistake']}) {h['evidence']}; {h['count']} place(s); answer: {answer}")
        if not h["answer"]:
            print(f"fix: {h['ask']} Commit with the line: Recurrence-Check: {h['class']} -- <name of the test that shows it, or why it cannot happen here>")
    for problem in result["register"]["problems"]:
        print(f"fix: {REPLAY}: {problem}")
    if result["register"]["unregistered_fix"]:
        print(f"fix: {result['register']['unregistered_fix']}. Add the problem to {REPLAY}, or commit with the line: "
              "Escaped: <id of its case>, or Escaped: none -- <why it never reached the base branch>")
    for problem in result["drift"]["problems"]:
        print(f"fix: {problem}")
    for warning in result["drift"]["warnings"]:
        print(f"warn: {warning}")
    for path in result["rule_files"]:
        print(f"rule_file: {path} (a person decides)")
    print(f"probe: {'required' if result['probe']['required'] else 'not required'}")


def write_json(path: str | None, data: dict[str, Any]) -> None:
    if path:
        partial = Path(f"{path}.part")
        partial.write_text(json.dumps(data, ensure_ascii=False, indent=2) + "\n", encoding="utf-8", newline="\n")
        os.replace(partial, path)


def finish(passed: bool) -> int:
    print(f"result: {'PASS' if passed else 'FAIL'}")
    return 0 if passed else 1


def cmd_contract(args: argparse.Namespace) -> int:
    change = Change(args.base, None)
    cfg, register, _ = load_rules(change, args.config, args.register)
    contract = read_contract(args.contract, cfg, register, args.contract_sha256)
    for problem in contract["problems"]:
        print(f"contract: {problem}")
    write_json(args.json, contract)
    return finish(not contract["problems"])


def cmd_classify(args: argparse.Namespace) -> int:
    change = Change(args.base, args.commit)
    result, cfg = classify(change, args)
    if args.since:
        since = resolve(args.since)
        changed = git("diff", "--no-renames", "--name-only", "-z", since, change.head).decode("utf-8", "replace").split("\0")
        tests = [p for p in changed if p and matches(p, cfg["tamper"]["test_files"])]
        then = read_register(read_blobs(since, [REPLAY]).get(REPLAY), REPLAY)
        cases = [c["id"] for c in changed_cases(then, own_register(change)) if c.get("id")]
        result["since"] = {"commit": since, "test_files": tests, "cases": cases}
        if not tests:
            result["pass"] = False
            print(f"fix: no test changed since {since[:9]}; add the test that reproduces the problem")
        if not cases:
            result["pass"] = False
            print(f"fix: {REPLAY} has no new case since {since[:9]}; add the problem with its class, found: review")
    report(result)
    write_json(args.json, result)
    return finish(result["pass"])


def test_command(cfg: dict[str, Any], test: dict[str, str]) -> str:
    if not cfg.get("run_test"):
        raise UsageError(f"{CONFIG} needs run_test, the command that runs one test, with {{name}}, {{dir}} and {{path}}")
    return cfg["run_test"].replace("{name}", test["name"]).replace("{dir}", test["path"].rpartition("/")[0] or ".").replace("{path}", test["path"])


def replay_case(case: dict[str, Any], cfg: dict[str, Any], fixed: str, broken: str, folder: Path) -> dict[str, Any]:
    fixed, broken = (resolve(case[key]) if case.get(key) else other for key, other in (("fixed_commit", fixed), ("broken_commit", broken)))
    tree = folder / "tree"
    logs = folder / "logs"
    logs.mkdir(parents=True)
    out: dict[str, Any] = {"id": case["id"], "class": case["class"], "fixed_commit": fixed, "broken_commit": broken, "tests": [], "pass": True}
    git("worktree", "add", "--detach", "--quiet", str(tree), fixed)
    try:
        def run(stage: str) -> list[dict[str, Any]]:
            return [run_command(t["name"], test_command(cfg, t), logs / f"{stage}-{i}.log", cfg, tree) for i, t in enumerate(case["tests"])]

        after = run("fixed")
        changed = git("-C", str(tree), "diff", "--no-renames", "--name-only", "-z", broken, fixed).decode("utf-8", "surrogateescape").split("\0")

        def put_back(paths: list[str]) -> None:
            for path in paths:
                done = subprocess.run(["git", "-C", str(tree), "checkout", "--quiet", broken, "--", path], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
                if done.returncode:
                    (tree / path).unlink(missing_ok=True)

        def no_test_ran(result: dict[str, Any]) -> bool:
            text = decode((logs / result["log"]).read_bytes())
            return result["error"] == "the command ran no test" or bool(cfg.get("did_not_build") and re.search(cfg["did_not_build"], text, re.M))

        put_back([p for p in changed if p and not matches(p, cfg["tamper"]["test_files"])])
        before = run("broken")
        others = [p for p in changed if matches(p, cfg["tamper"]["source_files"]) and matches(p, cfg["tamper"]["test_files"])
                  and p not in {t["path"] for t in case["tests"]}]
        if others and any(no_test_ran(b) for b in before):
            put_back(others)
            before = run("broken-alone")
        for test, good, bad in zip(case["tests"], after, before):
            problem = None
            if not good["pass"]:
                problem = f"fails with the fix too: {good['error']}"
            elif bad["pass"]:
                problem = "passes without the fix, so it does not catch the problem"
            elif no_test_ran(bad):
                problem = "cannot run without the fix; write it against what existed before"
            out["tests"].append({**test, "fixed": good["pass"], "broken": bad["pass"], "problem": problem})
            out["pass"] = out["pass"] and problem is None
    finally:
        subprocess.run(["git", "worktree", "remove", "--force", str(tree)], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    return out


def merged_fixes(change: Change) -> dict[str, str]:
    found: dict[str, str] = {}
    for sha in git_text("log", "--first-parent", "--reverse", "--format=%H", resolve(change.base), "--", REPLAY).split():
        for case in read_register(read_blobs(sha, [REPLAY]).get(REPLAY), f"{sha[:9]}:{REPLAY}")["cases"]:
            if case.get("status") == "fixed" and case.get("id"):
                found.setdefault(case["id"], sha)
    return found


def replay_all(cases: list[dict[str, Any]], cfg: dict[str, Any], change: Change, jobs: int) -> dict[str, Any]:
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as tmp, ThreadPoolExecutor(jobs) as pool:
        merged = merged_fixes(change)
        commits = [(merged[c["id"]], f"{merged[c['id']]}^1") if c["id"] in merged else (change.head, change.merge_base) for c in cases]
        made = [pool.submit(replay_case, c, cfg, resolve(good), resolve(bad), Path(tmp) / str(i)) for i, (c, (good, bad)) in enumerate(zip(cases, commits))]
        results = []
        for job in made:
            results.append(job.result())
            for test in results[-1]["tests"]:
                print(f"{'FAIL ' if test['problem'] else 'ok   '} replay {results[-1]['id']} {test['name']}: "
                      f"{test['problem'] or 'passes with the fix, fails without it'}", flush=True)
    return {"pass": all(r["pass"] for r in results), "cases": results}


def cmd_replay(args: argparse.Namespace) -> int:
    change = Change(args.base, args.commit)
    cfg, _, _ = load_rules(change, args.config, args.register)
    register = own_register(change)
    cases = new_cases(change) if args.new else register["cases"]
    if args.case:
        cases = [c for c in cases if c.get("id") in args.case]
        if len(cases) != len(set(args.case)):
            raise UsageError(f"{REPLAY} lacks one of {', '.join(args.case)}")
    faults = check_register(change, cfg, register)
    for fault in faults:
        print(f"fix: {REPLAY}: {fault}")
    if faults:
        return finish(False)
    result = replay_all([c for c in cases if c["status"] == "fixed"], cfg, change, args.jobs)
    write_json(args.json, result)
    return finish(result["pass"])


def cmd_register(args: argparse.Namespace) -> int:
    change = Change(args.base, args.commit)
    cfg, _, _ = load_rules(change, args.config, args.register)
    register = own_register(change)
    faults = check_register(change, cfg, register)
    for name, entry in register["classes"].items():
        mine = [c for c in register["cases"] if c.get("class") == name]
        states = ", ".join(f"{n} {s}" for s, n in Counter(c.get("status") for c in mine).items())
        print(f"class: {name}: {len(mine)} case(s) ({states}); {'has a rule' if entry.get('rule') else 'no rule yet'}")
    for case in register["cases"]:
        if case.get("status") == "open":
            print(f"open: {case['id']}: {case.get('problem')}")
    if args.incident:
        mine = [c for c in register["cases"] if c.get("incident") == args.incident]
        if not mine:
            faults.append(f"no case has incident {args.incident}")
        faults += [f"{c['id']} is still open" for c in mine if c.get("status") == "open"]
    for fault in faults:
        print(f"fix: {REPLAY}: {fault}")
    write_json(args.json, {"problems": faults, **register})
    return finish(not faults)


def tree_state() -> tuple[str, bytes]:
    return resolve("HEAD"), git("status", "--porcelain", "-z")


def cmd_prove(args: argparse.Namespace) -> int:
    started = tree_state()
    change = Change(args.base, None)
    branch = git_text("rev-parse", "--abbrev-ref", "HEAD").replace("/", "-")
    rules, register, _ = load_rules(change, args.config, args.register)
    folder = Path(args.out or f"{rules.get('evidence_dir', '.verify-evidence/proof')}/{branch}")
    folder.mkdir(parents=True, exist_ok=True)
    contract = read_contract(args.contract, rules, register, args.contract_sha256)
    result, cfg = classify(change, args, contract, earlier_flag(folder))

    target = new_proof_file(folder)
    logs = target.with_name(target.stem.replace("proof", "logs"))
    logs.mkdir(exist_ok=True)
    proof: dict[str, Any] = {
        "commit": started[0], "dirty": bool(started[1]), "base": change.base, "merge_base": change.merge_base,
        "finished_at": None, "contract": {"sha256": contract["sha256"], "problems": contract["problems"]},
        "static_check": None, "contract_e2e": None, "ui_evidence": None,
        "tamper_check": result["tamper_check"], "risk": result["risk"], "probe": result["probe"],
        "recurring": result["recurring"], "register": result["register"], "drift": result["drift"], "replay": None, "pass": False,
    }
    write_json(str(target), proof)

    static = run_all(cfg.get("static_checks", []), logs, "static", cfg)
    needed = [e["run"] for e in cfg.get("required_proofs", []) if any(matches(p, e["paths"]) for p in change.status)]
    for h in result["recurring"]:
        needed += [h["run"]] + ([test_command(cfg, h["test"])] if h["test"] else [])
    commands = dict.fromkeys(needed + contract["commands"])
    e2e = run_all([{"name": c, "run": c} for c in commands], logs, "proof", cfg)
    new = [c for c in new_cases(change) if c.get("status") == "fixed" and c.get("tests")]
    replay = {"pass": True, "cases": []}
    if new and not result["register"]["problems"]:
        if started[1]:
            replay["pass"] = False
            print(f"the new cases in {REPLAY} are replayed from a commit; commit the change and run this again")
        else:
            replay = replay_all(new, cfg, change, 1)
    for problem in contract["problems"]:
        print(f"contract: {problem}")
    moved = tree_state() != started
    if moved:
        print("the working tree changed while the checks ran; run them again")
    proof.update({
        "finished_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "static_check": static, "contract_e2e": e2e, "replay": replay,
        "pass": static["pass"] and e2e["pass"] and replay["pass"] and result["pass"] and not contract["problems"] and not moved,
    })
    write_json(str(target), proof)
    report(result)
    print(f"proof: {target.as_posix()}" + ("; commit the change and run this again for a proof of the commit" if proof["dirty"] else ""))
    write_json(args.json, proof)
    return finish(proof["pass"])


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="verify.py", description="Check a change by commands that pass or fail. Exit 0: pass, 1: fail, 2: wrong use or setup.")
    subs = parser.add_subparsers(dest="command", required=True)

    def add(name: str, run: Any, text: str) -> argparse.ArgumentParser:
        sub = subs.add_parser(name, help=text, description=text)
        sub.add_argument("--base", help="the branch this change goes to (default: origin/main)")
        sub.add_argument("--config", help="use this settings file instead of the one on the base")
        sub.add_argument("--register", help="use the class rules of this file instead of those on the base")
        sub.add_argument("--json", metavar="FILE", help="also write the result to FILE")
        sub.add_argument("--probe", action="store_true", help="ask for the cross-model check whatever the risk")
        sub.set_defaults(run=run)
        return sub

    def add_contract(sub: argparse.ArgumentParser) -> None:
        sub.add_argument("--contract", required=True, metavar="FILE", help="a file with a Proof Contract section")
        sub.add_argument("--contract-sha256", metavar="HEX", help="the section must still have this hash")

    add_contract(add("contract", cmd_contract, "Check that the contract is complete, before work starts."))
    sub = add("classify", cmd_classify, "Judge the risk and look for weakened tests. Runs no test.")
    sub.add_argument("--commit", help="check this commit (default: the working tree)")
    sub.add_argument("--since", metavar="COMMIT", help="also require a changed test and a new case in the register since COMMIT")
    sub = add("prove", cmd_prove, "Run every check on the working tree and write a proof.")
    add_contract(sub)
    sub.add_argument("--out", metavar="DIR", help="where the proofs of this change are kept")
    sub = add("replay", cmd_replay, "Show that the tests of the registered problems pass with each fix and fail without it.")
    sub.add_argument("--commit", help="read the register of this commit (default: the working tree)")
    sub.add_argument("--new", action="store_true", help="only the cases this change adds or edits")
    sub.add_argument("--case", action="append", metavar="ID", help="only this case; can be given more than once")
    sub.add_argument("--jobs", type=int, default=1, metavar="N", help="replay N cases at the same time")
    sub = add("register", cmd_register, "Check the register of problems and list its classes and open cases. Runs no test.")
    sub.add_argument("--commit", help="read the register of this commit (default: the working tree)")
    sub.add_argument("--incident", type=int, metavar="N", help="also require a finished case for issue N")
    args = parser.parse_args(argv)
    try:
        for name in ("contract", "config", "json", "out"):
            if getattr(args, name, None):
                setattr(args, name, str(Path(getattr(args, name)).resolve()))
        os.chdir(git_text("rev-parse", "--show-toplevel"))
        args.base = args.base or default_base()
        return args.run(args)
    except UsageError as exc:
        print(f"verify: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    for stream in (sys.stdout, sys.stderr):
        stream.reconfigure(encoding="utf-8", errors="backslashreplace", newline="\n")
    sys.exit(main())
