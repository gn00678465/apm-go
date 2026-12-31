package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/ux"
)

type stayingRequests struct {
	parent      map[string]string
	named       map[string]bool
	unsure      map[string]string
	marketplace map[string]bool
}

type keptPackage struct {
	identity, label, neededBy, unsure string
}

func requestsThatStay(m *manifest.Manifest, removedIdentities map[string]bool, lock *lockfile.Lockfile) *stayingRequests {
	marketplaceEntries := map[string]bool{}
	for _, d := range allDirectDeps(m) {
		if id, ok := uninstallIdentity(d); ok && d.Source == "marketplace" && !removedIdentities[id] {
			marketplaceEntries[uninstallRemovalKey(id, m, lock)] = true
		}
	}
	stays := reachableFromRemainingRoots(uninstallRemainingRootKeys(m, removedIdentities, lock), lock, ".")
	stays.marketplace = marketplaceEntries
	for key := range marketplaceEntries {
		stays.named[key] = true
	}
	return stays
}

func reachableFromRemainingRoots(remainingRootKeys map[string]bool, lock *lockfile.Lockfile, projectDir string) *stayingRequests {
	stays := &stayingRequests{parent: map[string]string{}, named: map[string]bool{}, unsure: map[string]string{}}
	var queue []string
	unrecorded, unrecordedParent := "", ""
	visit := func(identity, parent string) {
		key, isEntry := identity, strings.HasPrefix(identity, marketplaceKeyPrefix)
		if row := lockedRowOfIdentity(lock, identity); row != nil {
			key = row.UniqueKey()
			stays.named[key] = true
		} else if isEntry && unrecorded == "" {
			marketplace, plugin, _ := strings.Cut(strings.TrimPrefix(identity, marketplaceKeyPrefix), "/")
			unrecorded, unrecordedParent = plugin+"@"+marketplace, parent
		}
		if _, seen := stays.parent[key]; seen || parent != "" && lock.FindByKey(key) == nil {
			return
		}
		stays.parent[key] = parent
		queue = append(queue, key)
	}
	walk := func() {
		for lock != nil && len(queue) > 0 {
			key := queue[0]
			queue = queue[1:]
			deps, _ := deploy.LoadDependencyDeps(declaringPackage(lock, key), filepath.Join(projectDir, "apm_modules", filepath.FromSlash(lockModuleDir(lock, key))))
			for _, dep := range deps {
				identity := dep.IdentityKey()
				if row := wholePackageRow(lock, dep); row != nil {
					identity = row.UniqueKey()
				}
				visit(identity, key)
			}
		}
	}
	for _, key := range sortedStringSet(remainingRootKeys) {
		visit(key, "")
	}
	walk()
	if lock == nil || unrecorded == "" {
		return stays
	}
	for i := range lock.Dependencies {
		row := &lock.Dependencies[i]
		key := row.UniqueKey()
		if _, seen := stays.parent[key]; !seen && hasMarketplaceProvenance(row) {
			stays.parent[key], stays.unsure[key] = unrecordedParent, unrecorded
			queue = append(queue, key)
			walk()
		}
	}
	return stays
}

func declaringPackage(lock *lockfile.Lockfile, key string) *manifest.DependencyReference {
	row := lock.FindByKey(key)
	if row == nil {
		return &manifest.DependencyReference{RepoURL: key}
	}
	ref := lockedGitRef(row)
	if row.Source != "" {
		ref.Source = row.Source
	}
	return ref
}

func (s *stayingRequests) needs(key string, removed *manifest.DependencyReference) bool {
	parent, needed := s.parent[key]
	return needed && (!removed.IsLocal || parent != "" || s.marketplace[key] || s.unsure[key] != "")
}

func (s *stayingRequests) keep(key string, removed *manifest.DependencyReference, lock *lockfile.Lockfile) keptPackage {
	k := keptPackage{label: key, neededBy: s.parent[key], unsure: s.unsure[key]}
	if removed != nil {
		k.identity, _ = uninstallIdentity(removed)
	}
	row := lock.FindByKey(key)
	if row == nil {
		return k
	}
	k.label = row.Label()
	if parent := lock.FindByKey(k.neededBy); parent != nil {
		row.ResolvedBy, row.Depth = k.neededBy, parent.Depth+1
		k.neededBy = parent.Label()
	}
	if removed != nil && removed.Source == "marketplace" && !s.named[key] && k.unsure == "" {
		row.DiscoveredVia, row.MarketplacePluginName, row.SourceURL, row.SourceDigest = "", "", "", ""
	}
	return k
}

func (p *uninstallPlan) keeps(identity string) bool {
	for _, k := range p.kept {
		if k.identity == identity {
			return true
		}
	}
	return false
}

func (p *uninstallPlan) printKept() {
	for _, k := range p.kept {
		switch {
		case k.unsure != "":
			ux.Warn(os.Stderr, "Kept %s: apm.lock.yaml has no entry of its own for %s, which may be the same package. Run 'apm-go install' to settle it.%s", k.label, k.unsure, lockfile.InstallNote("apm-go install"))
		case k.neededBy != "":
			ux.Info(os.Stdout, "Kept %s: %s needs it", k.label, k.neededBy)
		default:
			ux.Info(os.Stdout, "Kept %s: apm.yml still declares it", k.label)
		}
	}
}
