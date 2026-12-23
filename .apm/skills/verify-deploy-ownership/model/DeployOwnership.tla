-------------------------- MODULE DeployOwnership --------------------------
EXTENDS TLC

CONSTANTS Stops, Broken

VARIABLES kind, project, run, outcome, userFileLost

vars == <<kind, project, run, outcome, userFileLost>>

Kinds == {"verbatim", "converted"}
Versions == {"v1", "v2"}
Packages == Versions \cup {"nothing"}
Disks == Versions \cup {"absent", "user", "cut off"}
Locks == Versions \cup {"no entry", "no path"}
Manifests == {"declared", "undeclared"}

ASSUME Stops \in {"never", "between steps", "anywhere"}

Idle == [at |-> "idle", op |-> "none", named |-> FALSE, force |-> FALSE,
         before |-> "no entry", record |-> "no entry"]

Bundle(p, r) == [project |-> p, run |-> r, lost |-> FALSE]

Wanted(b) == b.project.manifest = "declared" \/ b.run.named

Ships(b) == Wanted(b) /\ b.project.package # "nothing"

Placement(k, b) ==
  IF \/ b.project.disk = "absent"
     \/ b.run.before \in Versions
     \/ b.run.force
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

CleanUpFiles(b) ==
  LET stale == b.run.before \in Versions /\ b.run.record \notin Versions
      c == IF stale THEN RemoveRecorded(b) ELSE b
  IN [c EXCEPT !.run.record =
        CASE @ \in Versions -> @
          [] @ \notin Versions /\ stale /\ c.project.disk # "absent" -> b.run.before
          [] OTHER -> IF Wanted(b) THEN "no path" ELSE "no entry"]

RemoveUninstalled(b) == IF b.run.before \in Versions THEN RemoveRecorded(b) ELSE b

WriteLock(b) ==
  [b EXCEPT !.project.lock = b.run.record,
            !.project.owner = IF b.run.record \notin Versions /\ b.project.disk = "user"
                              THEN "user" ELSE @]

WriteManifest(b) ==
  [b EXCEPT !.project.manifest =
     CASE b.run.op = "uninstall" -> "undeclared"
       [] b.run.op = "install" /\ b.run.named /\ b.run.record # b.run.before -> "declared"
       [] OTHER -> @]

BeginInstall(p, named, force) ==
  Bundle(p, [at |-> "deploy files", op |-> "install", named |-> named,
             force |-> force, before |-> p.lock, record |-> "no entry"])

BeginUninstall(p) ==
  Bundle(p, [at |-> "write manifest", op |-> "uninstall", named |-> TRUE,
             force |-> FALSE, before |-> p.lock, record |-> "no entry"])

WholeInstall(k, p, named, force) ==
  WriteManifest(WriteLock(CleanUpFiles(DeployFiles(k, BeginInstall(p, named, force)))))

WholeUninstall(p) ==
  IF p.manifest = "undeclared" THEN Bundle(p, Idle)
  ELSE WriteLock(RemoveUninstalled(WriteManifest(BeginUninstall(p))))

Init ==
  /\ kind \in Kinds
  /\ project = [manifest |-> "undeclared", package |-> "v1", disk |-> "absent",
                lock |-> "no entry", owner |-> "nobody"]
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

UninstallWritesManifest ==
  At("uninstall", "write manifest") /\ Do(WriteManifest(Now), "remove files")

UninstallRemovesFiles ==
  At("uninstall", "remove files") /\ Do(RemoveUninstalled(Now), "remove modules")

UninstallRemovesModules ==
  At("uninstall", "remove modules") /\ Do(Now, "write lock")

UninstallWritesLock ==
  At("uninstall", "write lock") /\ Do(WriteLock(Now), "idle")

RunStopsBetweenSteps ==
  /\ Stops \in {"between steps", "anywhere"}
  /\ run.at # "idle"
  /\ run' = Idle
  /\ outcome' = "stopped"
  /\ UNCHANGED <<kind, project, userFileLost>>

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

UserCreatesFile ==
  /\ project.disk = "absent"
  /\ UserActs([project EXCEPT !.disk = "user",
                              !.owner = IF @ = "nobody" THEN "user" ELSE @])

UserEditsFile ==
  /\ project.disk \notin {"absent", "user"}
  /\ UserActs([project EXCEPT !.disk = "user",
                              !.owner = IF project.lock \notin Versions THEN "user" ELSE @])

UserDeletesFile ==
  /\ project.disk # "absent"
  /\ UserActs([project EXCEPT !.disk = "absent",
                              !.owner = IF project.lock \notin Versions \/ @ = "user"
                                        THEN "nobody" ELSE @])

UserEditsManifest ==
  \E m \in Manifests \ {project.manifest} : UserActs([project EXCEPT !.manifest = m])

PackageChanges ==
  \E c \in Packages \ {project.package} : UserActs([project EXCEPT !.package = c])

Next ==
  \/ StartInstall \/ StartUninstall
  \/ InstallDeploysFiles \/ InstallCleansUpFiles \/ InstallCleansUpMcp
  \/ InstallWritesLock \/ InstallWritesManifest
  \/ UninstallWritesManifest \/ UninstallRemovesFiles
  \/ UninstallRemovesModules \/ UninstallWritesLock
  \/ RunStopsBetweenSteps \/ RunStopsInsideDeployWrite \/ RunStopsInsideManifestWrite
  \/ UserCreatesFile \/ UserEditsFile \/ UserDeletesFile
  \/ UserEditsManifest \/ PackageChanges

Spec == Init /\ [][Next]_vars

TypeOK ==
  /\ kind \in Kinds
  /\ project \in [manifest : Manifests \cup {"cut off"}, package : Packages,
                  disk : Disks, lock : Locks, owner : {"nobody", "apm-go", "user"}]
  /\ outcome \in {"running", "finished", "said installed", "stopped"}
  /\ userFileLost \in BOOLEAN

UserFileKept == ~userFileLost

NothingAbandoned ==
  (/\ outcome \in {"finished", "said installed"}
   /\ project.owner = "apm-go"
   /\ project.disk \in Versions \cup {"cut off"})
  => project.lock = project.disk

InstalledIsDeclared ==
  outcome = "said installed" => project.manifest = "declared"

=============================================================================
