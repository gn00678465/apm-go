from __future__ import annotations

import argparse
import json
import os
import subprocess
import sys
import tempfile
import time
from typing import Any

PREFIX = "[Incident]"
POLL_SECONDS = 60


def run(*args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, encoding="utf-8", errors="replace")


def must(*args: str) -> str:
    done = run(*args)
    if done.returncode:
        raise SystemExit(f"{' '.join(args[:4])}: {done.stderr.strip() or done.stdout.strip()}")
    return done.stdout.strip()


def api(path: str) -> Any:
    return json.loads(must("gh", "api", path))


def say(text: str) -> None:
    print(text, flush=True)
    summary = os.environ.get("GITHUB_STEP_SUMMARY")
    if summary:
        with open(summary, "a", encoding="utf-8") as out:
            out.write(text + "\n\n")


def finished(repo: str, run_id: str, after: int, limit: float) -> dict[str, Any]:
    deadline = time.monotonic() + limit
    while True:
        state = api(f"repos/{repo}/actions/runs/{run_id}")
        if state["status"] == "completed" and state["run_attempt"] > after:
            return state
        if time.monotonic() >= deadline:
            raise SystemExit(f"run {run_id} did not finish within {round(limit / 60)} minutes: {state['html_url']}")
        time.sleep(POLL_SECONDS)


def watch(repo: str, run_id: str, limit: float) -> int:
    first = api(f"repos/{repo}/actions/runs/{run_id}")
    jobs = api(f"repos/{repo}/actions/runs/{run_id}/jobs?per_page=100")["jobs"]
    failed = ", ".join(j["name"] for j in jobs if j["conclusion"] not in ("success", "skipped")) or "unknown job"
    must("gh", "run", "rerun", run_id, "--failed", "--repo", repo)
    second = finished(repo, run_id, first["run_attempt"], limit)
    if second["conclusion"] == "success":
        say(f"Flaky: {failed} failed on {first['head_sha'][:9]} and passed on the second attempt. Nothing is reverted. {first['html_url']}")
        return 0
    return anomaly(repo, first["head_sha"], f"{failed} failed twice", first["html_url"], first["path"])


def previous_was_good(repo: str, parent: str, workflow: str) -> bool:
    name = workflow.partition("@")[0].rpartition("/")[2]
    runs = api(f"repos/{repo}/actions/workflows/{name}/runs?head_sha={parent}&event=push&per_page=1")["workflow_runs"]
    return bool(runs) and runs[0]["conclusion"] == "success"


def merged_pull(repo: str, sha: str) -> int | None:
    pulls = api(f"repos/{repo}/commits/{sha}/pulls")
    return next((p["number"] for p in pulls if p.get("merge_commit_sha") == sha), None)


def verify(*args: str) -> subprocess.CompletedProcess[str]:
    return run(sys.executable, os.path.join(os.path.dirname(os.path.abspath(__file__)), "verify.py"), *args)


def reasons_for_tests(base: str, title: str) -> str:
    with tempfile.TemporaryDirectory() as folder:
        out = os.path.join(folder, "result.json")
        verify("classify", "--base", base, "--commit", "HEAD", "--json", out)
        if not os.path.exists(out):
            return ""
        with open(out, encoding="utf-8") as result:
            paths = json.load(result)["tamper_check"]["missing_reasons"]
    return "".join(f"\nTest-Change-Reason: {path} -- {title}" for path in paths)


def push_revert(branch: str, sha: str, title: str, issue: str) -> str | None:
    base = must("git", "rev-parse", "HEAD")
    parents = must("git", "rev-list", "--parents", "-n", "1", sha).split()[1:]
    must("git", "switch", "-C", branch)
    done = run("git", "revert", "--no-edit", *(["-m", "1"] if len(parents) > 1 else []), sha)
    if done.returncode:
        run("git", "revert", "--abort")
        return "the revert has conflicts with later changes"
    must("git", "commit", "--amend", "-q", "-m", f"{title}\n\nThis reverts commit {sha}.\n\nEscaped: none -- it is recorded as {issue}{reasons_for_tests(base, title)}")
    pushed = run("git", "push", "origin", branch)
    return None if pushed.returncode == 0 else f"the branch could not be pushed: {pushed.stderr.strip()[-300:]}"


def anomaly(repo: str, sha: str, reason: str, url: str, workflow: str) -> int:
    pull = merged_pull(repo, sha)
    source = f"#{pull}" if pull else sha[:9]
    title = f"{PREFIX} {source} broke main"
    known = json.loads(must("gh", "issue", "list", "--repo", repo, "--state", "all", "--limit", "200", "--json", "title,url"))
    seen = next((i["url"] for i in known if i["title"] == title), None)
    if seen:
        say(f"{source} is already recorded: {seen}")
        return 1

    found = "a run of the real program" if workflow.endswith("post-merge.yml") else "CI on main"
    fields = {"Caused by": source, "How it was found": found, "First bad version": "not released yet, unless a tag holds this commit",
              "What went wrong": f"{reason}. Run: {url}", "Kind of mistake": "_No response_"}
    issue = must("gh", "issue", "create", "--repo", repo, "--title", title, "--body", "\n\n".join(f"### {k}\n\n{v}" for k, v in fields.items()))

    parent = must("git", "rev-parse", f"{sha}^1")
    step = None
    if not previous_was_good(repo, parent, workflow):
        step = f"No revert was prepared: {parent[:9]}, the commit before it, has no passing run, so the cause may be older."
    else:
        branch = f"revert/{f'pr-{pull}' if pull else sha[:9]}"
        revert_title = f"revert: {source}"
        problem = None if run("git", "ls-remote", "--exit-code", "--heads", "origin", branch).returncode == 0 else push_revert(branch, sha, revert_title, issue)
        if problem:
            step = f"No revert was prepared: {problem}."
        else:
            body = f"{source} made main fail: {reason}. Run: {url}\n\nThis puts back the state before {source}. A person decides whether to merge it. " \
                   f"A version that is already released keeps the change until a new version is released.\n\nRecord: {issue}. It stays open after this merge, " \
                   "until the mistake has a test and a class in `verification/replay.json`."
            made = run("gh", "pr", "create", "--repo", repo, "--head", branch, "--base", os.environ.get("BASE_BRANCH", "main"), "--title", revert_title, "--body", body)
            link = f"https://github.com/{repo}/compare/{os.environ.get('BASE_BRANCH', 'main')}...{branch}?expand=1"
            step = f"Revert pull request: {made.stdout.strip()}" if made.returncode == 0 else \
                f"The revert is on the branch `{branch}`. Open its pull request here: {link}"
    must("gh", "issue", "comment", issue, "--body", step)
    say(f"{source} broke main: {reason}. {step} Record: {issue}")
    return 1


def incident_closed(repo: str, event: dict[str, Any]) -> int:
    issue = event["issue"]
    if not issue["title"].startswith(PREFIX) or issue.get("state_reason") == "not_planned":
        return 0
    done = verify("register", "--base", "HEAD", "--commit", "HEAD", "--incident", str(issue["number"]))
    if done.returncode == 0:
        return 0
    missing = [line.removeprefix("fix: ") for line in done.stdout.splitlines() if line.startswith("fix: ")] or [done.stderr.strip()]
    must("gh", "issue", "reopen", str(issue["number"]), "--repo", repo, "--comment",
         "This problem can come back: " + "; ".join(missing) + ".\n\nMerge a change that adds a case to `verification/replay.json` with "
         f"`\"incident\": {issue['number']}`, a class, and a test that fails without the fix. Then close this issue. Close it as not planned when it is no incident.")
    say(f"Issue #{issue['number']} is open again: {'; '.join(missing)}")
    return 0


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="What happens after a merge. It never merges.")
    parser.add_argument("--repo", default=os.environ.get("GITHUB_REPOSITORY"), required="GITHUB_REPOSITORY" not in os.environ)
    subs = parser.add_subparsers(dest="command", required=True)
    sub = subs.add_parser("watch", help="Run the failed jobs of a run on main once more; handle a second failure as an anomaly.")
    sub.add_argument("--run-id", required=True)
    sub.add_argument("--limit-minutes", type=float, default=300)
    sub = subs.add_parser("anomaly", help="Record an incident and prepare the revert of a merge.")
    sub.add_argument("--sha", required=True)
    sub.add_argument("--reason", required=True)
    sub.add_argument("--url", required=True)
    sub.add_argument("--workflow", required=True, help="the workflow file whose run must have passed on the commit before")
    subs.add_parser("incident-closed", help="Open a closed incident again while the register has no finished case for it.")
    args = parser.parse_args(argv)
    if args.command == "watch":
        return watch(args.repo, args.run_id, args.limit_minutes * 60)
    if args.command == "anomaly":
        return anomaly(args.repo, args.sha, args.reason, args.url, args.workflow)
    with open(os.environ["GITHUB_EVENT_PATH"], encoding="utf-8") as event:
        return incident_closed(args.repo, json.load(event))


if __name__ == "__main__":
    sys.exit(main())
