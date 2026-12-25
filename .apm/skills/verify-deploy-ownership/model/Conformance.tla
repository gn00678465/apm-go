---------------------------- MODULE Conformance ----------------------------
EXTENDS DeployOwnership, Sequences

Row(k, op, named, force, p, q) ==
  PrintT("ROW|" \o k \o "|" \o op \o "|" \o ToString(named) \o "|" \o ToString(force)
         \o "|" \o p.manifest \o "|" \o p.package \o "|" \o p.disk \o "|" \o p.lock
         \o "|" \o q.manifest \o "|" \o q.disk \o "|" \o q.lock)

Projects == [manifest : Manifests, package : Packages, disk : Disks, lock : Locks,
             owner : {"apm-go"}, bundle : {"nothing"}, bundled : {"none"}]

ASSUME \A k \in Kinds, p \in Projects :
  /\ \A named, force \in BOOLEAN :
       Row(k, "install", named, force, p, WholeInstall(k, p, named, force).project)
  /\ Row(k, "uninstall", TRUE, FALSE, p, WholeUninstall(p).project)
  /\ Row(k, "install --frozen", FALSE, FALSE, p, FrozenInstall(p))
  /\ \A named \in BOOLEAN :
       Row(k, "install, MCP cleanup fails", named, FALSE, p, InstallWithFailedMcpCleanup(k, p, named).project)

=============================================================================
