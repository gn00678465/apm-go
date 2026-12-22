---
name: verify-deploy-ownership
description: Check a change to the write order or the ownership rules of project install, update and uninstall (deployed files, apm.lock.yaml, apm.yml) against a TLA+ model, and check that apm-go still behaves as the model says. Use before handing over a change to deployAndFinalize, installRun.finish, applyUninstallPlan, the stale and orphan cleanup, internal/deploy/unmanaged.go or RemoveDeployedFiles, or when a run that stopped halfway left files, the lock and apm.yml in disagreement.
---

# Verify deploy ownership

`apm.lock.yaml` is the only record of which files in a user's project apm-go wrote. `install`, `update` and `uninstall` change the deployed files, the lock and `apm.yml` one after the other, and a run can stop between two of them. The next run then reads a record that does not match the disk. If it trusts the record, it writes over a file of the user's. If the record is missing, it takes its own file for one of the user's.

This skill holds a TLA+ model of that order for one deployed path of one package, and a check that the real binary does what the model says. For what a command prints, use `verify-apm-go`. For `apm-go global`, use `verify-globalskill`.

## When to run it

Run it when a change touches a function in "What the model covers". To see whether that code changed since the model was last confirmed:

```sh
git log --oneline 0324b32..HEAD -- cmd/apm-go/install.go cmd/apm-go/install_report.go cmd/apm-go/install_stale_cleanup.go cmd/apm-go/install_summary.go cmd/apm-go/mcp_stale.go cmd/apm-go/uninstall.go cmd/apm-go/update.go internal/deploy/unmanaged.go internal/deploy/uninstall.go internal/deploy/line_endings.go internal/deploy/codex_agent.go internal/lockfile/write.go internal/rootfs/rootwriter.go
```

## The command

From the repository root:

```sh
python .apm/skills/verify-deploy-ownership/scripts/check.py
```

It needs Python 3.10 or later, Go, and Java 11 or later (on `PATH`, in `JAVA`, or as `java@21` in mise). The first run downloads TLC 1.7.4 into `~/.cache/apm-go-verify/` and checks its sha256. It builds the working tree; `--binary FILE` checks another build. It takes about 25 seconds and runs three checks:

1. **Model.** TLC goes through every order of steps, stops and user actions, and checks the properties. Three variants of the model, each with one check of the code taken out, must break a property.
2. **Conformance.** The model prints where `install`, `install ./dep`, both with `--force`, and `uninstall ./dep` end from each of 120 starting states, for two kinds of file. The script puts a project in each of these 1200 states, runs apm-go, and compares the file, the lock and `apm.yml`.
3. **Order.** The script reads the real order of the writes of an install, an orphan cleanup and an uninstall, from inotify on Linux and from the file times elsewhere.

Exit code 0 means every line is `ok`. A known finding (below) counts as `ok` while it is still there, and as `FAIL` once it is gone. The logs, the TLC configs and `conformance-differences.txt` are in the directory of the last line, below `.scratch/verify-deploy-ownership/`.

## The properties

| Property | Promise | Harm when it breaks |
|---|---|---|
| `UserFileKept` | apm-go never deletes text the user wrote, and never writes over a file of the user's without `--force`. | The user loses work, with no warning. |
| `NothingAbandoned` | After a run that finished, the lock records each file that apm-go wrote and that is still there. | `install` no longer updates the file and `uninstall` leaves it. |
| `InstalledIsDeclared` | After `install <pkg>` says it installed the package, `apm.yml` declares it. | The next `install` removes the package's files. |

Whose file it is follows the ruling in PRODUCT.md, "Files the user put where a primitive deploys" (issue #144): a path the lock records is apm-go's, so an install writes over the user's edit of it. A file the user makes at a path that apm-go never wrote, or that apm-go has emptied, is the user's.

## Known findings

These are defects of apm-go at `0324b32`, each seen on the real binary. They are not faults of the model. When one is fixed, the check fails: update the model, change `KNOWN` to `HOLDS` in `CHECKS`, and remove the entry here.

1. **`UserFileKept`, after an uninstall that stopped.** `uninstall` has written `apm.yml` and removed the file, and then stops before it writes the lock. On Windows this happens when another program has a file of `apm_modules/<pkg>` open: exit 1. The same `uninstall` again says `not found in apm.yml` and leaves the lock. The user makes a file of their own at that path. `install <pkg>` writes over it and says nothing.
2. **`NothingAbandoned`, after an install that stopped.** The first `install <pkg>` has written the file and stops before it writes the lock, for example with `MCP cleanup failed for .mcp.json`. The next `install <pkg>` ends with exit 0 and `1 file skipped -- local files exist, not managed by APM`. This happens to a file that the deploy converts (`.codex/agents/*.toml`) each time, and to a copied file when the package changed in between.
3. **`InstalledIsDeclared`, with no stop at all.** The lock has the package and `apm.yml` does not, after `git checkout apm.yml` or a stop between the two writes. `install <pkg>` prints `Updated apm.yml with 1 new package(s)`, does not write `apm.yml`, and exits 0.

## Reading a failure

- **`model runs-that-finish` or a `broken-` line fails.** You changed the model. Give `model/DeployOwnership.tla` and the `.cfg` of that check, from the output directory, to the pstack `/statechart` skill. It tells the shortest path to the violation in plain words. The line under the result names the same steps.
- **`conformance` fails.** apm-go ends somewhere else than the model says. Each line gives the starting state, the command, the model's answer and apm-go's, as (`apm.yml`, file, lock). Put a project in that state by hand and run the command.
  - The new result breaks a property: it is a bug. Fix the code.
  - The new result is what the change is for: change the model (next section).
  - Neither, and the code did not change: the model is wrong. Correct it from the code.
- **`order` fails.** The writes of a run changed places. Put the steps of the model in the new order first, then run the check: the model says whether the new order is safe.
- **A known finding no longer breaks its property.** See "Known findings".

Do not remove a property, a starting state or a step to make a line pass.

## When the change is meant

1. Change the operator of the model that the table below names. A step of the model is one write of the code: split a step when the code now does two.
2. Run the command until every line is `ok`.
3. For a new rule, add a variant to the operator (`Broken = "..."`) that leaves the rule out, and a `CAUGHT` line in `CHECKS` that shows a property breaks without it.
4. Update "What the model covers", and move the sync commit.

## What the model covers

Confirmed against the code at commit `0324b32`. Move this commit, here and in "When to run it", only after you compared each row with the code at the new commit and the command passed there.

| Model | Code |
|---|---|
| `Placement`, `DeployFiles` | `unmanagedGuard.file` and `note` in `internal/deploy/unmanaged.go`; `lockManaged`, `managedPaths` in `cmd/apm-go/install_summary.go`; the writes in `internal/deploy/line_endings.go` and `codex_agent.go` |
| `RemoveRecorded` | `RemoveDeployedFiles` in `internal/deploy/uninstall.go` |
| `CleanUpFiles` | `cleanStaleDeployedFiles`, `cleanOrphanedDeployedFiles` in `cmd/apm-go/install_stale_cleanup.go`, and the merge (step 6b) in `deployAndFinalize`, `cmd/apm-go/install.go` |
| `InstallCleansUpMcp` | `cleanStaleMCPServers` in `cmd/apm-go/mcp_stale.go`: here only a step that can fail |
| `WriteLock` | `writeLockfileBytes` in `cmd/apm-go/install_report.go`, one rename; `writeUninstallLockfile` in `cmd/apm-go/uninstall.go` |
| `WriteManifest` | `installRun.finish`, which writes nothing when `lockfile.IsSemanticEqual` finds the lock unchanged; `writeUninstallManifest` |
| the order of the `Install...` steps | `deployAndFinalize`, then `installRun.finish` |
| the order of the `Uninstall...` steps | `applyUninstallPlan` |
| `RunStopsBetweenSteps` | each `return err` between two writes, a kill, a loss of power |
| `RunStopsInsideDeployWrite`, `RunStopsInsideManifestWrite` | `os.WriteFile`, which empties the file and then writes it |

Bounds: one path, one package that ships version 1, version 2 or no file at that path, any number of runs, stops and user actions. The states are finite, so TLC goes through all of them.

Not covered:

- Two packages that ship the same path, a skill's directory, hooks and MCP config files (files that several packages share), and an antigravity or claude rule, which an install writes over by rule.
- A user, or a second apm-go, that changes the project while a run is going on. apm-go takes no lock in a project.
- `install --frozen`, which writes no lock, and `update`, which ends in `deployAndFinalize` without `installRun.finish`: its order is the same, but the conformance check does not run it.
- A file of the user's that has the same text as the package's. apm-go adopts it by rule.
- A user who deletes `apm.lock.yaml`. PRODUCT.md says what an install does then.
- A cut-off `apm.yml` after a stop inside its write: the model reaches that state, and no property covers it.
