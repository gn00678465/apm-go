---
name: verify-deploy-ownership
description: Check a change to the write order or the ownership rules of project install, install of a local bundle, update and uninstall (deployed files, apm.lock.yaml, apm.yml) against a TLA+ model, and check that apm-go still behaves as the model says. Use before handing over a change to deployAndFinalize, installRun.finish, applyUninstallPlan, the stale and orphan cleanup, internal/deploy/unmanaged.go, RemoveDeployedFiles, or runLocalBundleInstall and internal/localbundle, or when a run that stopped halfway left files, the lock and apm.yml in disagreement.
---

# Verify deploy ownership

`apm.lock.yaml` is the only record of which files in a user's project apm-go wrote. `install`, `update` and `uninstall` change the deployed files, the lock and `apm.yml` one after the other, and a run can stop between two of them. The next run then reads a record that does not match the disk. If it trusts the record, it writes over a file of the user's. If the record is missing, it takes its own file for one of the user's.

This skill holds a TLA+ model of that order for one deployed path that a package and a local bundle can both ship, and a check that the real binary does what the model says. For what a command prints, use `verify-apm-go`. For `apm-go global`, use `verify-globalskill`.

## When to run it

Run it when a change touches a function in "What the model covers". To see whether that code changed since the model was last confirmed (the commit that last changed the "Confirmed against the code on" line below):

```sh
git log --oneline "$(git log -1 --format=%H -G'^Confirmed against the code on' -- .apm/skills/verify-deploy-ownership/SKILL.md)"..HEAD -- cmd/apm-go/install.go cmd/apm-go/install_bundle.go cmd/apm-go/install_report.go cmd/apm-go/install_stale_cleanup.go cmd/apm-go/install_summary.go cmd/apm-go/install_frozen_deploy.go cmd/apm-go/deploy_record.go cmd/apm-go/mcp_stale.go cmd/apm-go/project_writes.go cmd/apm-go/uninstall.go cmd/apm-go/uninstall_writes.go cmd/apm-go/update.go internal/deploy/deploy.go internal/deploy/unmanaged.go internal/deploy/uninstall.go internal/deploy/line_endings.go internal/deploy/codex_agent.go internal/deploy/mcp_add.go internal/deploy/write_error.go cmd/apm-go/write_failures.go cmd/apm-go/mcp_lock.go internal/localbundle/integrate.go internal/localbundle/place.go internal/lockfile/deployments.go internal/lockfile/parse.go internal/lockfile/write.go internal/rootfs/rootwriter.go
```

## The command

From the repository root:

```sh
python .apm/skills/verify-deploy-ownership/scripts/check.py
```

It needs Python 3.10 or later, Go, and Java 11 or later (on `PATH`, in `JAVA`, or as `java@21` in mise). The first run downloads TLC 1.7.4 into `~/.cache/apm-go-verify/` and checks its sha256. It builds the working tree; `--binary FILE` checks another build. It takes about two minutes and runs four checks:

1. **Model.** TLC goes through every order of steps, stops and user actions, and checks the properties. The checks whose name starts with `bundle-` add `install <bundle>` and the versions of the bundle. Eleven variants of the model, each with one rule of the code taken out, must break a property.
2. **Conformance.** The model prints where `install`, `install ./dep`, both with `--force`, `uninstall ./dep`, `install --frozen`, and `install` and `install ./dep` with an MCP config file that cannot be cleaned up end from each of 120 starting states, for two kinds of file. The script runs apm-go for each of these 1920 combinations, and compares the exit code, the file, the lock and `apm.yml`.
3. **Bundle conformance.** The model prints where these end: `install`, `update`, `install ./dep`, `uninstall ./dep` and `install --frozen` from each state whose lock gives the path to a bundle, and `install <bundle>`, with and without `--force`, from each state of the file and the lock. The script runs apm-go for each of these 2352 combinations, and for 320 more with an MCP server of the same name in the config file of claude and of codex, where `install` and `install --force` run too.
4. **Order.** The script reads the real order of the writes of an install, an orphan cleanup and an uninstall, from inotify on Linux and from the file times elsewhere.

Exit code 0 means every line is `ok`. A known finding (below) counts as `ok` while it is still there, and as `FAIL` once it is gone. The logs, the TLC configs and `conformance-differences.txt` are in the directory of the last line, below `.scratch/verify-deploy-ownership/`.

## The properties

| Property | Promise | Harm when it breaks |
|---|---|---|
| `UserFileKept` | apm-go never deletes text the user wrote, and never writes over a file of the user's without `--force`. | The user loses work, with no warning. |
| `NothingAbandoned` | After a run that finished, the lock records each file that apm-go wrote and that is still there. | `install` no longer updates the file and `uninstall` leaves it. |
| `OneOwner` | The lock gives a path to a package or to a bundle, never to both. | A frozen install fails, or an uninstall removes the other one's file. |
| `BundleFilesStay` | An `install` or `uninstall` of something that does not ship the path leaves a bundle's file and its record as they are. | The bundle's files disappear with the next `install`. |
| `InstalledIsDeclared` | After `install <pkg>` says it installed the package, `apm.yml` declares it. | The next `install` removes the package's files. |

Whose file it is follows the ruling in PRODUCT.md, "Files the user put where a primitive deploys" (issue #144): a path the lock records is apm-go's, so an install of a package or of the project writes over the user's edit of it. `install <bundle>` does not, outside a skill's directory: it keeps an edited agent, command, hook or instruction of a bundle too, and only `--force` writes over it. The directory of a deployed skill is apm-go's: `install`, `update` and `install <bundle>` write over a file of the user's there when the skill has a file of that name. A file the user makes at a path that apm-go never wrote, or that apm-go has emptied, is the user's.

## How a run stops

The model has two classes of stop, and the output names the class of each line:

- **`a-step-fails-and-the-lock-is-written`**: a step reports a failure, and the lock can be written. A failed `install` or `update` records what it deployed before it ends with exit 1, and a failed `uninstall` is finished by the same command. All the properties hold, and a bundle install that fails halfway records what it wrote.
- **`lock-write-fails-or-killed-...`**: the write of the lock fails, or the run is killed or the power goes, at any step. `InstalledIsDeclared`, `OneOwner` and `BundleFilesStay` hold; the other two are the known findings below. `killed-inside-a-write` adds a kill in the middle of one write.

## Known findings

These are the limits of apm-go on the date the model was last confirmed (see "What the model covers"). Both need two things: the lock was not written, and something changed before the command was run again. Without the second, the same command finishes the work. When one is fixed, the check fails: update the model, change `KNOWN` to `HOLDS` in `CHECKS`, and remove the entry here.

1. **`UserFileKept`, after an uninstall that did not write the lock.** `uninstall` has removed the file, and the lock still records its path. **Before the user runs `uninstall` again, they put a file of their own at that path.** The next `install` writes over it and says nothing. The error line of a failed lock write says to retry the same `uninstall` command, which takes the path out of the lock and leaves the user's file.
2. **`NothingAbandoned`, after an install that did not write the lock.** `install <pkg>` has written the file, and no lock records it. **Before the next `install`, the package changed, or the write was cut off, or the file is one an install never adopts (a copilot hook).** The next `install` ends with exit 0 and `1 file skipped -- local files exist, not managed by APM`. `install --force` takes the file over. A copied or converted file (`.codex/agents/*.toml`, a command) of a package that did not change is adopted when its bytes match what the deploy would write, and nothing is left behind. `install <bundle>` is the same: the same bundle adopts its file, and another version of it keeps the file with a warning until `--force`.

## Reading a failure

- **`model runs-that-finish` or a `broken-` line fails.** You changed the model. Give `model/DeployOwnership.tla` and the `.cfg` of that check, from the output directory, to the pstack `/statechart` skill. It tells the shortest path to the violation in plain words. The line under the result names the same steps.
- **`conformance` fails.** apm-go ends somewhere else than the model says. Each line gives the starting state, the command, the model's answer and apm-go's, as (`apm.yml`, file, lock). Put a project in that state by hand and run the command.
  - The new result breaks a property: it is a bug. Fix the code.
  - The new result is what the change is for: change the model (next section).
  - Neither, and the code did not change: the model is wrong. Correct it from the code.
- **`order` fails.** The writes of a run changed places. Put the steps of the model in the new order first, then run the check: the model says whether the new order is safe.
- **A known finding no longer breaks its property.** See "Known findings".

Do not remove a property, a starting state, a step or a kind of stop to make a line pass.

## When the change is meant

1. Change the operator of the model that the table below names. A step of the model is one write of the code: split a step when the code now does two.
2. Run the command until every line is `ok`.
3. For a new rule, add a variant to the operator (`Broken = "..."`) that leaves the rule out, and a `CAUGHT` line in `CHECKS` that shows a property breaks without it.
4. Update "What the model covers", and change the date there.

## What the model covers

Confirmed against the code on 2026-12-27. Change this date only after you compared each row with the current code and the command passed there, and commit it after that code: the command in "When to run it" counts from the commit that last changed this line.

| Model | Code |
|---|---|
| `Placement`, `DeployFiles` | `unmanagedGuard.file` and `note` in `internal/deploy/unmanaged.go`; `lockManaged`, `managedPaths` in `cmd/apm-go/install_summary.go`; the write in `writeDeployed`, `internal/deploy/write_error.go` |
| `RemoveRecorded` | `RemoveDeployedFiles` in `internal/deploy/uninstall.go` |
| `CleanUpFiles` | `cleanStaleDeployedFiles`, `cleanOrphanedDeployedFiles` in `cmd/apm-go/install_stale_cleanup.go`, and the merge (step 6b) in `deployAndFinalize`, `cmd/apm-go/install.go` |
| `InstallCleansUpMcp` | `cleanStaleMCPServers` in `cmd/apm-go/mcp_stale.go`: here only a step that can fail |
| `AfterFailure`, `InstallWithFailedMcpCleanup` | `DeployResult.Unfinished`, `WriteErrors` and `FailedBuckets` in `internal/deploy/deploy.go`; `writeFailuresError` in `cmd/apm-go/write_failures.go`; `unfinished` in `deployAndFinalize` and `installRun.finish`, which write the lock and then return the error |
| `WriteLock` | `writeLockfileBytes` in `cmd/apm-go/install_report.go`, one rename; `writeUninstallLockfile` in `cmd/apm-go/uninstall.go` |
| `WriteManifest` | `manifestToWrite` and `writeProjectManifest` in `cmd/apm-go/project_writes.go`; `uninstalledManifest` in `cmd/apm-go/uninstall_writes.go` |
| `FrozenInstall` | `planFrozenDeploy` and `frozenDeployPlan.run` in `cmd/apm-go/install_frozen_deploy.go`; `errMissingBundleFiles` in `cmd/apm-go/install_bundle.go` |
| `PlaceBundleFile` | `Options.place` in `internal/localbundle/place.go`, for a file outside a skill's directory; `deployBundleFile` in `internal/localbundle/integrate.go`; `bundleOptions` in `cmd/apm-go/install_bundle.go` |
| `RecordBundleFile`, `WriteBundleLock` | `recordBundleFiles` and `dropMissingBundleRecords` in `cmd/apm-go/install_bundle.go`; `persistLocalBundleDeployment` in `cmd/apm-go/install.go` |
| `AfterBundleFailure` | `IntegrateResult.Unfinished` in `internal/localbundle/integrate.go`; `runLocalBundleInstall` in `cmd/apm-go/install.go`, which writes the lock and then returns the error |
| `bundled` in `WriteLock` | `carryBundleFiles` in `cmd/apm-go/install_bundle.go`, called by `cleanStaleDeployments` and `mergeOldRecords` in `cmd/apm-go/deploy_record.go`; `LocalBundleFiles` in `internal/lockfile` |
| `ServerAfterInstall`, `ServerAfterBundle` | `planMCP`, `DeployMCPServers` and `AddMCPServers` in `internal/deploy/mcp_add.go`; `recordedMCP` in `cmd/apm-go/mcp_lock.go`; `RemoveStaleMCPServers` in `internal/deploy/mcp_remove.go` |
| the order of the `Install...` steps | `deployAndFinalize`, then `installRun.finish` |
| the order of the `Uninstall...` steps | `applyUninstallPlan`; `removeUninstallModuleDirs`, whose failure is a warning |
| `StepFails` | each `return err` between two writes, but for the write of the lock; a deployed file that cannot be written (`writeDeployed` in `internal/deploy/write_error.go`), after which the run writes the lock and ends with exit 1 |
| `LockWriteFailsOrRunIsKilled` | `writeLockfileBytes` returns an error; a kill, a loss of power |
| `RunStopsInsideDeployWrite`, `RunStopsInsideManifestWrite` | a kill inside `os.WriteFile`, which empties the file and then writes it. `apm.yml` goes through a temporary file and a rename, so the model stops there in more places than the code can |

Bounds: one path, one package that ships version 1, version 2 or no file at that path, one bundle with three versions of the same kind, any number of runs, stops and user actions. The states are finite, so TLC goes through all of them.

Not covered:

- Two packages that ship the same path, a skill's directory, hooks and the MCP config files of a package install (files that several packages share), and an antigravity or claude rule, which an install writes over by rule.
- A user, or a second apm-go, that changes the project while a run is going on. apm-go takes no lock in a project.
- A skill's directory, where a file of the user's is written over by rule, a lock that gives one path to a package and to a bundle, and the instructions a bundle puts below `apm_modules/`. `cmd/apm-go/install_bundle*_test.go` and the property tests of `internal/lockfile` hold these.
- A server that is in the config file of one target and is recorded for another one. `cmd/apm-go/mcp_user_servers*_test.go` hold these.
- `update`, which ends in `deployAndFinalize` without `installRun.finish`: its order is the same. Only the bundle conformance check runs it.
- `install --frozen` in the properties: it writes no lock and no `apm.yml`, so only the conformance check runs it.
- A directory below `apm_modules/` that a stopped `uninstall` left behind. It is a cache, and no property covers it.
- A file of the user's that has the same text as the package's. apm-go adopts it by rule.
- A user who deletes `apm.lock.yaml`. PRODUCT.md says what an install does then.
- A cut-off `apm.yml` after a stop inside its write: the model reaches that state, and no property covers it.
