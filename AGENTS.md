# apm-go

Go port of [microsoft/apm](https://github.com/microsoft/apm) — the Agent Package Manager — as a single static binary with no Python runtime. Compiles `.apm/` primitives (instructions, agents, chat modes, memory) into the root context files AI agents read on startup (`AGENTS.md`, `CLAUDE.md`, `GEMINI.md`), and installs/uninstalls packages and MCP server configurations from a marketplace.

The upstream Python implementation is the **Oracle**: the term always means it, and PRODUCT.md and ARCHITECTURE.md cite Oracle file:line. The Oracle is a **reference**, not a contract: apm-go starts from its behaviour where that serves apm-go's users and departs from it where apm-go has a reason to. Its command surface is ported selectively. A command, flag or behaviour that differs from the Oracle is not a bug by itself; it is one only when it is a problem for a user of apm-go.

## Canonical documents — read before writing code

Four files are the project's long-term memory. Read the relevant one before designing or changing anything, and treat a conflict between your plan and these files as a stop signal, not a judgment call:

- **`PRODUCT.md`** — product facts: users, purpose, positioning, operating constraints, output contract, and the **Terminal UI design** (status-symbol vocabulary, `init` / `plugin init` frame rules). Any user-visible output must match it.
- **`ARCHITECTURE.md`** — package layout, layer responsibilities, the internal import graph and its dependency rules, the data flows (install, compile, pack, marketplace, init, error/exit-code path), and cross-cutting concerns. New code goes in the layer that owns the concern; a new import edge that the graph forbids is a design change and needs a ruling.
- **`AGENTS.md`** (this file) — engineering rules and testing patterns.
- **`GLOSSARY.md`** — the project's domain terms and the words to avoid for each. Use its terms in issues, PRs, commit messages and the other three files.

Each topic lives in exactly one of them; reference, do not restate. When a change alters a fact recorded there, update that file in the same change.

**`LESSONS.md`** holds the candidate rules that reviews of merged work found, each with one sentence of why, one checkable reference for each day it was seen, and the count. Breaking a lesson does not block a PR, but read them before changing code, follow each one that applies, and say in the PR description what you did. A lesson becomes a mandatory rule only when it moves into "Promoted rules" below.

**`REVIEW.md`** defines the gates a PR passes before it merges (the G0 contract, the machine checks, the cross-model review) and the two-round limit of a review. A review follows the version on the target branch (`git show origin/<target branch>:REVIEW.md`), not the one on the PR branch; a PR that adds `REVIEW.md` to a target branch that has none follows its own.

## Build & test

```sh
go build -o bin/apm-go ./cmd/apm-go
go test ./...
```

Release-size build (same flags CI uses):

```sh
go build -trimpath -ldflags "-s -w" -o bin/apm-go ./cmd/apm-go
```

No Makefile or task runner — `go build` and `go test` are the only build/test entry points. The repository G1 gate is one command, `sh tools/check.sh` (pass `--race` for the race detector, `--offline` to skip `govulncheck`; `verify.sh check` delegates to it): `gofmt`, `go vet`, `staticcheck` (the list in `staticcheck.conf`), `go build`, the suite in a shuffled order, `tools/realexec.sh`, `govulncheck` (report-only), and risk-tier / reliability-item triage. It runs on the working tree as it is, on the Go version of `go.mod`'s `go` directive (it exports `GOTOOLCHAIN`), pins the two tool versions in the script, and writes its logs under `.verify-evidence/<run>/gates/`. The `verify-apm-go` skill (`.claude/skills/verify-apm-go/`) also drives the built binary in a sandbox to prove a change the way a user would see it. What a fix PR or an investigation runs on this machine, and what counts as its G1 evidence, is in REVIEW.md "G1".

## Release

The version is injected at release build time: `release.yml` passes the pushed tag (without the `v` prefix) via `-ldflags "-X …/internal/version.Version=<tag>"`, so releasing needs no version-bump commit — tag a commit on main and push the tag. Local builds report `dev`.

`release.yml` gates on ancestry (fail-closed): the tagged commit must be an ancestor of `origin/main`; a tag on a feature branch is rejected. Release flow: feature PRs merge to main and never touch `internal/version/`; tag `vX.Y.Z-beta.N` from main at any point during integration; tag `vX.Y.Z-rc.N` when the feature set is frozen (only fixes and docs land after); tag `vX.Y.Z` on the same commit as the last verified rc.

Pre-release tags (containing `-`, e.g. `v0.3.0-beta.1`) are marked as GitHub prereleases so `install.sh` defaults to the latest stable; testers install one with `APM_GO_VERSION=X.Y.Z-rc.N`.

The body of a GitHub Release is the list `release.yml` generates (`gh release create --generate-notes`), as for `v0.4.4-rc.1`. Do not write it by hand, and do not turn the release-notes issue of Promoted rule 2 into prose for it.

## Package layout

```
cmd/apm-go/          CLI commands (one file per cobra subcommand)
internal/
  archive/           tar/zip extraction with size/count caps
  compile/           .apm/ → AGENTS.md compilation (agents-family targets)
  credsec/           credential-in-YAML detection
  deploy/            per-target adapter pattern (claude, codex, copilot, …)
  experimental/      opt-in feature flags persisted in the user config
  gitops/            hardened git clone, tag listing, env sanitization, stderr translation
  globalskill/       global skill store, reconciler, lifecycle services, GC, doctor and fetchers: config.yaml, state.json, state.lock, immutable objects; used by `apm-go global` and the `--global` bridge
    projector/       writes a skill into each target's skills directory: target paths, ownership check, symlink / junction / copy
  localbundle/       local package bundling
  lockfile/          apm.lock.yaml parse/write/audit/integrity
  manifest/          apm.yml parsing, validation, dependency refs
  marketplace/       registry client, resolver, authoring commands
  mcpregistry/       MCP server registry lookups
  pack/              plugin packaging and bundling
  pluginjson/        plugin.json / mcp.json scaffold, staged atomic commit
  registry/          package registry operations
  resolver/          dependency resolution, diamond detection, updates
  rootfs/            write confinement: a directory handle every write is resolved against
  security/          security scanning gate (block/warn/ignore policy)
  selfupdate/        binary self-update from GitHub Releases
  semver/            SemVer parsing and comparison
  ux/                terminal output — spinners, tables, clack prompts, theming
  version/           single source of truth for release version
  yamlcore/          YAML safe-subset loader, round-trip patching
```

## Key conventions

**Oracle as a reference.** When apm-go meets a case the Oracle already handles, read what the Oracle does first and take it unless apm-go has a reason to do otherwise. Cite Oracle file:line in ARCHITECTURE.md when the mapping is non-obvious. A difference from the Oracle needs no owner ruling and no issue of its own: where a user can see it, write it with its reason into the PRODUCT.md item for that behaviour. Do not open an issue, or keep one open, only because apm-go differs from the Oracle; an issue is for a problem a user of apm-go meets.

**No code comments.** Do not write comments in code, test code included. When a change makes an existing comment out of date, delete the comment; do not rewrite it. A reason a maintainer needs goes into ARCHITECTURE.md, PRODUCT.md or the commit message. Compiler and tool directives (`//go:build`, `//go:debug`, `//go:generate`, `//nolint`) are not comments and stay.

**Git subprocesses** run under `gitops.ApplySecureGitEnv` (no credential prompts, transport allow-list) — every call site, including diagnostics. A subprocess that connects to a remote (`ls-remote`, `clone`, `fetch`) first passes `gitops.ValidateURLRewriteSafety` for that URL.

**YAML round-trip.** `apm.yml` is a user-edited file. All mutations go through `yamlcore` splice/patch helpers that preserve comments, ordering, and formatting — never marshal-and-rewrite. `apm.lock.yaml` is the exception since issue #50: `lockfile.WriteLockfile` writes the whole file in the Oracle's layout and carries over the keys it does not model; comments and quote style are not kept.

**JSON bytes.** Pack and scaffold output goes through `bundle.MarshalIndent`, which reproduces Python `json.dumps(indent=2)` with `ensure_ascii=True` (non-ASCII as `\uXXXX`). The marketplace builder is the one upstream writer with `ensure_ascii=False`; it uses `encoding/json` separately.

**Deploy adapters.** Each target platform (claude, codex, copilot, antigravity, opencode, agent-skills) is a `TargetAdapter` in `internal/deploy/`. Adding a target means adding an adapter file — the dispatch in `deploy.go` picks it up.

**Exit codes.** Commands needing a specific exit code wrap errors with `withExitCode()` in `cmd/apm-go/exitcode.go`; the root error handler unwraps it. Usage errors (the oracle's `click.UsageError`) are 2.

**Commits and PRs.** Make every commit by calling the `commit` skill with the Skill tool, and open every PR by calling the `pull-request` skill with the Skill tool; do not run `git commit` or `gh pr create` by hand in their place.

**Problems found while fixing a batch of issues.** While a batch of issues is being fixed, open no new issue other than the release-notes issue Promoted rule 2 asks for. A problem the batch caused is fixed in the batch; one with the same root cause as the batch is folded into it; any other goes into the PR's known issues for the owner to decide, and into its G0 Limits where REVIEW.md "G0" lets a Limit exclude it (a P0 defect or a behaviour an authoritative document already states cannot be one). When behaviour and a document differ, name the source: an authoritative document that contradicts itself or leaves the case out is a design error, and code that does not do what the document says is a code problem.

**Merging a PR.** Merge with `gh pr merge <N> --merge --match-head-commit <reviewed head> --delete-branch`, so the head branch is deleted on GitHub in the same step; then remove the local branch and its worktree. A branch whose PR has not merged is not deleted.

**Security scanning.** `internal/security/` is a credential/secret scanner with a policy gate (`ScanPolicy`: block, warn, or report; fail-closed — an unknown policy blocks). Today it runs in two places only: `pack` scans bundled sources under `WarnPolicy` (`internal/pack/bundle/producer.go`), and `audit` scans deployed files and reports critical/warning counts (`cmd/apm-go/audit_content.go`). It is **not** on the install/deploy path; do not describe or rely on it as a pre-deploy gate.

**UX layer.** All terminal output (colors, spinners, prompts, tables) goes through `internal/ux/`, which auto-detects TTY, NO_COLOR, and CI; user-facing text uses the `ux` printers, not `fmt.Print`. The status-symbol vocabulary, the interactive `init` / `plugin init` frame rules, and the rest of the terminal UI design live in `PRODUCT.md` ("Terminal UI design") — the single source; do not restate them here.

**Safe YAML subset.** `yamlcore.SafeLoad` rejects YAML features outside the OpenAPM safe subset (no anchors, no merge keys, no custom tags). All YAML ingestion goes through it.

## Testing patterns

Tests use `t.TempDir()` for filesystem isolation. A git repository a test creates is made through a helper that runs git with `-c maintenance.auto=false` (for example `gitCmd` in `cmd/apm-go/marketplace_authoring_test.go`): git repacks in the background after a commit, which changes a fixture in the middle of a before/after comparison. No global test fixtures — each test builds its own `apm.yml` / directory tree inline. External seams are injected, not mocked globally: `installDeps`, `doctorDeps` (git/env), and the `*ForTest` hooks in `internal/ux/testhooks.go` and `internal/pluginjson/testhooks.go`. Expected values come from the intended behaviour (the Oracle's source or output where apm-go follows it), never recomputed the way the code does.

**CI detection is pinned, never inherited.** `cmd/apm-go` and `internal/ux` each have a `TestMain` that unsets `CI`, `GITHUB_ACTIONS`, `GITLAB_CI`, `BUILDKITE`, `TF_BUILD`, and `JENKINS_URL` before running their tests. Both packages have production code that branches on those variables — `install` defaults to frozen under CI (`lockfile.IsCIEnvironment`, req-lk-018) and `ux.isCI` suppresses interactivity — so without the pin the same test suite is green on a workstation and red in Actions. A test that wants CI semantics opts in with `t.Setenv("CI", "1")`, which overrides the baseline for that test only. Any new package whose code reads those variables needs the same `TestMain`.

**The machine's git configuration is pinned the same way.** `gitops.ValidateURLRewriteSafety` reads the effective git configuration before every network git subprocess, so an `insteadOf` rule on the workstation would decide whether a test passes. The `TestMain` of `cmd/apm-go`, `internal/gitops`, `internal/globalskill`, `internal/marketplace`, `internal/marketplace/authoring`, and `internal/marketplace/build` installs `gitops.EmptyGitConfigProbe` through `gitops.SetConfigProbeForTest`; a test of the check installs its own probe. A new package whose tests reach a network git call site needs the same line.

Schema sync tests (`internal/marketplace/build/`, `internal/pack/bundle/`) depend on conformance spec files under `spec/conformance/` — runtime inputs tracked in git, not generated. `TestParseDepString_AbsolutePath` in `internal/manifest` skips its two windows-drive-letter subtests outside `GOOS=windows` (ticket 09); everything else in it runs everywhere.

`tools/parity` compares apm-go with a release of the Oracle, case by case. CI does not run it: run it by hand when a comparison helps a decision (it needs a checkout of `microsoft/apm` and `uv`; see ARCHITECTURE.md §5). A difference it reports is information, not a failure of the change. CI (`.github/workflows/ci.yml`) runs the same G1 gate via `sh tools/check.sh --race`.

## Promoted rules

Lessons seen on 3 separate days in `LESSONS.md`. These rules are mandatory: every PR description and every review checks each one, and a PR that breaks one is not ready. A promoted lesson leaves `LESSONS.md`; its entry and evidence stay in the git history of that file and in the description of the `lessons:` PR that promoted it.

1. **Run every check this machine can run before you list it under "Not verified".** The Windows sandbox, a local fake registry, a local-directory marketplace and an installed agent CLI all count. Before writing "cannot be verified here", try it once and write the command that failed. (Promoted 2026-10-17.)
2. **When a PR changes what an existing user sees after upgrading, add one line for it to the release-notes issue of the next tag in the same step that opens the PR**; open that issue (`Release notes: vX.Y.Z`) when none exists. A PR's Risks section alone is not a record. (Promoted 2026-10-17.)
3. **Write what the Oracle does only after you run Oracle 0.33.0 or cite the Oracle's file:line, and write what PRODUCT.md says only with the item quoted.** This holds in issue bodies and comments too. A statement copied from an earlier issue or comment needs the same check, because that record can claim more than its run showed. (Promoted 2026-10-17.)
4. **When a reviewer or the orchestrator names one path that breaks a rule, list every path that rests on the same premise, fix them all in the same round, and write the list in the round's report.** A fix that covers only the named case lets the next review find the next one. (Promoted 2026-10-20.)

## Lessons review

Run a review after a board card's PR merges, or at the end of a day with merges. It covers `<reviewed-through>..origin/main`, the cursor on the first line of `LESSONS.md`.

1. Read the range: commits, each PR's body and comments, `board log <issue> --project apm-go` of each card, and issues opened, reopened or corrected in the range.
2. Look for work that had to be fixed again, work that should not have merged, verification that was too thin, and work done right that is worth repeating.
3. Write each finding as a lesson: a rule an agent can follow (imperative), one sentence of why, one checkable reference for each day it was seen, and `Seen N×`. Seen counts separate days (UTC+8); several instances on one day count once. An instance on a new day adds its reference and raises the count; an instance on a day already listed changes nothing in the file.
4. A finding that breaks a rule already written in this file or in the project's instructions goes under "Existing rules missed" in `LESSONS.md`, in the same form, not as a new lesson. A finding about the board tooling, work done right, and an observation not entered go into the PR description, not into `LESSONS.md`.
5. Check every reference before writing it: each sha with `git cat-file -t`, each PR, issue and comment with `gh`, each board event with `board log`. A finding whose evidence cannot be checked is not entered as a lesson.
6. A lesson seen on 3 separate days moves into "Promoted rules" in the same commit: the rule is added here, and its entry is removed from `LESSONS.md`; the PR description quotes the entry with its evidence.
7. Move the cursor to the reviewed head in the same commit. A review that does not move the cursor is not done.
8. Land it through a PR titled `lessons: <from>..<to> (<N> PRs)` whose description holds the review's summary (the range, the cards and their rounds, what went wrong, what was done right), the new lessons, the raised counts and the promotions.
