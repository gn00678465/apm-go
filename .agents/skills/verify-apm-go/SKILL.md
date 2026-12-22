---
name: verify-apm-go
description: Drive the real apm-go binary (CLI and its interactive prompts) in a throwaway sandbox and capture evidence — stdout, stderr, exit code, resulting file tree. Use to prove a change to a command works the way a user would see it, to reproduce a reported behaviour, or to check a command before and after a fix. Also holds `verify.sh check`, the one command for the repository checks (build, shuffled suite, vet, gofmt, staticcheck, govulncheck, tools/realexec.sh); REVIEW.md "G1" says when a PR runs it on this machine. Not a comparison with the Oracle (that is `tools/parity`, run by hand).
---

# Verify apm-go

apm-go is a short-lived CLI: there is no server to keep alive. You build the binary once, then every drive runs it in its own sandbox. A few commands ask questions on a TTY (`init` and `plugin init`; `marketplace remove` and `marketplace package remove` without `--yes`; `install --mcp` over an existing server); those are driven through tmux.

All commands below go through one helper. Run it from anywhere inside the repo:

```sh
V=.claude/skills/verify-apm-go/scripts/verify.sh
```

This skill answers two questions. "Is the tree sound?" is `$V check` (see Check). "What does the binary do when a user runs it?" is everything from Launch on.

## Check

```sh
$V check            # delegates to tools/check.sh; supports --race, --offline, --base REF, --out DIR
```

Runs on the working tree as it is; nothing has to be committed. Steps, in order: `gofmt -l` over the tracked `.go` files; `go vet ./...`; `staticcheck` with the list in `staticcheck.conf`; `go build ./...`; `go test -count=1 -shuffle=<seed> [-race] ./...` (the seed is printed, rerun with it to replay an order-dependent failure); `tools/realexec.sh`, the output contract of the commands that have no Oracle counterpart; `govulncheck`; and `REVIEW.md` risk-tier / reliability-item triage.

- Every step runs, also after an earlier one failed. A failed step prints `FAIL  <step>` with the end of its log; all logs (including `summary.txt` and `triage.log`) are written to `.verify-evidence/<run>/gates/`. The command exits 1 when a step failed.
- `govulncheck` prints `ok` or `note` and never fails the run. A `note` is a finding the code calls or a scan that could not run (no network); read its log and report it, do not ignore it.
- It runs on the Go version of `go.mod`'s `go` directive and keeps the build work directory and the tests' temporary files under `~/.cache/apm-go-verify/tmp` (removed at the end), not `/tmp`: a small or quota-limited `/tmp` fails the suite at link time.
- Not covered: whether the lines a change touched have a test. Read the diff for that.

## Launch

```sh
$V build            # go build ./cmd/apm-go -> .scratch/verify/bin/apm-go
RUN=$($V new NAME)  # creates .scratch/verify/runs/<timestamp>-NAME/{sandbox,evidence}
```

Ready means `$V doctor` exits 0. `RUN` is an absolute path; shell variables do not survive between tool calls, so keep the printed path and pass it literally.

The sandbox has three directories: `sandbox/work` (the working directory of every drive), `sandbox/home` (`HOME` and `USERPROFILE`; `APM_CONFIG_DIR` is `sandbox/home/.apm`) and `sandbox/tmp` (`TMP` and `TEMP`; `run` and `tty` make it before they start, so the tree of every step lists it). Put fixtures in `sandbox/work` with ordinary file tools before driving.

Teardown is `$V clean RUN` (see Cleanup).

## Doctor

```sh
$V doctor
```

Read-only. It fails when: there is no binary; `--version` is not `apm-go version dev`; a non-test `.go` file, `go.mod` or `go.sum` is newer than the binary; the binary was built from a commit other than `HEAD`; `git` is missing. Every failure line names the fix, which is always `$V build`. It also reports sandboxes left by earlier runs.

Run it before the first drive, and again after any drive that failed for a reason you do not understand. A stale binary is the usual cause of "my fix does not show".

## Drive

Non-interactive (the normal case):

```sh
$V run RUN STEP [--ci] [--cd DIR] [--stdin FILE] -- ARGS...
```

- Runs `apm-go ARGS...` with working directory `sandbox/work` (or `sandbox/work/DIR`).
- `STEP` names the evidence files and must be unique within the run.
- The environment is built from nothing: only `PATH` is inherited. No token, proxy, or CI variable of your shell reaches the binary. `NO_COLOR=1`, `TERM=dumb`, and `GIT_CEILING_DIRECTORIES` (so git inside the sandbox does not discover the apm-go repository that surrounds it) are set. `USERPROFILE`, `TMP` and `TEMP` point into the sandbox, because on Windows Go takes the home directory from `USERPROFILE` and its temporary directory from `TMP` or `TEMP`, and without them `global`, `deps -g` and every command that makes a temporary directory (the clone of a subdirectory package among them) fail.
- `--ci` adds `CI=1`. Without it the binary sees no CI variable. `install` behaves differently under CI (frozen by default), so choose deliberately.
- stdin is `/dev/null` unless `--stdin FILE` is given; no prompt can block a drive.
- Prints the exit code, stdout, and stderr. A non-zero exit code of apm-go is a result, not a helper failure: the helper itself exits 0.

Interactive (the prompts of `init`, `plugin init`, `marketplace remove`, `marketplace package remove` and `install --mcp`):

```sh
$V tty RUN                       # tmux shell in sandbox/work; $APMGO is the binary
$V keys RUN '$APMGO init demo' Enter
$V expect RUN 'Project name'     # waits up to 10s for the text, prints the screen
$V keys RUN Enter                # tmux send-keys syntax: Enter, Space, Down, C-c, or literal text
$V expect RUN 'Done!' final      # third argument saves evidence/final.screen
```

Always `expect` the next prompt before sending keys to it; keys sent early are typed into the previous field. The recipe with the real prompt strings is in [features/init.md](features/init.md).

`tty` needs tmux, which native Windows does not have. Run the interactive recipe in a throwaway Linux container instead: write the `$V` lines into `recipe.sh` and mount its directory at `/s`; the repository is mounted read-only. The container clones the committed `HEAD`, so commit first, and it needs the network for tmux and the Go modules.

```sh
MSYS_NO_PATHCONV=1 docker run --rm -v "$(git rev-parse --show-toplevel):/repo:ro" -v "DIR_OF_SCRIPT:/s" golang:1.26.12 sh -c '
  apt-get update -qq && apt-get install -y -qq tmux >/dev/null
  git config --global --add safe.directory "*" && git clone -q /repo /w && cd /w
  sh .apm/skills/verify-apm-go/scripts/verify.sh build && sh /s/recipe.sh'
```

The run directory is inside the container and goes away with it: end the script with `cp -r "$RUN/evidence/." /s/`. The image tag is the Go version of `go.mod`.

Feature recipes live in [features/](features/README.md). Read the index, then the file for the feature you are proving. A proof that drives one entry point is incomplete when the feature file lists others.

## Evidence

Every `run` step writes five files to `RUN/evidence/`:

| file | content |
|---|---|
| `STEP.cmd` | working directory, CI flag, argv |
| `STEP.out` | stdout, complete |
| `STEP.err` | stderr, complete |
| `STEP.rc` | exit code |
| `STEP.tree` | the whole sandbox after the step: `sha256  path` per file (`sha256 *path` on Windows), `-> target  path` per symlink, `dir  path` per empty directory |

Interactive steps write `NAME.screen` when `expect` is given a third argument.

Proof standards:

- Drive the command a user would type. Do not call internal functions or test hooks.
- Capture the action and the resulting state. For a command that writes, compare the `.tree` of the step before with the step after (`diff A.tree B.tree`); for a command that must not write (`audit`, `plugin validate`, `--dry-run`), show that the two trees are identical.
- Verify side effects by reading the file from the sandbox (`apm.yml`, `apm.lock.yaml`, the deployed file), not only the status line that claims it.
- A status line on stdout is not proof of the stream: `ux.Error` and `ux.Warn` go to stdout by design, a usage error that reads `Error: …` goes to stderr, and `pack --json` moves status lines to stderr. Check `.out` and `.err` separately.
- `--dry-run` is verified by the tree, not by its name.
- Network: recipes in the feature map use local fixtures only. A drive that needs a remote (a GitHub dependency, a remote marketplace, a `self-update` that installs a release, a `doctor` network row that passes) is outside what this skill proves; report it as unreachable with the command you would have run.

## Cleanup

```sh
$V clean RUN
```

Removes `RUN/sandbox` and kills the tmux server of that run (its own socket, `apmgo-verify-<run name>`). It prints how many evidence files remain. `RUN/evidence` is never removed; cite that path in your report.

Clean after every run, including a failed one. Clean only runs you started; `$V doctor` lists sandboxes that are still present. `.scratch/` is gitignored, so nothing here shows in `git status`.

## Helpers

`scripts/verify.sh` is the only helper. `$V` with no argument prints its usage. Subcommands: `check`, `build`, `doctor`, `new`, `run`, `tty`, `keys`, `expect`, `clean` — each shown above.
