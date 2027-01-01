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
import time
from collections import Counter
from functools import lru_cache
from pathlib import Path
from typing import Any

CONFIG = "verification/config.json"
REPLAY = "verification/replay.json"
CATEGORIES = ("security", "schema", "cross_module", "public_api", "core_ui")
PLACEHOLDER = re.compile(r"<填寫[^>]*>")
REASON = re.compile(r"^Test-Change-Reason:\s*(\S.*?)\s+(?:—|--)\s+(\S.*?)\s*$", re.M)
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
    for key in ("protected_tests", "required_proofs"):
        for entry in cfg.get(key, []):
            if not entry.get("why"):
                fail(f"each {key} entry needs a why")
    tamper = cfg.get("tamper", {})
    for key in ("test_files", "functions", "assertions", "skips", "suppressions", "source_files"):
        if not isinstance(tamper.get(key), list):
            fail(f"tamper.{key} must be a list")
    patterns = [p for key in ("functions", "assertions", "skips", "suppressions") for p in tamper[key]]
    patterns += [r["pattern"] for rule in cfg["risk"].values() for r in rule.get("removed_lines", [])]
    patterns += [cfg[k] for k in ("ran_nothing", "ran_something") if cfg.get(k)]
    for pattern in patterns:
        try:
            re.compile(pattern)
        except re.error as exc:
            fail(f"{pattern!r} is not a regular expression: {exc}")


def load_rules(change: Change, override: str | None) -> tuple[dict[str, Any], list[dict[str, Any]], str]:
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
    cases = load_json(replay, REPLAY).get("cases", []) if replay else []
    return cfg, cases, source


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


def check_tamper(change: Change, cfg: dict[str, Any], cases: list[dict[str, Any]]) -> dict[str, Any]:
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

    for case in cases:
        for test in case.get("tests", []):
            p, name = test["path"], test["name"]
            if p in before and name in before[p] and before[p][name] != after[p].get(name):
                flag("protected_test", p, f"{name} guards {case['id']}: {case['problem']}")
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


def read_contract(path: str, cfg: dict[str, Any], sha256: str | None) -> dict[str, Any]:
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


def run_command(name: str, command: str, log: Path, cfg: dict[str, Any]) -> dict[str, Any]:
    limit = cfg.get("timeout_sec", 1800)
    started = time.monotonic()
    error = None
    with log.open("wb") as out:
        proc = subprocess.Popen([shell(), "-c", command], stdout=out, stderr=subprocess.STDOUT, stdin=subprocess.DEVNULL,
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
    cfg, cases, source = load_rules(change, args.config)
    if contract:
        cfg = {**cfg, "protected_tests": cfg.get("protected_tests", [])
               + [{"path": p, "why": "named in the contract"} for p in contract["extra_protected"]]}
    tamper = check_tamper(change, cfg, cases)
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
    tier = "high" if why else "low"
    probe = list(why) + (["asked for with --probe"] if args.probe else [])
    result = {
        "base": change.base, "merge_base": change.merge_base, "commit": change.head, "rules": source,
        "tamper_check": tamper, "risk": {"tier": tier, "categories": [h["category"] for h in hits], "reasons": why},
        "probe": {"required": bool(probe), "reasons": probe},
        "rule_files": [p for p in sorted(change.status) if p.startswith("verification/")],
        "pass": not tamper["missing_reasons"],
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
    cfg, _, _ = load_rules(change, args.config)
    contract = read_contract(args.contract, cfg, args.contract_sha256)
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
        result["since"] = {"commit": since, "test_files": tests}
        if not tests:
            result["pass"] = False
            print(f"fix: no test changed since {since[:9]}; add the test that reproduces the problem")
    report(result)
    write_json(args.json, result)
    return finish(result["pass"])


def tree_state() -> tuple[str, bytes]:
    return resolve("HEAD"), git("status", "--porcelain", "-z")


def cmd_prove(args: argparse.Namespace) -> int:
    started = tree_state()
    change = Change(args.base, None)
    branch = git_text("rev-parse", "--abbrev-ref", "HEAD").replace("/", "-")
    rules, _, _ = load_rules(change, args.config)
    folder = Path(args.out or f"{rules.get('evidence_dir', '.verify-evidence/proof')}/{branch}")
    folder.mkdir(parents=True, exist_ok=True)
    contract = read_contract(args.contract, rules, args.contract_sha256)
    result, cfg = classify(change, args, contract, earlier_flag(folder))

    target = new_proof_file(folder)
    logs = target.with_name(target.stem.replace("proof", "logs"))
    logs.mkdir(exist_ok=True)
    proof: dict[str, Any] = {
        "commit": started[0], "dirty": bool(started[1]), "base": change.base, "merge_base": change.merge_base,
        "finished_at": None, "contract": {"sha256": contract["sha256"], "problems": contract["problems"]},
        "static_check": None, "contract_e2e": None, "ui_evidence": None,
        "tamper_check": result["tamper_check"], "risk": result["risk"], "probe": result["probe"], "pass": False,
    }
    write_json(str(target), proof)

    static = run_all(cfg.get("static_checks", []), logs, "static", cfg)
    needed = [e["run"] for e in cfg.get("required_proofs", []) if any(matches(p, e["paths"]) for p in change.status)]
    commands = dict.fromkeys(needed + contract["commands"])
    e2e = run_all([{"name": c, "run": c} for c in commands], logs, "proof", cfg)
    for problem in contract["problems"]:
        print(f"contract: {problem}")
    moved = tree_state() != started
    if moved:
        print("the working tree changed while the checks ran; run them again")
    proof.update({
        "finished_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), "static_check": static, "contract_e2e": e2e,
        "pass": static["pass"] and e2e["pass"] and result["pass"] and not contract["problems"] and not moved,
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
    sub.add_argument("--since", metavar="COMMIT", help="also require a changed test since COMMIT")
    sub = add("prove", cmd_prove, "Run every check on the working tree and write a proof.")
    add_contract(sub)
    sub.add_argument("--out", metavar="DIR", help="where the proofs of this change are kept")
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
