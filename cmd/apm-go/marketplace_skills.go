package main

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/ux"
)

type skillListError struct{ err error }

func (e *skillListError) Error() string { return e.err.Error() }
func (e *skillListError) Unwrap() error { return e.err }

type requestedPlugins map[string][]string

func (p requestedPlugins) add(key string, winner, ref *manifest.DependencyReference) {
	if known, ok := p[key]; ok && (len(known) == 0 || len(ref.OfferedSkills) == 0) {
		p[key] = nil
	} else {
		p[key] = unionSortedSkills(known, ref.OfferedSkills)
	}
	if winner != nil {
		winner.OfferedSkills = p[key]
	}
}

type offeredSkills struct {
	plugin string
	names  []string
}

func skillsOffered(deps []resolver.ResolvedDep, provenance map[string]*marketplace.Provenance, modulesDir string) (map[string]offeredSkills, error) {
	offered := map[string]offeredSkills{}
	for _, dep := range deps {
		if len(dep.OfferedSkills) == 0 {
			continue
		}
		plugin := dep.Key
		if p := provenance[dep.Key]; p != nil {
			plugin = p.MarketplacePluginName + "@" + p.DiscoveredVia
		}
		names, err := offeredSkillNames(dep, plugin, filepath.Join(modulesDir, filepath.FromSlash(dep.ModuleDir())))
		if err != nil {
			return nil, &skillListError{err}
		}
		offered[dep.Key] = offeredSkills{plugin, names}
	}
	return offered, nil
}

func offeredSkillNames(dep resolver.ResolvedDep, plugin, dir string) ([]string, error) {
	prims, err := deploy.CollectDependencyPrimitives(dep.Key, dir)
	if err != nil {
		return nil, fmt.Errorf("deploy: %w", err)
	}
	placed := map[string]string{}
	var available []string
	for _, p := range prims {
		if p.Type != deploy.TypeSkills {
			continue
		}
		if rel, err := filepath.Rel(dir, p.SrcPath); err == nil {
			placed[filepath.ToSlash(rel)] = p.Name
			available = append(available, p.Name)
		}
	}
	var names []string
	for _, listed := range dep.OfferedSkills {
		if !strings.HasPrefix(listed, "./") {
			names = append(names, listed)
			continue
		}
		found := len(names)
		at, err := archive.ResolveIn(dir, path.Clean(listed))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%s lists the skill %q: %w", plugin, listed, err)
		}
		if name, ok := placed[at]; ok && err == nil {
			names = append(names, name)
		} else if err == nil {
			for rel, name := range placed {
				if at == "." || strings.HasPrefix(rel, at+"/") {
					names = append(names, name)
				}
			}
		}
		if len(names) > found {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(at), "SKILL.md")); err == nil {
			return nil, fmt.Errorf("%s lists the skill %q, which is not in a place apm-go installs skills from (skills/<name>, .apm/skills/<name> or a path of the package's plugin.json); ask the marketplace maintainer to move it", plugin, listed)
		}
		return nil, fmt.Errorf("%s lists the skill %q, which its package does not have; it has %s; ask the marketplace maintainer to correct the list", plugin, listed, listOfSkills(available))
	}
	return unionSortedSkills(nil, names), nil
}

func listOfSkills(names []string) string {
	if len(names) == 0 {
		return "no skill"
	}
	return strings.Join(unionSortedSkills(nil, names), ", ")
}

type skillRequest struct {
	keys     map[string]bool
	declared map[string]bool
	flag     []string
	lock     *lockfile.Lockfile
	origin   map[string]*marketplace.Provenance
}

func (r skillRequest) samePlugin(key string) bool {
	if r.lock == nil || r.origin[key] == nil {
		return false
	}
	row := r.lock.FindByKey(key)
	return row != nil && strings.EqualFold(row.DiscoveredVia, r.origin[key].DiscoveredVia) && strings.EqualFold(row.MarketplacePluginName, r.origin[key].MarketplacePluginName)
}

func applyOfferedSkills(subsets map[string][]string, offered map[string]offeredSkills, m *manifest.Manifest, deps []resolver.ResolvedDep, r skillRequest) {
	persisted, _ := persistedSkillSubsets(m)
	for _, dep := range deps {
		plugin, ok := offered[dep.Key]
		if !ok {
			continue
		}
		identity := dep.Identity()
		had := persisted[identity]
		missing := slices.DeleteFunc(slices.Clone(plugin.names), func(name string) bool { return slices.Contains(had, name) })
		switch {
		case !r.keys[dep.Key] || containsSkillWildcard(r.flag):
			subsets[identity] = plugin.names
		case len(r.flag) > 0 && slices.Equal(had, plugin.names):
			subsets[identity] = unionSortedSkills(nil, r.flag)
		case len(r.flag) > 0 || r.declared[dep.Key] && len(had) == 0 && !r.samePlugin(dep.Key):
		case len(had) > 0 && len(missing) > 0 && len(missing)+len(had) == len(plugin.names) && r.samePlugin(dep.Key):
			ux.Info(os.Stdout, "%s also has %s; add one with --skill <name>, or all of them with --skill '*'", plugin.plugin, strings.Join(missing, ", "))
		default:
			subsets[identity] = unionSortedSkills(had, plugin.names)
		}
	}
}

func addTransitiveSubsets(subsets map[string][]string, m *manifest.Manifest, lock *lockfile.Lockfile) {
	direct := map[string]bool{}
	for _, dep := range allDirectDeps(m) {
		direct[deploy.CanonicalDepKey(dep)] = true
	}
	for i := range lock.Dependencies {
		row := &lock.Dependencies[i]
		if identity := lockedResolvedDep(row).Identity(); len(row.SkillSubset) > 0 && !direct[identity] {
			subsets[identity] = row.SkillSubset
		}
	}
}
