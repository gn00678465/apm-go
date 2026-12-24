-------------------------- MODULE DeployOwnership --------------------------
EXTENDS TLC

CONSTANTS Stops, Broken, WithBundle

VARIABLES kind, project, run, outcome, userFileLost

vars == <<kind, project, run, outcome, userFileLost>>

Kinds == {"verbatim", "converted"}
Versions == {"v1", "v2"}
Packages == Versions \cup {"nothing"}
Bundles == {"b1", "b2"}
Disks == Versions \cup {"absent", "user", "cut off"} \cup (IF WithBundle THEN Bundles ELSE {})
Locks == Versions \cup {"no entry", "no path"}
Manifests == {"declared", "undeclared"}

ASSUME Stops \in {"never", "a step fails", "the lock write fails or the run is killed", "anywhere"}

Idle == [at |-> "idle", op |-> "none", named |-> FALSE, force |-> FALSE,
         before |-> "no entry", record |-> "no entry"]

Bundle(p, r) == [project |-> p, run |-> r, lost |-> FALSE]

Wanted(b) == b.project.manifest = "declared" \/ b.run.named

Ships(b) == Wanted(b) /\ b.project.package # "nothing"

Placement(k, b) ==
  IF \/ b.project.disk = "absent"
     \/ b.run.before \in Versions
     \/ b.run.force
     \/ b.project.bundled \in Bundles
     \/ Broken = "placeFile always writes"
  THEN "write"
  ELSE IF k = "verbatim" /\ b.project.disk = b.project.package
       THEN "adopt"
       ELSE "skip"

Write(b, content) ==
  [b EXCEPT !.project.disk = content,
            !.project.owner = "apm-go",
            !.run.record = IF Broken = "install does not record what it writes"
                           THEN "no path" ELSE b.project.package,
            !.lost = b.project.owner = "user" /\ ~b.run.force]

DeployFiles(k, b) ==
  IF ~Ships(b) THEN b
  ELSE CASE Placement(k, b) = "write" -> Write(b, b.project.package)
         [] Placement(k, b) = "adopt" ->
              [b EXCEPT !.project.owner = "apm-go", !.run.record = b.project.disk]
         [] Placement(k, b) = "skip" -> b

HashMatches(b) == \/ b.project.disk = b.run.before
                  \/ Broken = "RemoveDeployedFiles skips the hash"

Remove(b) == [b EXCEPT !.project.disk = "absent",
                       !.project.owner = "nobody",
                       !.lost = b.project.disk = "user"]

RemoveRecorded(b) ==
  CASE b.project.disk = "absent" -> [b EXCEPT !.project.owner = "nobody"]
    [] b.project.disk # "absent" /\ HashMatches(b) -> Remove(b)
    [] OTHER -> b

TakeBundleFile(b) ==
  IF /\ Broken = "an install takes a bundle's file for a stale one"
     /\ b.project.bundled \in Bundles /\ b.run.record \notin Versions
  THEN [b EXCEPT !.project.bundled = "none",
                 !.project.disk = IF @ = b.project.bundled THEN "absent" ELSE @]
  ELSE b

CleanUpFiles(a) ==
  LET b == TakeBundleFile(a)
      stale == b.run.before \in Versions /\ b.run.record \notin Versions
      c == IF stale THEN RemoveRecorded(b) ELSE b
  IN [c EXCEPT !.run.record =
        CASE @ \in Versions -> @
          [] @ \notin Versions /\ stale /\ c.project.disk # "absent" -> b.run.before
          [] OTHER -> IF Wanted(b) THEN "no path" ELSE "no entry"]

RemoveUninstalled(b) == IF b.run.before \in Versions THEN RemoveRecorded(b) ELSE b

WriteLock(b) ==
  LET bundled == IF b.run.record \in Versions /\ Broken # "a path keeps two owners"
                 THEN "none" ELSE b.project.bundled
  IN [b EXCEPT !.project.lock = b.run.record,
               !.project.bundled = bundled,
               !.project.owner = IF /\ b.run.record \notin Versions /\ bundled = "none"
                                    /\ b.project.disk = "user"
                                 THEN "user" ELSE @]

KeepRecord(b) ==
  [b EXCEPT !.run.record =
     CASE @ \in Versions -> @
       [] @ \notin Versions /\ b.run.before \in Versions -> b.run.before
       [] OTHER -> IF Wanted(b) THEN "no path" ELSE "no entry"]

AfterFailure(b) ==
  CASE Broken = "a failed install does not write the lock" -> b
    [] b.run.op = "install" /\ b.run.at = "clean up files" -> WriteLock(KeepRecord(b))
    [] b.run.op = "install" /\ b.run.at = "clean up mcp" -> WriteLock(b)
    [] OTHER -> b

WriteManifest(b) ==
  [b EXCEPT !.project.manifest =
     CASE b.run.op = "uninstall" -> "undeclared"
       [] /\ b.run.op = "install" /\ b.run.named
          /\ b.run.record # b.run.before \/ Broken # "install leaves apm.yml when the lock is unchanged"
          -> "declared"
       [] OTHER -> @]

BeginInstall(p, named, force) ==
  Bundle(p, [at |-> "deploy files", op |-> "install", named |-> named,
             force |-> force, before |-> p.lock, record |-> "no entry"])

ManifestFirst == Broken = "uninstall writes apm.yml first"

BeginUninstall(p) ==
  Bundle(p, [at |-> IF ManifestFirst THEN "write manifest" ELSE "remove files", op |-> "uninstall", named |-> TRUE,
             force |-> FALSE, before |-> p.lock, record |-> "no entry"])

BeginBundleInstall(p, force) ==
  Bundle(p, [at |-> "place bundle file", op |-> "install bundle", named |-> FALSE,
             force |-> force, before |-> p.lock, record |-> "no entry"])

PlaceBundleFile(b) ==
  LET ships == b.project.bundle
      placed == [b EXCEPT !.project.disk = ships, !.project.owner = "apm-go", !.run.record = ships]
  IN CASE ships = "nothing" -> b
       [] b.project.disk = ships -> placed
       [] \/ b.project.disk \in {"absent", b.project.bundled}
          \/ b.run.force
          \/ Broken = "a bundle writes over what is there" ->
            [placed EXCEPT !.lost = b.project.disk = "user" /\ ~b.run.force]
       [] OTHER -> b

RecordBundleFile(b) ==
  IF b.run.record \in Bundles /\ Broken # "a bundle's file is not recorded"
  THEN [b EXCEPT !.project.bundled = b.run.record,
                 !.project.lock = IF @ \in Versions THEN "no path" ELSE @]
  ELSE b

WriteBundleLock(b) ==
  IF b.project.bundle = "nothing" /\ b.project.bundled \in Bundles /\ b.project.disk = "absent"
  THEN [b EXCEPT !.project.bundled = "none", !.project.owner = "nobody"]
  ELSE RecordBundleFile(b)

WholeBundleInstall(p, force) == WriteBundleLock(PlaceBundleFile(BeginBundleInstall(p, force)))

AfterBundleFailure(b) ==
  IF b.run.at = "place other files" /\ Broken # "a failed bundle install does not write the lock"
  THEN RecordBundleFile(b) ELSE b

WholeInstall(k, p, named, force) ==
  WriteManifest(WriteLock(CleanUpFiles(DeployFiles(k, BeginInstall(p, named, force)))))

InstallWithFailedMcpCleanup(k, p, named) ==
  AfterFailure([CleanUpFiles(DeployFiles(k, BeginInstall(p, named, FALSE))) EXCEPT !.run.at = "clean up mcp"])

FrozenInstall(p) ==
  IF p.manifest = "declared" /\ p.disk = "absent" /\ p.lock \in Versions /\ p.package = p.lock
  THEN [p EXCEPT !.disk = p.lock]
  ELSE p

WholeUninstall(p) ==
  IF p.manifest = "undeclared" THEN Bundle(p, Idle)
  ELSE WriteManifest(WriteLock(RemoveUninstalled(BeginUninstall(p))))

Init ==
  /\ kind \in Kinds
  /\ project = [manifest |-> "undeclared", package |-> "v1", disk |-> "absent",
                lock |-> "no entry", owner |-> "nobody",
                bundle |-> IF WithBundle THEN "b1" ELSE "nothing", bundled |-> "none"]
  /\ run = Idle
  /\ outcome = "finished"
  /\ userFileLost = FALSE

StartInstall ==
  /\ run.at = "idle"
  /\ project.manifest \in Manifests
  /\ \E named, force \in BOOLEAN : run' = BeginInstall(project, named, force).run
  /\ outcome' = "running"
  /\ UNCHANGED <<kind, project, userFileLost>>

StartUninstall ==
  /\ run.at = "idle"
  /\ project.manifest = "declared"
  /\ run' = BeginUninstall(project).run
  /\ outcome' = "running"
  /\ UNCHANGED <<kind, project, userFileLost>>

StartBundleInstall ==
  /\ WithBundle
  /\ run.at = "idle"
  /\ project.manifest \in Manifests
  /\ \E force \in BOOLEAN : run' = BeginBundleInstall(project, force).run
  /\ outcome' = "running"
  /\ UNCHANGED <<kind, project, userFileLost>>

At(op, at) == run.op = op /\ run.at = at

Do(b, next) ==
  /\ project' = b.project
  /\ run' = IF next = "idle" THEN Idle ELSE [b.run EXCEPT !.at = next]
  /\ outcome' = CASE next # "idle" -> outcome
                  [] next = "idle" /\ run.op = "install" /\ run.named -> "said installed"
                  [] OTHER -> "finished"
  /\ userFileLost' = (userFileLost \/ b.lost)
  /\ UNCHANGED kind

Now == Bundle(project, run)

InstallDeploysFiles ==
  At("install", "deploy files") /\ Do(DeployFiles(kind, Now), "clean up files")

InstallCleansUpFiles ==
  At("install", "clean up files") /\ Do(CleanUpFiles(Now), "clean up mcp")

InstallCleansUpMcp ==
  At("install", "clean up mcp") /\ Do(Now, "write lock")

InstallWritesLock ==
  At("install", "write lock") /\ Do(WriteLock(Now), "write manifest")

InstallWritesManifest ==
  At("install", "write manifest") /\ Do(WriteManifest(Now), "idle")

UninstallRemovesFiles ==
  /\ At("uninstall", "remove files")
  /\ Do(RemoveUninstalled(Now), IF ManifestFirst THEN "remove modules" ELSE "write lock")

UninstallWritesLock ==
  /\ At("uninstall", "write lock")
  /\ Do(WriteLock(Now), IF ManifestFirst THEN "idle" ELSE "write manifest")

UninstallWritesManifest ==
  /\ At("uninstall", "write manifest")
  /\ Do(WriteManifest(Now), IF ManifestFirst THEN "remove files" ELSE "remove modules")

UninstallRemovesModules ==
  /\ At("uninstall", "remove modules")
  /\ Do(Now, IF ManifestFirst THEN "write lock" ELSE "idle")

BundleInstallPlacesFile ==
  At("install bundle", "place bundle file") /\ Do(PlaceBundleFile(Now), "place other files")

BundleInstallPlacesOtherFiles ==
  At("install bundle", "place other files") /\ Do(Now, "write lock")

BundleInstallWritesLock ==
  At("install bundle", "write lock") /\ Do(WriteBundleLock(Now), "idle")

Stop(p) ==
  /\ project' = p
  /\ run' = Idle
  /\ outcome' = "stopped"
  /\ UNCHANGED <<kind, userFileLost>>

StepFails ==
  /\ Stops \in {"a step fails", "anywhere"}
  /\ run.at \notin {"idle", "write lock"}
  /\ Stop((IF run.op = "install bundle" THEN AfterBundleFailure(Now) ELSE AfterFailure(Now)).project)

LockWriteFailsOrRunIsKilled ==
  /\ Stops \in {"the lock write fails or the run is killed", "anywhere"}
  /\ run.at # "idle"
  /\ Stop(project)

RunStopsInsideDeployWrite ==
  /\ Stops = "anywhere"
  /\ run.op = "install" /\ run.at = "deploy files"
  /\ Ships(Now) /\ Placement(kind, Now) = "write"
  /\ project' = Write(Now, "cut off").project
  /\ userFileLost' = (userFileLost \/ Write(Now, "cut off").lost)
  /\ run' = Idle
  /\ outcome' = "stopped"
  /\ UNCHANGED kind

RunStopsInsideManifestWrite ==
  /\ Stops = "anywhere"
  /\ run.at = "write manifest" /\ run.named
  /\ project' = [project EXCEPT !.manifest = "cut off"]
  /\ run' = Idle
  /\ outcome' = "stopped"
  /\ UNCHANGED <<kind, userFileLost>>

UserActs(p) ==
  /\ run.at = "idle"
  /\ project' = p
  /\ outcome' = IF outcome = "said installed" THEN "finished" ELSE outcome
  /\ UNCHANGED <<kind, run, userFileLost>>

Recorded == project.lock \in Versions \/ project.bundled \in Bundles

UserCreatesFile ==
  /\ project.disk = "absent"
  /\ UserActs([project EXCEPT !.disk = "user",
                              !.owner = IF @ = "nobody" THEN "user" ELSE @])

UserEditsFile ==
  /\ project.disk \notin {"absent", "user"}
  /\ UserActs([project EXCEPT !.disk = "user",
                              !.owner = IF Recorded THEN @ ELSE "user"])

UserDeletesFile ==
  /\ project.disk # "absent"
  /\ UserActs([project EXCEPT !.disk = "absent",
                              !.owner = IF ~Recorded \/ @ = "user"
                                        THEN "nobody" ELSE @])

UserEditsManifest ==
  \E m \in Manifests \ {project.manifest} : UserActs([project EXCEPT !.manifest = m])

PackageChanges ==
  \E c \in Packages \ {project.package} : UserActs([project EXCEPT !.package = c])

BundleChanges ==
  /\ WithBundle
  /\ \E c \in (Bundles \cup {"nothing"}) \ {project.bundle} : UserActs([project EXCEPT !.bundle = c])

Next ==
  \/ StartInstall \/ StartUninstall \/ StartBundleInstall
  \/ BundleInstallPlacesFile \/ BundleInstallPlacesOtherFiles \/ BundleInstallWritesLock
  \/ InstallDeploysFiles \/ InstallCleansUpFiles \/ InstallCleansUpMcp
  \/ InstallWritesLock \/ InstallWritesManifest
  \/ UninstallRemovesFiles \/ UninstallWritesLock
  \/ UninstallWritesManifest \/ UninstallRemovesModules
  \/ StepFails \/ LockWriteFailsOrRunIsKilled
  \/ RunStopsInsideDeployWrite \/ RunStopsInsideManifestWrite
  \/ UserCreatesFile \/ UserEditsFile \/ UserDeletesFile
  \/ UserEditsManifest \/ PackageChanges \/ BundleChanges

Spec == Init /\ [][Next]_vars

TypeOK ==
  /\ kind \in Kinds
  /\ project \in [manifest : Manifests \cup {"cut off"}, package : Packages,
                  disk : Disks, lock : Locks, owner : {"nobody", "apm-go", "user"},
                  bundle : Bundles \cup {"nothing"}, bundled : Bundles \cup {"none"}]
  /\ outcome \in {"running", "finished", "said installed", "stopped"}
  /\ userFileLost \in BOOLEAN

UserFileKept == ~userFileLost

NothingAbandoned ==
  (/\ outcome \in {"finished", "said installed"}
   /\ project.owner = "apm-go"
   /\ project.disk \in Versions \cup Bundles \cup {"cut off"})
  => project.disk \in {project.lock, project.bundled}

OneOwner == project.lock \notin Versions \/ project.bundled = "none"

BundleFilesStay ==
  [][(/\ project.bundled \in Bundles
      /\ (run.op = "uninstall" \/ (run.op = "install" /\ ~Ships(Now))))
     => (/\ project'.disk = project.disk
         /\ project'.bundled = project.bundled)]_vars

InstalledIsDeclared ==
  outcome = "said installed" => project.manifest = "declared"

=============================================================================
