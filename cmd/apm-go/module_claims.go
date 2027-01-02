package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/registry"
	"github.com/apm-go/apm/internal/resolver"
)

type moduleClaim struct {
	ref    *manifest.DependencyReference
	parent string
	path   string
	dir    string
}

func (c moduleClaim) label() string {
	name := c.ref.ToCanonical("")
	if c.ref.LocalDeclaredPath != "" {
		name = manifest.SafeSource(c.ref.LocalDeclaredPath)
	}
	if c.ref.Source == "registry" {
		name = c.ref.RepoURL
		if c.ref.RegistryName != "" {
			name = c.ref.RegistryName + "/" + name
		}
	}
	if c.ref.MarketplacePluginName != "" {
		name = marketplaceLabel(c.ref) + " (" + name + ")"
	}
	if c.parent != "" {
		name += " (required by " + c.parent + ")"
	}
	return name
}

type moduleClaims struct {
	defaultRegistry string
	fold            bool
	uninstall       bool
	entries         []moduleClaim
}

func (c *moduleClaims) detectFold() {
	for _, name := range []string{"apm_modules", "apm.yml", "apm.lock.yaml"} {
		if info, err := os.Stat(name); err == nil {
			other, err := os.Stat(strings.ToUpper(name))
			c.fold = err == nil && os.SameFile(info, other)
			return
		}
	}
}

func (c *moduleClaims) roots(m *manifest.Manifest) error {
	c.defaultRegistry = m.DefaultRegistry
	c.entries = nil
	c.detectFold()
	for _, ref := range allDirectDeps(m) {
		if c.uninstall {
			copy := *ref
			normalizeLocalDep(&copy)
			ref = &copy
		}
		if err := c.add(ref, "", ""); err != nil {
			return err
		}
	}
	return nil
}

func (c *moduleClaims) locked(lock *lockfile.Lockfile) error {
	c.entries = nil
	c.detectFold()
	for i := range lock.Dependencies {
		row := &lock.Dependencies[i]
		ref := lockedGitRef(row)
		ref.Source, ref.LocalDeclaredPath = row.Source, row.LocalPath
		ref.MarketplaceName, ref.MarketplacePluginName = row.DiscoveredVia, row.MarketplacePluginName
		if row.Source == "local" {
			ref.LocalSourcePath = resolveLocalSourceAbs(row.LocalPath)
		}
		if err := c.add(ref, row.ResolvedBy, ""); err != nil {
			return err
		}
	}
	return nil
}

func (c *moduleClaims) add(ref *manifest.DependencyReference, parent, plugin string) error {
	if ref.Source == "registry" && ref.RegistryName == "" {
		ref.RegistryName = c.defaultRegistry
	}
	dir := deploy.DepRefDir(ref)
	if dir == "" || ref.Source == "marketplace" {
		return nil
	}
	path := filepath.ToSlash(filepath.Clean(dir))
	dir = path
	if c.fold {
		dir = strings.ToLower(dir)
	}
	next := moduleClaim{ref, parent, path, dir}
	key := deploy.DepRefKey(ref)
	identity := manifest.CanonicalRepoIdentity(ref)
	for _, prev := range c.entries {
		old := prev.ref
		bothLocal := c.uninstall && old.LocalSourcePath != "" && ref.LocalSourcePath != ""
		if bothLocal && dir == prev.dir {
			continue
		}
		sameRemote := resolver.SameRemote(ref, &lockfile.LockedDep{Host: old.Host, Port: old.Port, RegistryPrefix: old.ArtifactoryPrefix})
		sameRepo := manifest.CanonicalRepoIdentity(old) == identity && sameRemote && old.LocalSourcePath == ref.LocalSourcePath
		if sameRepo && old.VirtualPath == ref.VirtualPath {
			return nil
		}
		if !bothLocal && (deploy.DepRefKey(old) == key || old.RepoURL == ref.RepoURL && !sameRemote && old.Owner != "" && ref.Owner != "") {
			if plugin != "" {
				return fmt.Errorf("%s is %s, but apm.yml declares %s from %s, and a project can have only one of them; run 'apm-go uninstall %s', then run this command again. Nothing was changed", plugin, next.label(), key, hostLabel(old), key)
			}
			return fmt.Errorf("%s and %s share the lock name %s. Keep only one source in apm.yml and rerun apm-go install", prev.label(), next.label(), ref.RepoURL)
		}
		if dir != prev.dir {
			if !strings.HasPrefix(dir, prev.dir+"/") && !strings.HasPrefix(prev.dir, dir+"/") {
				continue
			}
		}
		if (dir != prev.dir || path == prev.path) && sameRepo && (ref.Source != "registry" || old.Reference == ref.Reference) && old.Alias == "" && ref.Alias == "" && old.VirtualType != "file" && ref.VirtualType != "file" {
			continue
		}
		return fmt.Errorf("%s (apm_modules/%s) and %s (apm_modules/%s) overlap. Set distinct aliases in apm.yml or remove one dependency, then rerun apm-go install", prev.label(), old.ModuleDir(), next.label(), ref.ModuleDir())
	}
	c.entries = append(c.entries, next)
	return nil
}

func (r *marketplaceResolver) config(loader *registry.Loader) resolver.ResolverConfig {
	return resolver.ResolverConfig{
		RegistryVersions:   loader.RegistryVersions,
		MarketplaceResolve: r.resolve,
		CheckDependency: func(dep *manifest.DependencyReference, parent string) error {
			return r.claims.add(dep, parent, "")
		},
	}
}
