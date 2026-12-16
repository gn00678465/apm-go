---
name: verify-globalskill
description: Check a change to the global skill store, its reconciler, services, GC, doctor or projector against the six Laws with the Oracles suite (random histories against an independent reference model). Use before handing over any change under internal/globalskill/, a change to its projector, a change to how state.json, config.yaml or objects/ are read or written, or a change to the apm-go global commands and the --global bridge.
---

# Verify globalskill

The global skill store (`internal/globalskill`) projects skills from `~/.apm/global/objects/` into three skills directories: `~/.claude/skills`, `~/.codex/skills` and `~/.gemini/config/skills`. A bug there deletes a user's own skill, writes into `~/.agents/skills`, deletes an object a projection still uses, or leaves `state.json` saying something the disk does not hold. Unit tests check the cases someone wrote. The Oracles suite runs random histories of operations and tampering against the real services in a temporary HOME. After every step it checks six Laws and compares the disk, `state.json` and `config.yaml` with a reference model written apart from the code.

## When to run it

Run it when a change touches any of these:

- `internal/globalskill/reconciler.go`, `service.go`, `gc.go`, `doctor.go`, `policy.go`, `fetch.go`
- `internal/globalskill/state_store.go`, `config_store.go`, `object_store.go`, `lock.go`, `paths.go`, `types.go`
- `internal/globalskill/projector/` (all of it: `locate.go`, `driver.go`, `guard.go`, `registry.go`, `copy.go`, `tree.go`, `link_*.go`)
- the suite itself: `internal/globalskill/oracles_test.go`, `oracles_model_test.go`, `oracles_linkkind_*_test.go`

A change to the command layer, `cmd/apm-go/global*.go` or the `--global` routing of `install.go`, `update.go` and `uninstall.go`, needs the CLI end-to-end tests below as well. A change elsewhere does not need it.

## The command

From the repository root:

```sh
go test -count=1 -run TestOracles -v ./internal/globalskill/
```

It runs two tests. `TestOracles_RandomHistoriesKeepTheSixLaws` runs 100 histories of 30 steps with the seed 20261215. `TestOracles_FixedHistoriesKeepTheSixLaws` runs the fixed histories of `oracles_fixed_test.go`, each a sequence that the random ones reach rarely (among them a reviewer's replay: the user takes over a `pending` entry, then a skills directory is set below its parent through two junctions), and fails when a history did not reach the fault it was written for. Together they take about 170 s on Windows and 7 s on Linux (measured at the sync commit below). The histories run on `GOMAXPROCS` workers, each in its own directory, and a failure reports the lowest failing history, so the result does not depend on the order they finish in. These environment variables change the run:

| variable | default | what it sets |
|---|---|---|
| `APM_ORACLES_SEED` | `20261215` | the seed of every history; the same seed gives the same histories |
| `APM_ORACLES_HISTORIES` | `100` | how many histories |
| `APM_ORACLES_STEPS` | `30` | steps per history |

A pass ends with one line: `seed=... histories=... steps=... symlinks=... elapsed=... ops: ...`. The `ran:` counts at its end say what the path steps did: `ran:<place>/<N>-links[/parent]` counts the steps of `skills-dir-under-a-reserved-place` that found their place and ran, by the place (`entry`, `pending`, `object`, `link-source`, `store`) and by the links on the way to it, `/parent` when the links lead to the place's parent, `/extended` when the skills directory is spelled with the `\\?\` prefix (Windows only); `ran:then-<op>` counts the operation run while the skills directory was there; `ran:unrelated-loop` counts the steps of `unrelated-record-loops`; `ran:busy-locked` and `ran:busy-then-<op>` count the steps of `content-unreadable` whose copy could be held unreadable and the operation run while it was; `ran:save-failure-fired` and `ran:save-failure-then-<op>` count the steps of `state-save-failure` in which the failing commit was reached; `ran:hashless-main` and `ran:hashless-pending` count the steps of `drop-copy-source-hash` by the record they took the hash from; `ran:empty-pending-fired` and `ran:empty-pending-then-<op>` count the steps of `pending-place-emptied` that emptied the new place of a pending move and the operation run while writes failed; `ran:rollback-explicit` counts the rollbacks given a revision that is not the previous one. Such a rollback needs three revisions in the store, which the default seed builds in no history, so the fixed history `rollback to a revision that is not the previous one` is what covers it; `busy-locked` and `hashless-*` are low for the same reason, as they need copy deploys, and the fixed histories cover each. Every `ran:<place>` count has to be above 0 on both systems; a zero means the generator no longer reaches that place. `symlinks=false` means the machine cannot make symlinks (Windows without Developer Mode), so the run covered junctions and copy deploys but no symlink projection. Run it on Windows and on Linux (WSL): junctions exist only on Windows, and Linux has the single-rename replace of `link_unix.go`. On Linux run it as a user other than root, because root reads a file of mode 0 and writes a directory of mode 0555, so `content-unreadable` holds nothing and `ran:busy-locked` stays low. In WSL, where the shell is root, build the test binary with `GOOS=linux go test -c -o <file> ./internal/globalskill/`, give its working directory to user 65534 and run it as that user: `setpriv --reuid=65534 --regid=65534 --clear-groups <file> -test.run TestOracles -test.v`, with `HOME` and `TMPDIR` set to a directory of that user.

To try more histories once, set `APM_ORACLES_SEED` to another number or raise `APM_ORACLES_HISTORIES`.

## Reading a failure

A failure prints the seed, the history and the step, a shortened history that still fails, and one line per broken check. Rerun the shortened history with the printed seed. Each line starts with the Law it broke:

| prefix | the property |
|---|---|
| `Law 1 (Idempotence)` | a second reconcile of the same scope changes no projection, writes no file under HOME and saves `state.json` zero times (counted through `Service.stateSaves`), and every `ok` projection in `state.json` is on disk as recorded, with `source_path` equal to the link target |
| `Law 2 (Target Isolation)` | an operation changes only the skills directories of its own targets and skill, and never writes `~/.agents/skills` |
| `Law 3 (No-Clobber Safety)` | without `--force` a user's directory, file or link keeps its bytes and stays where it is |
| `Law 4 (Immutable Upgrade & Rollback)` | an object never changes once stored (its fingerprint is compared with the one seen at an earlier step) and holds exactly the files of the version it was stored as (`objectDiff`, so the line names `objects/<id>/<rev>` and the entry that is not part of it), a rollback fetches nothing, and a target that failed keeps its old revision in `state.json` until a rerun converges |
| `Law 5 (AllowedModes Enforcement)` | antigravity is never a junction, on disk or in the ledger |
| `Law 6 (GC Reachability Safety)` | `active_rev` and every object a projection names can still be read after GC |
| `reference model` | the disk, `state.json` or `config.yaml` differs from what the model predicts |

A real bug or a model error? Read the shortened history step by step in the terms of the code: what `Service` was called with, what `Reconciler.Apply` should do for each key, what the fence (`projector/locate.go`, `Locate` and `Fence.Check`) refuses on the way to the new place, and what the driver's ownership check (`projector/guard.go`, `authorize`) allows. A path step is the one to read slowly: print the `Trail` that `Locate` gives the skills directory of the step and compare each place on it with the store, the recorded entries and the `local-link` sources. When the harness itself changes what is reserved during a step (the step's own reconcile removes the record it nests below), the model is the one to fix: the generator only picks places that stay reserved through the step. Then:

- When a Law line fails, the code is wrong unless the Law itself no longer describes what the product promises. A Law changes only by a decision of the owner, not to make a run pass.
- When only `reference model` lines fail, compare the step with the rules in `oracles_model_test.go` (`model.apply`, `reconcile`, `remove`, `project`, `gc`). If the code does what the specification asks and the model predicts something else, the model is wrong: fix the model, and say so in the PR. If the model follows the specification, the code is wrong.
- Never weaken a check, lower the history count or change the seed to get a pass.

The model is independent of the code on purpose. It does not import or call the reconciler, the services or the projector. It reads the disk through its own observers (`observe`, `fingerprint`, `observedLinkKind` in `oracles_test.go` and `oracles_linkkind_*_test.go`) and the ledger as plain JSON. Keep it that way when you change it.

## What it covers and what it does not

Covered, as the services call them: `Service.Install`, `Upgrade`, `Rollback`, `Enable`, `Disable`, `Uninstall`, `GC`, `Doctor` with and without `--fix`, `Reconcile`; `Reconciler.Apply`, `remove`, `unproject`, `project`, `pruneSkills`, `recordedPolicy`; `projector.Driver.Project`, `Check` and `Remove`, `authorize`, `Locate` with `plainVolume`, `SameLocation`, `Inside`, `Fence.Check`, `Inspect`, `build`; `ObjectStore.Ingest` and `Has`; `StateStore` and `ConfigStore` `Load` and `Save`; `TargetListPolicy.Desired`. The histories mix those operations with four more: an uninstall, which may fail on one target, followed by an install of the same name from the other source; a change of a target's `override_skills_dir` between its default directory and another one, followed by a reconcile of that target, where in a third of the moves every removal on that target fails from then on, so the old place can be neither removed nor taken back until a later step clears the fault; a change of `override_skills_dir` to a link that names the directory the target uses now (on Windows half of them a junction), which is no move; an edit of `config.yaml` that gives a skill the other source, followed by an install from that source; `skills-dir-under-a-reserved-place`, which sets a target's `override_skills_dir` below a place apm-go must not write into, reconciles the target, runs an install, an upgrade, a rollback or an edit-source-then-install of a skill, and sets the directory back; `unrelated-record-loops`, which moves a target to its other skills directory without a reconcile, turns the directory it left, where its records still point, into a link to itself (a junction on Windows when symlinks cannot be made), installs a skill on the other targets, and puts both back; `content-unreadable`, which makes every copy apm-go recorded on one target unreadable (on Windows a handle opened with no sharing on a file of the copy, elsewhere mode 0 on that file), runs a disable, an uninstall, a move, an upgrade, a rollback, an enable or doctor `--fix` while it is, then makes it readable and reconciles without `--force`; `state-save-failure`, which makes the Nth write of `state.json` fail during one operation (on Windows by holding `state.json` open, elsewhere through the `commitFault` seam of `Service`), then reconciles without `--force`, so a write that happens before its record is saved, or a retry that takes an entry it did not record, shows; `pending-place-emptied`, which leaves a move with a `pending` on one target (a move whose removals fail, checked as a step of its own, then the removals work again), empties the `pending`'s new place, runs an enable, an upgrade, an install or a rollback of that skill on that target while every `Driver.Project` call on it fails, compares the disk and `state.json` with the model while they fail, so an old entry removed before the new one is written shows, then clears the fault and reconciles; and `drop-copy-source-hash`, which deletes the `source_hash` of a copy record or of its `pending` in `state.json`, then runs an operation without `--force` on that skill, while Law 3 holds that place as the user's until a later operation with `--force` clears it. A rollback is given a revision that is not the previous one in half the steps. The place of `skills-dir-under-a-reserved-place` is one of: a recorded entry (a link into `objects/<id>/<rev>/`, a link to the `local-link` source, or a copy), a `pending` entry (made first by a move whose removals fail; in half of them the user then replaces it with a directory of their own), the active object of the skill, the `local-link` source directory, or the store root. The directory is `<place>/sub`, or reached through one or two new links (junctions on Windows in half of them) that point at the place or at its parent; on Windows a third of the steps with no link spell the place in upper case, and a third of all the steps spell the skills directory with the `\\?\` prefix. The model refuses every projection of the target while its directory is there, without looking at how the code decides: the key keeps its record, marked `error`, and nothing is written. Law 3 holds the `local-link` source directories and the targets of the user's links as the user's, and Law 4 checks every name directly below the store root and `objects/`, so a write into any of these places is named by the Law it breaks. A `pending` at the place of its own record, which only a user who joins two skills directories by a link makes, is not in the histories; `regression_test.go` and `reconciler_fence_test.go` cover it. They also mix in upstream changes, a deleted projection, a user's directory, file or link put at a projection path in either skills directory of a target, a failed symlink probe, a target whose driver calls fail, and a target whose removals alone fail. The model decides whether an install or an upgrade fetches, and which source a projection holds, from the source the ledger recorded and the steps that succeeded, never from what an earlier install left in `objects/`. It also keeps the entry an unfinished move left (`pending` in `state.json`) and checks it against the disk and against GC.

Sources: each skill has two, `local-copy` for three skills and `local-link` for one, and in about a third of the histories the first source of one skill is `git` from a local repository. The git commands of the suite run under `gitops.ApplySecureGitEnv` with no global or system git configuration, and `config.yaml` is read through `yamlcore.SafeLoad`. The registry fetcher and its `source.version`, the check of that `version` before `Enable`, `Reconcile`, doctor `--fix` and `Rollback` deploy an active revision, `Upgrade --check`, a lock held by another process and a Windows file held open during a replace are covered by unit tests in the same package, not by the histories. Concurrency between processes is not modelled.

## CLI end-to-end

The Oracles call the services directly. The commands that reach them, `apm-go global` and the `--global` bridge of `install`, `update` and `uninstall`, have their own end-to-end tests in `cmd/apm-go`. Each test gets a temporary home with `HOME` and `USERPROFILE` pointing at it and `~/.claude`, `~/.codex` and `~/.gemini/antigravity` made, and fails when `~/.agents` exists at its end. From the repository root:

```sh
go test -count=1 -run 'TestGlobal|Bridge' -v ./cmd/apm-go/
```

- `TestGlobalE2E_Binary` (`global_e2e_test.go`) builds the binary once with `go build` and runs it as a user would, with `HOME`, `USERPROFILE` and `NO_COLOR` set and every other variable of the environment kept. Its subtests: `local-copy lifecycle` (install with a tag, `list --json`, `upgrade --check --all`, `upgrade`, `rollback` and `rollback --rev`, `disable` and `enable --target codex`, a removed projection that `doctor` reports and `doctor --fix` puts back, `gc --keep 0 --dry-run` and `gc --keep 0`, `uninstall`), `local-link lifecycle` (a `--link` install on claude and antigravity, an edit of the source seen through the link, `upgrade` skipping it, `rollback` refused, `uninstall` leaving the source), `bridges` (`install -g`, `update -g`, `update --global <skill>`, `update -g --dry-run` exit 2 with the hint `apm-go global upgrade --check --all`, `uninstall -g` with two arguments exit 2, `uninstall -g <source>`), `errors change nothing` (no skill, several skills, a marketplace reference, `install -g --mcp`, `--version` without `--registry`, two packages to `install -g`, `enable` with no `--target`, `upgrade` with nothing named, `rollback` and `uninstall -g` of a skill that is not installed: each with its exit code and no `~/.apm/global`) and `legacy global coexists` (an old `~/.apm/apm.yml`, `apm.lock.yaml` and `apm_modules/` with a skill linked from `~/.claude/skills`: the new commands leave every byte and the link as they were, and `doctor` gives the link its legacy note; skipped where the machine cannot make a symlink). After each step `assertStep` (`global_testenv_test.go`) reads the three skills directories, `state.json` and `config.yaml` and checks that `~/.agents` is not there: the skill's `SKILL.md` in each target it is wanted on and nothing in the others, the skill and its `targets.<t>.skills` entries in `config.yaml`, and a projection with status `ok` and no `pending` for each wanted target, and the active revision, in `state.json`. Each of the two rollbacks is checked on all three targets.
- `TestGlobalE2E_GitInProcess` (`global_bridge_test.go`) runs the commands in the test process with `globalDeps` giving a git fetcher that maps `https://github.com/acme/skills` to a local repository and calls the real `globalskill.GitFetcher` on it: a package with two skills refused with their paths, `install acme/skills/skills/foo#main` and the source it records, a new commit seen by `upgrade --check` and taken by `update -g foo`, a `rollback` and two `rollback --rev` that fetch nothing (the fetch counter does not move), `disable` and `enable` on antigravity, `doctor --fix`, `gc --keep 0` and `uninstall -g` by source, each step checked with `assertStep`. The binary cannot take an offline git source: `GitFetcher` runs under `gitops.ApplyCloneEnv`, whose `GIT_ALLOW_PROTOCOL` has no `file`, and a local path given to `global install` is always `local-copy` or `local-link`.
- `TestGlobalInstall_*`, `TestGlobalUpgradeRollbackGC_LocalCopy`, `TestGlobalEnableDisable`, `TestGlobalUninstall*`, `TestGlobalList`, `TestGlobalDoctor_*`, `TestGlobalSubcommandUsageErrors` and `TestGlobalSkillNotInstalled` (`global_cmd_test.go`) cover every subcommand and flag in the test process, a registry install with `--version` against an `httptest` registry included; `TestInstallGlobalBridge_*`, `TestUpdateGlobalBridge` and `TestUninstallGlobalBridge` (`global_bridge_test.go`) cover the bridge, each with an old `~/.apm/apm.yml` and `apm.lock.yaml` that must keep their bytes and no `~/.apm/apm_modules/` made.

Run them on Windows and on Linux (WSL). To drive the binary by hand, set both `HOME` and `USERPROFILE` to a new temporary directory first; never run it against your own home.

## How to see it fail

The suite was shown to fail on each of these changes, and to pass once they were undone. Use one to check the suite still catches a break after you change it. Inject it with `go test -overlay <file>.json`, whose `Replace` maps the real file to a changed copy, so the worktree is not edited:

| name | change | file | expected line |
|---|---|---|---|
| skip-ownership-guard | `authorize` allows every state (`\|\| true` after `LinkToSource`) | `projector/guard.go` | `Law 1` and `Law 3` |
| antigravity-allows-junction | antigravity's modes include `ModeJunction` | `projector/registry.go` | `Law 5` (Windows only; Linux makes no junction) |
| gc-deletes-active-rev | `keptRevs` does not keep `active_rev` | `gc.go` | `Law 6` |
| unchanged-also-commits | `run` commits a key whose result did not change (`if true` in place of `if changed`) | `reconciler.go`, `Apply` | `Law 1` (`wrote state.json <N> times`) |
| reinstall-reuses-old-object | `fresh := known && ...`, so an install of a skill the config does not have reuses the ledger's object | `service.go`, `Install` | `reference model` (`fetched 0 times, want 1`) |
| install-ignores-ledger-source | `fresh := !known` | `service.go`, `Install` | `reference model` (`fetched 0 times, want 1` after `edit-source-then-install`) |
| move-removes-old-first | the old entry is removed before the new place is written | `reconciler.go`, `project` | `reference model` |
| move-compares-strings-only | `samePath` in place of `projector.SameLocation` for the move test | `reconciler.go`, `project` | `Law 1` (a skills directory named through a link is taken for a move) |
| move-keeps-no-pending | `moving.Pending = nil` | `reconciler.go`, `project` | `reference model` and `Law 1` |
| failed-projection-records-new-rev | a failed projection records the new `source_path` | `reconciler.go`, `project` | `Law 4` and `reference model` |
| fence-compares-only-the-parent | `Fence.Check` compares the path and its parent as written, not each place of the trail | `projector/locate.go` | `Law 3` |
| fence-without-pending | `entries()` leaves out the `pending` | `reconciler.go` | `Law 3` |
| fence-without-local-link-sources | `fence` returns no `Sources` | `reconciler.go` | `Law 3` (the `local-link` source changed) |
| move-drops-pending-before-check | a `pending` at a third place is removed before `Driver.Check` of the new place | `reconciler.go`, `project` | `reference model` |
| unrelated-resolve-failure-blocks-all | an entry that cannot be resolved fails `zones` | `projector/locate.go` | `Law 1` after `unrelated-record-loops` |
| unreadable-is-a-takeover | a content check that cannot read the copy refuses it (`*ConflictError`) in place of `*UnreadableError` | `projector/guard.go` | `reference model` after `content-unreadable` (the record is dropped) |
| record-after-write | `req.BeforeSwap = nil`, so the claim is saved only after the swap | `reconciler.go`, `project` | `reference model` after `state-save-failure` (the entry on disk has no record) |
| remove-skips-pending | `remove` does not remove the `pending` (`if false && rec.Pending != nil`) | `reconciler.go`, `remove` | `reference model` (the `pending` entry stays after a disable or an uninstall) |
| rollback-ignores-rev | `rollbackTarget(id, sk, "")` | `service.go`, `Rollback` | `reference model` (a rollback to an explicit revision) |
| load-fails-on-missing-hash | `Load` refuses the whole `state.json` for one copy record with no `source_hash` | `state_store.go` | `reference model` after `drop-copy-source-hash` |
| hashless-copy-is-ours | `Apply` does not skip an unproven record, and `recordedPolicy` gives it `UserConfirmed` | `reconciler.go`, `Apply` and `recordedPolicy` | `Law 3` after `drop-copy-source-hash` |
| fence-ignores-extended-prefix | `walk` keeps the `\\?\` prefix and `Fence.Check` compares text alone | `projector/locate.go`, `place.go` | `Law 4` after `skills-dir-under-a-reserved-place` spelled with `\\?\` (Windows only) |
| absent-pending-retires-first | an empty `pending` place does not stop the removal of the old entry before the new one is written | `reconciler.go`, `project` | `reference model` (`while writes on <target> fail`) after `pending-place-emptied` |
| save-trusts-status | `validate` takes a hashless copy on any record whose status says unproven | `state_store.go` | `TestRegression_A2R2_SaveKeepsOnlyTheHashlessRecordsItLoaded` |
| reuse-ignores-version | `needsObject` reuses the active revision whatever the `version` | `service.go` | `TestRegression_A2R2_AnInstallReusesNoRevisionOutsideTheVersion` |
| enable-ignores-version | `Enable` does not call `activeVersionError` before it writes `config.yaml` | `service.go`, `Enable` | `TestRegression_A2R3_AnEnableOutsideTheVersionChangesNoFile` |
| reconcile-ignores-version | `source` does not call `versionError` (`if false && r.chosen[id] != s.ActiveRev`) | `reconciler.go`, `source` | `TestRegression_A2R3_EveryDeployPathKeepsTheVersion/add` |
| doctor-fix-ignores-version | `--fix` reconciles a key with a `version-mismatch` finding | `doctor.go`, `Doctor` | `TestRegression_A2R3_EveryDeployPathKeepsTheVersion/doctor` |
| unproven-shallow-copy | `Load` keeps the degraded record itself, its `pending` shared with the state | `state_store.go`, `decodeState` | `TestRegression_A2R3_SaveComparesTheWholeLoadedRecord` |
| unproven-main-partial | `loadedWithoutHash` compares the place, source and mode of the main record alone | `state_store.go`, `loadedWithoutHash` | `TestRegression_A2R3_SaveComparesTheWholeLoadedRecord` |

`scripts/mutants.py` writes each change as an overlay, from the worktree it is run in, so a row that no longer applies fails there and names the row:

```sh
python .claude/skills/verify-globalskill/scripts/mutants.py <out dir>
go test -count=1 -overlay <out dir>/<name>/overlay.json -run TestOracles ./internal/globalskill/
```

Each must fail with its expected line and the suite must pass again without the overlay. The last seven rows name a regression test rather than a line of the suite: run them with `-run TestRegression` in place of `-run TestOracles`, because the histories never change a record `Load` degraded before it is saved nor give a registry source a `version`.

## Sync record

The suite and the model were last confirmed to describe the code at commit `90ec5d9b9b9e3a26d6c43a598015ee9c8e2b0e7c`. When the covered files change after that commit, rerun the suite and read the model against the change. Move the commit forward only after you have confirmed that the model and the Laws still describe the code at the new commit.
