package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/marketplace"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/semver"
	"github.com/apm-go/apm/internal/ux"
	"github.com/apm-go/apm/internal/yamlcore"
)

const marketplaceKeyPrefix = "_marketplace/"

type marketplaceResolver struct {
	declared *marketplace.Declarations
	lock     *lockfile.Lockfile
	frozen   bool
	updates  func(dep *manifest.DependencyReference, row *lockfile.LockedDep) bool
	say      func(func())
	resolved []*marketplace.Resolution
}

func newMarketplaceResolver(m *manifest.Manifest) (*marketplaceResolver, error) {
	r := &marketplaceResolver{say: func(line func()) { line() }}
	declared, err := marketplace.ParseDeclarations(m.Marketplaces, func(text string) {
		r.say(func() { ux.Info(os.Stdout, "%s", text) })
	})
	r.declared = declared
	return r, err
}

func checkMarketplaceDeclarations(m *manifest.Manifest) error {
	_, err := newMarketplaceResolver(m)
	return err
}

func withoutPrefixOfMarketplaces(prefix string, err error) error {
	var declared *manifest.MarketplacesError
	if errors.As(err, &declared) {
		return declared
	}
	return fmt.Errorf("%s: %w", prefix, err)
}

func (r *marketplaceResolver) resolve(dep *manifest.DependencyReference, requiredBy string) (*manifest.DependencyReference, *resolver.MarketplaceProvenance, error) {
	resolved, provenance, err := r.resolveDependency(dep, requiredBy)
	return resolved, provenance, dependencyError(dep, requiredBy, err)
}

func dependencyError(dep *manifest.DependencyReference, requiredBy string, err error) error {
	var declared *manifest.MarketplacesError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &declared):
		if requiredBy != "" {
			requiredBy = " (required by " + requiredBy + ")"
		}
		return &manifest.MarketplacesError{Text: fmt.Sprintf("Failed to resolve marketplace dependency '%s' from marketplace '%s'%s: %s",
			dep.MarketplacePluginName, dep.MarketplaceName, requiredBy, declared.Text)}
	}
	return fmt.Errorf("resolve marketplace dependency %q (marketplace %q): %w", dep.MarketplacePluginName, dep.MarketplaceName, err)
}

func (r *marketplaceResolver) resolveDependency(dep *manifest.DependencyReference, requiredBy string) (*manifest.DependencyReference, *resolver.MarketplaceProvenance, error) {
	if requiredBy != "" {
		if err := r.declared.RequireDeclared(dep.MarketplaceName); err != nil {
			return nil, nil, err
		}
	}
	row := lockedMarketplaceRow(r.lock, dep)
	if row != nil && (r.updates == nil || !r.updates(dep, row)) && lockedRowSatisfies(row, dep.MarketplaceVersionSpec) {
		if row.Source != "local" && !r.declared.OriginChanged(dep.MarketplaceName, row.SourceURL) {
			return lockedMarketplaceRef(row), &resolver.MarketplaceProvenance{
				DiscoveredVia: row.DiscoveredVia, MarketplacePluginName: row.MarketplacePluginName, SourceURL: row.SourceURL, SourceDigest: row.SourceDigest}, nil
		}
	}
	resolved, provenance, err := r.lookup(dep.MarketplacePluginName, dep.MarketplaceName, dep.MarketplaceVersionSpec)
	if err != nil {
		return nil, nil, err
	}
	return resolved, &resolver.MarketplaceProvenance{
		DiscoveredVia: provenance.DiscoveredVia, MarketplacePluginName: provenance.MarketplacePluginName, SourceURL: provenance.SourceURL, SourceDigest: provenance.SourceDigest}, nil
}

func (r *marketplaceResolver) checkOrigins(name, plugin string) error {
	for _, row := range marketplaceRows(r.lock, name, plugin) {
		if r.frozen && r.declared.OriginChanged(name, row.SourceURL) {
			return r.declared.FrozenOriginError(name, row.MarketplacePluginName, row.SourceURL)
		}
		r.declared.NoteOriginChange(name, row.SourceURL)
	}
	return nil
}

func (r *marketplaceResolver) lookup(plugin, name, spec string) (*manifest.DependencyReference, *marketplace.Provenance, error) {
	if err := r.checkOrigins(name, plugin); err != nil {
		return nil, nil, err
	}
	res, err := marketplace.ResolvePlugin(context.Background(), plugin, name, marketplace.ResolveOptions{VersionSpec: spec, Declared: r.declared})
	if err != nil {
		return nil, nil, err
	}
	for _, w := range res.Warnings {
		r.say(func() { ux.Warn(os.Stderr, "%s", w) })
	}
	r.resolved = append(r.resolved, res)
	resolved := res.DepRef
	if resolved == nil {
		if resolved, err = depRefFromMarketplaceCanonical(res.Canonical); err != nil {
			return nil, nil, err
		}
	}
	resolved.OfferedSkills = res.Skills
	return resolved, res.Provenance, nil
}

func (r *marketplaceResolver) recordInstalledRefs(lock *lockfile.Lockfile) {
	var pins []*marketplace.RefPin
	for _, res := range r.resolved {
		rows := marketplaceRows(lock, res.Provenance.DiscoveredVia, res.Provenance.MarketplacePluginName)
		if res.Pin != nil && slices.ContainsFunc(rows, func(row *lockfile.LockedDep) bool { return row.ResolvedRef == res.Pin.Ref }) {
			pins = append(pins, res.Pin)
		}
	}
	marketplace.RecordRefPins(pins)
}

func (r *marketplaceResolver) resolveRoots(m *manifest.Manifest, provenance map[string]*marketplace.Provenance) error {
	for _, deps := range [][]*manifest.DependencyReference{m.ParsedDeps, m.ParsedDevDeps} {
		for i, dep := range deps {
			if dep.Source != "marketplace" {
				continue
			}
			if r.frozen {
				if row := lockedMarketplaceRow(r.lock, dep); row == nil || !lockedRowSatisfies(row, dep.MarketplaceVersionSpec) {
					continue
				}
			}
			resolved, found, err := r.resolve(dep, "")
			if err != nil {
				return err
			}
			normalizeLocalDep(resolved)
			if r.frozen {
				resolved.SkillSubset = lockedMarketplaceRow(r.lock, dep).SkillSubset
				if err := checkFrozenLocalCatalog(dep, resolved, lockedMarketplaceRow(r.lock, dep)); err != nil {
					return err
				}
			}
			mergeMarketplaceProvenance(provenance, map[string]*resolver.MarketplaceProvenance{deploy.DepRefKey(resolved): found})
			deps[i] = resolved
		}
	}
	return nil
}

func checkFrozenLocalCatalog(dep, resolved *manifest.DependencyReference, row *lockfile.LockedDep) error {
	if row.Source != "local" {
		return nil
	}
	selected := resolved.LocalDeclaredPath
	if selected != "" && samePath(resolveLocalSourceAbs(selected), resolveLocalSourceAbs(row.LocalPath)) {
		return nil
	}
	if selected == "" {
		selected = deploy.DepRefKey(resolved)
	}
	return &manifest.MarketplacesError{Text: fmt.Sprintf("Failed to resolve marketplace dependency '%s' from marketplace '%s': declared source differs from apm.lock.yaml: the catalog now selects %s, but apm.lock.yaml pins %s. Nothing was changed. Run 'apm-go install' without --frozen to lock the catalog's selection, then commit apm.lock.yaml.",
		dep.MarketplacePluginName, dep.MarketplaceName, manifest.SafeSource(selected), manifest.SafeSource(row.LocalPath))}
}

func samePath(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return err == nil && rel == "."
}

func marketplaceRows(lock *lockfile.Lockfile, name, plugin string) []*lockfile.LockedDep {
	var rows []*lockfile.LockedDep
	if lock == nil {
		return nil
	}
	for i := range lock.Dependencies {
		if d := &lock.Dependencies[i]; strings.EqualFold(d.DiscoveredVia, name) && strings.EqualFold(d.MarketplacePluginName, plugin) {
			rows = append(rows, d)
		}
	}
	return rows
}

func lockedMarketplaceRow(lock *lockfile.Lockfile, dep *manifest.DependencyReference) *lockfile.LockedDep {
	if rows := marketplaceRows(lock, dep.MarketplaceName, dep.MarketplacePluginName); dep.Source == "marketplace" && len(rows) == 1 {
		return rows[0]
	}
	return nil
}

func lockedRowOfIdentity(lock *lockfile.Lockfile, identity string) *lockfile.LockedDep {
	rest, ok := strings.CutPrefix(identity, marketplaceKeyPrefix)
	name, plugin, both := strings.Cut(rest, "/")
	if !ok || !both {
		return nil
	}
	return lockedMarketplaceRow(lock, &manifest.DependencyReference{Source: "marketplace", MarketplaceName: name, MarketplacePluginName: plugin})
}

func useLockedMarketplaceRefs(m *manifest.Manifest, lock *lockfile.Lockfile) {
	for _, deps := range [][]*manifest.DependencyReference{m.ParsedDeps, m.ParsedDevDeps} {
		for i, dep := range deps {
			switch row := lockedMarketplaceRow(lock, dep); {
			case row == nil:
			case row.Source == "local":
				deps[i] = &manifest.DependencyReference{RepoURL: row.LocalPath, Source: "git", SkillSubset: row.SkillSubset}
			default:
				deps[i] = lockedMarketplaceRef(row)
			}
		}
	}
}

func lockedRowSatisfies(row *lockfile.LockedDep, spec string) bool {
	switch {
	case row.Source == "local":
		return row.LocalPath != ""
	case row.Source == "registry" || !fullRevisionPin.MatchString(row.ResolvedCommit):
		return false
	case spec == "" || spec == row.ResolvedRef || strings.EqualFold(spec, row.ResolvedCommit):
		return true
	case !semver.IsSemverRange(spec):
		return false
	}
	ok, err := semver.Satisfies(semver.StripVPrefix(row.ResolvedRef), spec)
	return err == nil && ok
}

func lockedMarketplaceRef(row *lockfile.LockedDep) *manifest.DependencyReference {
	ref := &manifest.DependencyReference{
		RepoURL:           row.RepoURL,
		Host:              row.Host,
		Port:              row.Port,
		ArtifactoryPrefix: row.RegistryPrefix,
		VirtualPath:       row.VirtualPath,
		VirtualType:       manifest.VirtualTypeOf(row.VirtualPath),
		Owner:             ownerFromRepoURL(row.RepoURL),
		Repo:              repoFromRepoURL(row.RepoURL),
		Reference:         row.ResolvedRef,
		Source:            "git",
		Alias:             row.Alias,
		SchemeUnknown:     !row.IsInsecure,
		SkillSubset:       row.SkillSubset,
		OfferedSkills:     row.SkillSubset,
	}
	if row.IsInsecure {
		ref.Scheme, ref.AllowInsecure = "http", row.AllowInsecure
	}
	return ref
}

func (r *marketplaceResolver) checkLockedDependencies() error {
	for i := range r.lock.Dependencies {
		row := &r.lock.Dependencies[i]
		m, err := materializedManifest(row)
		if err != nil {
			return fmt.Errorf("frozen install: read apm.yml of %s: %w", row.Label(), err)
		}
		if err := m.RefuseDependencyMarketplaces(); err != nil {
			return err
		}
		if m == nil || r.declared == nil {
			continue
		}
		for _, dep := range m.ParsedDeps {
			if dep.Source != "marketplace" {
				continue
			}
			err := r.declared.RequireDeclared(dep.MarketplaceName)
			if err == nil {
				err = r.checkOrigins(dep.MarketplaceName, dep.MarketplacePluginName)
			}
			if err != nil {
				return dependencyError(dep, row.UniqueKey(), err)
			}
		}
	}
	return nil
}

func materializedManifest(row *lockfile.LockedDep) (*manifest.Manifest, error) {
	dir := filepath.Join("apm_modules", filepath.FromSlash(row.ModuleDir()))
	if _, err := os.Lstat(dir); deploy.IsAbsent(err) {
		return nil, nil
	}
	rel, err := archive.ResolveIn(dir, "apm.yml")
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel)))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, err
	}
	m, _, err := manifest.ParseManifestQuietly(node)
	return m, err
}

func (r *marketplaceResolver) resolveRootsForUpdate(m *manifest.Manifest, provenance map[string]*marketplace.Provenance, pkg string) (string, error) {
	if pkg == "" {
		r.updates = func(*manifest.DependencyReference, *lockfile.LockedDep) bool { return true }
		return "", r.resolveRoots(m, provenance)
	}
	named := func(dep *manifest.DependencyReference) bool {
		if dep.Source != "marketplace" {
			return false
		}
		if deploy.DepRefKey(dep) == pkg || strings.EqualFold(dep.MarketplacePluginName+"@"+dep.MarketplaceName, pkg) {
			return true
		}
		row := lockedMarketplaceRow(r.lock, dep)
		return row != nil && row.UniqueKey() == pkg
	}
	at := slices.IndexFunc(m.ParsedDeps, named)
	atDev := slices.IndexFunc(m.ParsedDevDeps, named)
	r.updates = func(dep *manifest.DependencyReference, _ *lockfile.LockedDep) bool { return named(dep) }
	if err := r.resolveRoots(m, provenance); err != nil {
		return "", err
	}
	if at >= 0 {
		pkg = deploy.DepRefKey(m.ParsedDeps[at])
	} else if atDev >= 0 {
		pkg = deploy.DepRefKey(m.ParsedDevDeps[atDev])
	}
	scope := newUpdateScope(m, r.lock, pkg)
	r.updates = func(_ *manifest.DependencyReference, row *lockfile.LockedDep) bool {
		return scope.has(row.UniqueKey(), true)
	}
	return pkg, nil
}
