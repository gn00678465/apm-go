------------------------- MODULE BundleConformance -------------------------
EXTENDS DeployOwnership, Sequences

Row(k, op, p, q) ==
  PrintT("ROW|" \o k \o "|" \o op \o "|" \o p.manifest \o "|" \o p.package \o "|" \o p.bundle
         \o "|" \o p.disk \o "|" \o p.lock \o "|" \o p.bundled
         \o "|" \o q.manifest \o "|" \o q.disk \o "|" \o q.lock \o "|" \o q.bundled)

NoVersions == {"no entry", "no path"}

AfterABundle == [manifest : Manifests, package : Packages, disk : Disks, lock : NoVersions,
                 owner : {"apm-go"}, bundle : {"nothing"}, bundled : Bundles]

BeforeABundle ==
  {p \in [manifest : {"declared"}, package : {"v1"}, disk : Disks, lock : Locks, owner : {"apm-go"},
          bundle : Bundles \cup {"nothing"}, bundled : Bundles \cup {"none"}] :
     p.lock \notin Versions \/ p.bundled = "none"}

ASSUME \A k \in Kinds, p \in AfterABundle :
  /\ Row(k, "install", p, WholeInstall(k, p, FALSE, FALSE).project)
  /\ Row(k, "update", p, WholeInstall(k, p, FALSE, FALSE).project)
  /\ Row(k, "install ./dep", p, WholeInstall(k, p, TRUE, FALSE).project)
  /\ Row(k, "uninstall ./dep", p, WholeUninstall(p).project)
  /\ Row(k, "install --frozen", p, FrozenInstall(p))

ASSUME \A k \in Kinds, p \in BeforeABundle :
  /\ Row(k, "install BUNDLE", p, WholeBundleInstall(p, FALSE).project)
  /\ Row(k, "install BUNDLE --force", p, WholeBundleInstall(p, TRUE).project)

Servers == {"absent", "user", "declared", "b1", "b2"}

ServerAfterInstall(declared, recorded, force, server) ==
  CASE declared /\ (recorded \/ force \/ server = "absent") -> "declared"
    [] ~declared /\ recorded -> "absent"
    [] OTHER -> server

ServerAfterBundle(bundle, force, server) ==
  IF bundle # "refused" /\ (server = "absent" \/ force) THEN bundle ELSE server

ASSUME \A server \in Servers \ {"absent"}, bundle \in Bundles \cup {"refused"} :
  ServerAfterBundle(bundle, FALSE, server) = server

ServerRow(op, declared, recorded, bundle, server, after) ==
  PrintT("SERVER|" \o op \o "|" \o ToString(declared) \o "|" \o ToString(recorded)
         \o "|" \o bundle \o "|" \o server \o "|" \o after)

ASSUME \A declared \in BOOLEAN, server \in Servers \ {"absent"} :
  ServerAfterInstall(declared, FALSE, FALSE, server) = server

ASSUME \A declared, recorded \in BOOLEAN, server \in Servers :
  /\ ServerRow("install", declared, recorded, "b1", server, ServerAfterInstall(declared, recorded, FALSE, server))
  /\ ServerRow("install --force", declared, recorded, "b1", server, ServerAfterInstall(declared, recorded, TRUE, server))
  /\ \A bundle \in Bundles \cup {"refused"} :
       /\ ServerRow("install BUNDLE", declared, recorded, bundle, server,
                    ServerAfterBundle(bundle, FALSE, server))
       /\ ServerRow("install BUNDLE --force", declared, recorded, bundle, server,
                    ServerAfterBundle(bundle, TRUE, server))

=============================================================================
