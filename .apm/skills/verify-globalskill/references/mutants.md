# Changes the suite was shown to fail on

Each row is a change that `../scripts/mutants.py` writes under the same name. `../SKILL.md`, "How to see it fail", says how to run one. A file with no directory is below `internal/globalskill/`.

| name | change | file | expected line |
|---|---|---|---|
| skip-ownership-guard | `authorize` allows every state (`\|\| true` after `LinkToSource`) | `projector/guard.go` | `Law 1` and `Law 3` |
| antigravity-allows-junction | antigravity's modes include `ModeJunction` | `projector/registry.go` | `Law 5` (Windows only; Linux makes no junction) |
| gc-deletes-active-rev | `keptRevs` does not keep `active_rev` | `gc.go` | `Law 6` |
| unchanged-also-commits | `run` commits a key whose result did not change (`if true` in place of `if changed`) | `reconciler.go`, `Apply` | `Law 1` (`wrote state.json <N> times`) |
| reinstall-reuses-old-object | `fresh := known[i] && ...`, so an install of a skill the config does not have reuses the ledger's object | `service.go`, `session.install` | `reference model` (`skill s0 has active v1 and revisions [1], the model expects v1001 and [1001]` after an uninstall and an install from the other source) |
| install-ignores-ledger-source | `fresh := !known[i]` | `service.go`, `session.install` | `reference model` (`skill s1 has active v1 and revisions [1], the model expects v1001 and [1001]` after an install from another source) |
| move-removes-old-first | the old entry is removed before the new place is written | `reconciler.go`, `project` | `reference model` |
| move-compares-strings-only | `samePath` in place of `projector.SameLocation` for the move test | `reconciler.go`, `project` | `Law 1` (a skills directory named through a link is taken for a move) |
| move-keeps-no-pending | the record of a move loses its `pending` before the old entry is removed | `reconciler.go`, `project` | `reference model` and `Law 1` |
| failed-projection-records-new-rev | a failed projection records the new `source_path` | `reconciler.go`, `project` | `Law 4` and `reference model` |
| fence-compares-only-the-parent | `Fence.Check` compares the path and its parent as written, not each place of the trail | `projector/locate.go` | `Law 4` (a directory is made in the store) |
| fence-without-pending | `entries()` leaves out the `pending` | `reconciler.go` | `Law 3` |
| fence-without-local-link-sources | `fence` returns no `Sources` | `reconciler.go` | `Law 3` (the `local-link` source changed) |
| forced-move-back-drops-pending-first | a run with `force` removes the `pending` before it writes the record's own place | `reconciler.go`, `project` | `whole skill on disk` after `incomplete-copy-forced` with the goal `main` |
| forced-pending-place-retires-record-first | a run with `force` removes the record's entry before it writes the `pending`'s place, unless that place is empty or the `pending` lost its `source_hash` | `reconciler.go`, `project` | `whole skill on disk` after `incomplete-copy-forced` with the goal `pending` |
| forced-third-place-drops-whole-pending | a run with `force` to a third place removes the `pending` whatever the two entries hold (`if false && force`) | `reconciler.go`, `project` | `whole skill on disk` after `incomplete-copy-forced` with the goal `third` |
| move-drops-pending-before-check | a `pending` at a third place is removed before `Driver.Check` of the new place | `reconciler.go`, `project` | `reference model` |
| unrelated-resolve-failure-blocks-all | an entry that cannot be resolved fails `zones` | `projector/locate.go` | `Law 1` after `unrelated-record-loops` |
| unreadable-is-a-takeover | a content check that cannot read the copy refuses it (`*ConflictError`) in place of `*UnreadableError` | `projector/guard.go` | `reference model` after `content-unreadable` (the record is dropped) |
| record-after-write | `req.BeforeSwap = nil`, so the claim is saved only after the swap | `reconciler.go`, `project` | `reference model` after `state-save-failure` (the entry on disk has no record) |
| remove-skips-pending | `remove` does not remove the `pending` (`if false && rec.Pending != nil`) | `reconciler.go`, `remove` | `reference model` (the `pending` entry stays after a disable or an uninstall) |
| rollback-ignores-rev | `rollbackTarget(id, sk, "")` | `service.go`, `Rollback` | `reference model` (a rollback to an explicit revision) |
| load-fails-on-missing-hash | `Load` refuses the whole `state.json` for one copy record with no `source_hash` | `state_store.go` | `reference model` after `drop-copy-source-hash` |
| hashless-copy-is-ours | `Apply` does not skip an unproven record, and `recordedPolicy` gives it `UserConfirmed` | `reconciler.go`, `Apply` and `recordedPolicy` | `Law 3` after `drop-copy-source-hash` |
| fence-ignores-extended-prefix | `walk` keeps the `\\?\` prefix and `Fence.Check` compares text alone | `projector/locate.go`, `place.go` | `Law 2` or `Law 4`, whichever the seed reaches first, after `skills-dir-under-a-reserved-place` spelled with `\\?\` (Windows only) |
| absent-pending-retires-first | an empty `pending` place does not stop the removal of the old entry before the new one is written | `reconciler.go`, `project` | `reference model` (`while writes on <target> fail`) after `pending-place-emptied` |
| pending-promoted-without-hash | a `pending` that lost its `source_hash` becomes the record (`project`, `settlePending` and `onlyPending` do not ask `unproven`), so the old entry is removed before `state.json` refuses the record | `reconciler.go` | `reference model` after `drop-copy-source-hash` with `--force` |
| save-trusts-status | `validate` takes a hashless copy on any record whose status says unproven | `state_store.go` | `TestRegression_A2R2_SaveKeepsOnlyTheHashlessRecordsItLoaded` |
| reuse-ignores-version | `needsObject` reuses the active revision whatever the `version` | `service.go` | `TestRegression_A2R2_AnInstallReusesNoRevisionOutsideTheVersion` |
| enable-ignores-version | `Enable` does not call `activeVersionError` before it writes `config.yaml` | `service.go`, `Enable` | `TestRegression_A2R3_AnEnableOutsideTheVersionChangesNoFile` |
| reconcile-ignores-version | `source` does not call `versionError` (`if false && r.chosen[id] != s.ActiveRev`) | `reconciler.go`, `source` | `TestRegression_A2R3_EveryDeployPathKeepsTheVersion/add` |
| doctor-fix-ignores-version | `--fix` reconciles a key with a `version-mismatch` finding | `doctor.go`, `Doctor` | `TestRegression_A2R3_EveryDeployPathKeepsTheVersion/doctor` |
| unproven-shallow-copy | `Load` keeps the degraded record itself, its `pending` shared with the state | `state_store.go`, `decodeState` | `TestRegression_A2R3_SaveComparesTheWholeLoadedRecord` |
| unproven-main-partial | `loadedWithoutHash` compares the place, source and mode of the main record alone | `state_store.go`, `loadedWithoutHash` | `TestRegression_A2R3_SaveComparesTheWholeLoadedRecord` |
| policy-skills-overrides-exclude | `Assigned` takes `exclude` out of the groups alone, so `skills` wins over it | `policy.go`, `Assigned` | `Law 7` (the set test; a config that holds a skill in both does not validate, so no history has one) |
| policy-ignores-disabled-target | `Desired` does not look at `enabled` of the target (`if false`) | `policy.go`, `Desired` | `Law 7` |
| handover-forgets-direct-cleanup | `EnableGroup` hands nothing over, so the skills of the group stay in the target's `skills` | `group_service.go`, `EnableGroup` | `Law 8` |
| group-add-handover-touches-unnamed-skill | `addMembers` hands over every member of the group, not the added ones | `group_service.go`, `addMembers` | `Law 8` |
| disable-checks-desired-instead-of-assigned | `disableOn` asks `Desired` whether there is anything to disable | `service.go`, `disableOn` | `Law 9` |
| enable-duplicates-into-target-skills | `enableOn` adds the skill to `skills` also when a group gives it | `service.go`, `enableOn` | `Law 9` |
| group-reconcile-uses-before-after-diff | `EnableGroup` reconciles the keys whose `Desired` changed, not the ones it names | `group_service.go`, `EnableGroup` | `Law 10` (a rerun, and a rerun with `--force`, does not converge) |
| group-force-uses-target-wide-scope | `EnableGroup` reconciles `Scope{Targets: ...}` with `force` | `group_service.go`, `EnableGroup` | `Law 10` (a user's directory of another skill is gone) |
| force-applied-to-non-desired | `reconcileNamed` gives `force` to the keys that are not to be deployed | `service.go`, `reconcileNamed` | `Law 10` (and `TestForce_LeavesWhatIsNotToBeDeployed`) |
| group-force-reaches-other-targets | a `force` that deploys something covers the same skills on every target | `service.go`, `reconcileNamed` | `Law 10` (a user's directory on a target that does not have the group is gone; each of the three histories `the user's directories in and out of the scope of ...` finds it) |
| uninstall-leaks-group-membership | `Uninstall` leaves the skill in `groups.<g>.skills` | `service.go`, `Uninstall` | `Law 11` (the config does not validate, so the uninstall fails) |
| uninstall-leaks-target-exclude | `Uninstall` leaves the skill in `targets.<t>.exclude` | `service.go`, `Uninstall` | `Law 11` (the same) |
| batch-install-partial-commit-on-conflict | when a skill of a batch is installed from another source, the skills before it are written to `config.yaml` first | `service.go`, `session.install` | `Law 12` (`12.1 the refused batch-install ... changed config.yaml`) |
| batch-install-fetches-per-skill | `Install` opens the package again for each skill after the first | `service.go`, `Install` | `Law 12` (`12.3 ... fetched <N> times`) |
| batch-install-ignores-unknown-skill | `pick` skips an unknown `--skill` value and installs the others | `install_select.go`, `pick` | `Law 12` (`12.1 ... installed, it has to be refused (unknown)`) |
| batch-install-force-touches-unrelated | a batch reconciles `Scope{Targets: ...}` with `force`, not the keys it names | `service.go`, `session.install` | `Law 12` (`12.4 ... replaced the user's entry`) |
| batch-install-allows-name-with-multi-skill | `global install` takes `--name` with more than one `--skill` | `cmd/apm-go/global_install.go`, `runGlobalInstall` | `Law 12` in `TestGlobalInstallSkill_UsageErrorsComeFirst` (`12.1 --name with several --skill has to be a usage error before the fetch`) |
| batch-install-keeps-stored-objects | a batch whose later skill fails to store keeps the objects the call stored before it | `service.go`, `session.install` | `TestInstall_AFailedStoreTakesBackTheObjectsOfTheCall` (`objects/ holds ...`) |
| local-copy-stores-from-the-live-tree | a `local-copy` skill is stored from the package directory as it is at the store, not from the copy made through the package root | `service.go`, `openedPackage.items` and `session.fetch` | `TestInstall_LocalCopyStoresOnlyWhatIsInThePackage` and `TestUpgrade_LocalCopyStoresOnlyWhatIsInThePackage` (`... holds "outside"`) |
| empty-name-is-no-name | `global install --name=` counts as no `--name` | `cmd/apm-go/global_install.go`, `runGlobalInstall` | `Law 12` in `TestGlobalInstallSkill_UsageErrorsComeFirst` (`12.1 --name with several --skill ...`) |
| group-target-empty-is-no-target | `global install --group g --target=` takes the empty `--target` for none | `cmd/apm-go/global_install.go`, `globalInstallCmd` | `TestGlobalInstallSkill_UsageErrorsComeFirst` (`--group and --target cannot be used together; ...`) |
| scratch-cleanup-error-dropped | a scratch directory of `Install` that cannot be removed gives no warning | `service.go`, `openedPackage.close` | `TestInstall_AScratchThatStaysIsAWarning` |
| root-namesake-is-plain-ambiguity | `--skill X` beside a root skill `X` and a directory `X/` prints the ambiguity of §10.10 with the example `--skill X` | `install_select.go`, `errAmbiguous` | `TestSkillSelection_Pick` and `TestGlobalInstallSkill_DefaultsAndSelectionErrors` (`the root and its namesake directory`) |
| object-check-trusts-the-name | `Check` takes an object for whole whatever its digest | `object_check.go`, `Check` | `reference model` and `TestDamagedObject_*` |
| any-added-file-is-left-by-use | `Check` also takes an object for whole when leaving out any one entry gives its digest | `object_check.go`, `Check` | `reference model` (a rollback to a revision with an added file succeeds) and `TestDamagedObject_*` |
| left-by-use-ignores-the-type | a `__pycache__` that is a file and a `.DS_Store` that is a directory count as left by use | `object_check.go`, `leftByUse` | `TestDamagedObject_*`, the cases of another type |
| unreadable-object-is-modified | an object whose content cannot be read is reported and replaced as a modified one | `object_check.go`, `Check` | `TestDamagedObject_UnreadableContentIsNotJudgedAndNotReplaced` |
| ingest-keeps-a-damaged-object | `commit` keeps an object with other content and reports success | `object_store.go`, `commit` | `Law 4` and `TestDamagedObject_*` |
| doctor-fix-deletes-kept-content | `leftovers` takes a staging directory with an `old` in it as a leftover, so `--fix` deletes what the user wrote | `doctor.go`, `leftovers` | `TestDoctor_KeepsTheContentOfAReplaceThatDidNotFinish` |
| finished-replace-looks-unfinished | `replace` leaves the old content named `old` once the new one is in place | `object_store.go`, `replace` | `TestDoctor_KeepsTheContentOfAReplaceThatDidNotFinish` (`the replace finished and its cleanup failed`) |
| replace-deletes-before-it-has-the-new | `replace` deletes the old content before the new one is in place | `object_store.go`, `replace` | `TestObjectStore_ReplaceKeepsAWholeOrTheOldObjectWhenARenameFails` |
| install-reuses-a-damaged-object | `needsObject` asks only whether the active object is there | `service.go`, `needsObject` | `Law 4` and `TestDamagedObject_*` |
| reconcile-deploys-a-damaged-object | `source` gives a modified object to the driver | `reconciler.go`, `source` | `Law 1`, `reference model` and `TestDamagedObject_*` |
| rollback-takes-a-damaged-object | `rollbackTarget` takes a modified revision | `service.go`, `rollbackTarget` | `reference model` (`rollback <skill> returned error <nil>, the model expects an error: true`) |
| doctor-hides-a-damaged-object | doctor reports no `modified-object` | `doctor.go`, `damagedObjects` | `Law 4` (`reports the damaged objects ...`) |
| doctor-checks-only-the-active-object | doctor does not check an older revision a projection still uses | `doctor.go`, `deployedRevs` | `Law 4` (`reports the damaged objects map[], want ...`) and `TestDamagedObject_DoctorChecksAnOlderRevisionAProjectionStillUses` |
| undo-takes-back-an-object-that-was-there | the undo of a failed install removes an object whose content it put back | `install_undo.go`, `add` | `TestDamagedObject_AFailedInstallKeepsTheContentItPutBack` and `TestInvariant_UndoAndUninstallKeepObjectsThatExisted` |
| whole-trusts-a-damaged-object | `whole` compares an entry with the files of an object that was modified | `reconciler.go`, `whole` | `TestReconciler_WholeDoesNotTrustADamagedObject` |
| object-check-stops-at-a-link | a link in an object hides a file that cannot be read, so the object is replaced | `projector/stored_tree.go`, `MatchStoredTree` | `TestDamagedObject_UnreadableContentIsNeverReplacedWhateverElseChanged` |
| object-check-follows-a-link | a link to the same content passes for the file or the directory it stands for | `projector/stored_tree.go`, `read` | `TestDamagedObject_ALinkToTheSameContentIsDamage`, and `Law 4` where the machine can make a symlink |
| doctor-checks-the-old-content-of-a-local-link | doctor checks the active revision of a skill whose source is now `local-link` | `doctor.go`, `damagedObjects` | `TestDamagedObject_ASkillThatNowFollowsItsDirectory` |
| doctor-fix-leaves-the-records-of-damaged-content | `doctor --fix` leaves a deployment of damaged content as `ok` | `object_records.go`, `fixObjectRecords` | `reference model` and `TestDoctorFix_*` |
| doctor-fix-marks-what-the-user-took-over | `doctor --fix` also marks a record whose place the user took over | `object_records.go`, `markObject` | `TestDoctorFix_MarksOnlyWhatStillUsesTheDamagedContent` |
| install-keeps-the-error-of-the-other-targets | an install that puts content back leaves the records of the targets it does not name in `error` | `object_records.go`, `refreshOthers` | `reference model` and `TestInstall_Refreshes*` |
| install-heals-an-unfinished-move | an install that puts content back sets the record of another target to `ok` although it still has a `pending` | `object_records.go`, `clearObject` | `Law 10` and `reference model` (the fixed history `an unfinished move over damaged stored content, ...`) |
| install-refreshes-only-the-named-targets | an install that puts content back does not name the other links to it | `object_records.go`, `refreshOthers` | `TestInstall_Refreshes*` |
| install-calls-a-copy-refreshed | a copy deploy on another target counts as refreshed | `object_records.go`, `refreshOthers` | `TestInstall_RefreshesEachDeploymentOfTheContentItPutBack` |
