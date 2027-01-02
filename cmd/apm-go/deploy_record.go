package main

import (
	"maps"
	"sort"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func recordDeployed(newLock, prevLock *lockfile.Lockfile, deployed *deploy.DeployResult, only map[string]bool) {
	for i := range newLock.Dependencies {
		dep := &newLock.Dependencies[i]
		if dr, ok := deployed.PerDep[dep.UniqueKey()]; ok {
			files, hashes := dr.Files, dr.Hashes
			dep.DeployedFiles = withSkillDirs(files)
			dep.DeployedHashes = hashes
		}
	}
	if only != nil {
		kept := newLock.Dependencies[:0]
		for _, dep := range newLock.Dependencies {
			if only[dep.UniqueKey()] {
				kept = append(kept, dep)
			} else if prevLock != nil && prevLock.FindByKey(dep.UniqueKey()) != nil {
				entry := *prevLock.FindByKey(dep.UniqueKey())
				entry.DeployedFiles, entry.DeployedHashes = nil, nil
				kept = append(kept, entry)
			}
		}
		newLock.Dependencies = kept
	}
	if dr, ok := deployed.PerDep[""]; ok {
		files, hashes := dr.Files, dr.Hashes
		newLock.LocalDeployedFiles = withSkillDirs(files)
		newLock.LocalDeployedHashes = hashes
	}
}

func recordDeployedMCP(newLock, prevLock *lockfile.Lockfile, m *manifest.Manifest, deployed *deploy.DeployResult, targets []string, root string) map[string]map[string]bool {
	targetsByServer := make(map[string]map[string]bool, len(deployed.MCPProvenance))
	for _, p := range deployed.MCPProvenance {
		set, ok := targetsByServer[p.Server]
		if !ok {
			set = map[string]bool{}
			targetsByServer[p.Server] = set
			newLock.MCPServers = append(newLock.MCPServers, p.Server)
		}
		if p.Target != "" {
			set[p.Target] = true
		}
	}
	sort.Strings(newLock.MCPServers)
	recordMCPState(newLock, manifestMCPByName(m), deployed.DependencyMCP, targetsByServer)
	keepUnwrittenMCP(newLock, prevLock, deployed.DeclaredMCPServers, targets, root)
	if len(newLock.MCPServers) == 0 {
		newLock.MCPConfigs, newLock.MCPTargetServers = nil, nil
	}
	return targetsByServer
}

func writtenMCP(deployed *deploy.DeployResult) map[string]bool {
	written := map[string]bool{}
	for _, p := range deployed.MCPProvenance {
		if p.Changed {
			written[p.Server] = true
		}
	}
	return written
}

type staleDeployments struct {
	skillDiags []string
	orphans    orphanCleanup
	stale      []staleCleanup
}

func cleanStaleDeployments(m *manifest.Manifest, prevLock, existingLock, newLock *lockfile.Lockfile, orphans []lockfile.LockedDep, deployed *deploy.DeployResult, targets []string, only map[string]bool, root string) staleDeployments {
	prevLock, existingLock = bundleFilesUnderNewNames(prevLock, existingLock, newLock, root)
	carryBundleFiles(newLock, existingLock)
	out := staleDeployments{skillDiags: reconcileStaleSkillDeployments(existingLock, newLock, root)}
	if existingLock == nil {
		return out
	}
	refused := keptPaths(deployed)
	if only == nil {
		out.orphans = cleanOrphanedDeployedFiles(orphans, newLock, refused, root)
	}
	var declared []string
	if len(m.Target) > 0 {
		declared, _ = deploy.ResolveTargets("", m.Target, "")
	}
	notCleaned := maps.Clone(deployed.FailedBuckets)
	for _, dep := range newLock.Dependencies {
		if only != nil && !only[dep.UniqueKey()] {
			if notCleaned == nil {
				notCleaned = map[string]bool{}
			}
			notCleaned[dep.UniqueKey()] = true
		}
	}
	out.stale = cleanStaleDeployedFiles(prevLock, newLock, notCleaned, refused, targets, declared, root)
	return out
}

func mergeOldRecords(newLock, prevLock, existingLock *lockfile.Lockfile, orphans []lockfile.LockedDep, failedBuckets, refused map[string]bool, targets []string, root string) {
	if existingLock == nil {
		return
	}
	prevLock, existingLock = bundleFilesUnderNewNames(prevLock, existingLock, newLock, root)
	carryBundleFiles(newLock, existingLock)
	claimed := claimedPaths(newLock)
	merge := func(bucket string, oldFiles []string, oldHashes map[string]string, newFiles []string, newHashes map[string]string) ([]string, map[string]string) {
		if failedBuckets[bucket] {
			return mergeDeployedFilesIf(oldFiles, oldHashes, newFiles, newHashes,
				func(f string) bool { return !claimedFile(root, claimed, f, nil) })
		}
		var userPaths, rest []string
		for _, f := range oldFiles {
			switch {
			case refused[normalizeDeployPath(f)]:
				userPaths = append(userPaths, f)
			case claimedFile(root, claimed, f, nil):
			default:
				rest = append(rest, f)
			}
		}
		return mergeDeployedFiles(append(notTakenOver(bucket, rest, targets), userPaths...), oldHashes, newFiles, newHashes, root)
	}
	for i := range newLock.Dependencies {
		dep := &newLock.Dependencies[i]
		if old := prevLock.FindByKey(dep.UniqueKey()); old != nil {
			dep.DeployedFiles, dep.DeployedHashes = merge(dep.UniqueKey(),
				old.DeployedFiles, old.DeployedHashes, dep.DeployedFiles, dep.DeployedHashes)
		}
	}
	if len(existingLock.LocalDeployedFiles) > 0 {
		var oldLocal []string
		for _, f := range existingLock.OwnDeployedFiles() {
			if !deploy.IsMCPConfigPath(f) {
				oldLocal = append(oldLocal, f)
			}
		}
		newLock.LocalDeployedFiles, newLock.LocalDeployedHashes = merge("",
			oldLocal, existingLock.LocalDeployedHashes,
			newLock.LocalDeployedFiles, newLock.LocalDeployedHashes)
	}
	newLock.Dependencies = append(newLock.Dependencies, orphans...)
	newLock.Reindex()
}
