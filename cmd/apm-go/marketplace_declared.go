package main

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/deploy"
	"github.com/apm-go/apm/internal/gitops"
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
	claims   moduleClaims
	declared *marketplace.Declarations
	lock     *lockfile.Lockfile
	frozen   bool
	updates  func(dep *manifest.DependencyReference, row *lockfile.LockedDep) bool
	say      func(func())
	resolved []*marketplace.Resolution
	locals   localSources
	asked    map[string]bool
	copies   map[string]*manifest.DependencyReference
	absent   []string
	parents  []string
	left     leftModules
}

func newMarketplaceResolver(m *manifest.Manifest) (*marketplaceResolver, error) {
	r := &marketplaceResolver{say: func(line func()) { line() }, locals: localSources{}, asked: map[string]bool{}, copies: map[string]*manifest.DependencyReference{}}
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
	if err != nil {
		return nil, nil, dependencyError(dep, requiredBy, err)
	}
	r.asked[strings.ToLower(marketplaceLabel(dep))] = true
	normalizeLocalDep(resolved)
	resolved.MarketplaceName, resolved.MarketplacePluginName = dep.MarketplaceName, dep.MarketplacePluginName
	if requiredBy != "" {
		err = r.copyOf(resolved)
	}
	return resolved, provenance, err
}

func (r *marketplaceResolver) copyOf(dep *manifest.DependencyReference) error {
	if dep.LocalSourcePath == "" {
		return nil
	}
	if err := r.admitLocal(dep); err != nil {
		return err
	}
	if r.copies[dep.RepoURL] == nil {
		r.copies[dep.RepoURL] = dep
		r.absent = append(r.absent, absentCopies(dep)...)
	}
	return nil
}

func (r *marketplaceResolver) noteAbsent(deps []*manifest.DependencyReference) {
	copies := absentCopies(deps...)
	if len(copies) == 0 {
		return
	}
	r.absent = append(r.absent, copies...)
	for _, dir := range []string{filepath.Join("apm_modules", "_local"), "apm_modules"} {
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			r.parents = append(r.parents, dir)
		}
	}
}

func (r *marketplaceResolver) removeCopies(cause error) error {
	for _, dir := range r.absent {
		if err := removeNewModuleDir(dir); err != nil {
			ux.Warn(os.Stderr, "could not remove apm_modules/%s: %v", dir, err)
		}
	}
	for _, dir := range r.parents {
		_ = os.Remove(dir)
	}
	return cause
}

func (r *marketplaceResolver) admitLocal(dep *manifest.DependencyReference) error {
	if dep.LocalSourcePath == "" {
		return nil
	}
	if err := r.locals.add(dep); err != nil {
		return err
	}
	return r.checkLocalSource(dep)
}

func (r *marketplaceResolver) checkLocalSource(dep *manifest.DependencyReference) error {
	source := r.left.readFrom(dep.LocalSourcePath)
	if info, err := os.Stat(source); err != nil || !info.IsDir() {
		return nil
	}
	m, err := packageManifest(source)
	var link *archive.SymlinkError
	if errors.As(err, &link) {
		err = cmp.Or(gitops.CheckLocalLink(source, "apm.yml"), err)
	}
	if err = atPath(err, source, dep.LocalSourcePath); err != nil {
		return fmt.Errorf("read apm.yml of local package %s: %w", manifest.SafeSource(dep.LocalDeclaredPath), err)
	}
	if m == nil {
		return nil
	}
	if err := m.RefuseDependencyMarketplaces(); err != nil {
		return err
	}
	for _, sub := range m.ParsedDeps {
		if sub.Source == "marketplace" {
			if err := r.declared.RequireDeclared(sub.MarketplaceName); err != nil {
				return dependencyError(sub, deploy.DepRefKey(dep), err)
			}
		}
	}
	return nil
}

func (r *marketplaceResolver) localDeps(m *manifest.Manifest) map[string]*manifest.DependencyReference {
	deps := maps.Clone(r.copies)
	maps.Copy(deps, localDirectDeps(m))
	return deps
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
		if row.Source != "local" && !r.declared.OriginChanged(dep.MarketplaceName, row.SourceURL) && r.catalogKeeps(dep, row) {
			return lockedMarketplaceRef(row), &resolver.MarketplaceProvenance{
				DiscoveredVia: row.DiscoveredVia, MarketplacePluginName: row.MarketplacePluginName, SourceURL: row.SourceURL, SourceDigest: row.SourceDigest}, nil
		}
	}
	spec := dep.MarketplaceVersionSpec
	if r.frozen {
		spec = ""
	}
	resolved, provenance, err := r.lookup(dep.MarketplacePluginName, dep.MarketplaceName, spec)
	if err != nil {
		return nil, nil, err
	}
	return resolved, &resolver.MarketplaceProvenance{
		DiscoveredVia: provenance.DiscoveredVia, MarketplacePluginName: provenance.MarketplacePluginName, SourceURL: provenance.SourceURL, SourceDigest: provenance.SourceDigest}, nil
}

func (r *marketplaceResolver) addProvenance(provenance map[string]*marketplace.Provenance, found map[string]*resolver.MarketplaceProvenance) {
	mergeMarketplaceProvenance(provenance, found)
	if r.lock == nil {
		return
	}
	for i := range r.lock.Dependencies {
		row := &r.lock.Dependencies[i]
		if key := row.UniqueKey(); provenance[key] == nil && r.asked[strings.ToLower(row.MarketplacePluginName+"@"+row.DiscoveredVia)] {
			provenance[key] = &marketplace.Provenance{}
		}
	}
}

func (r *marketplaceResolver) checkOrigins(name, plugin string) error {
	for _, row := range marketplaceRows(r.lock, name, plugin) {
		if r.frozen && r.declared.OriginChanged(name, row.SourceURL) {
			err := r.declared.FrozenOriginError(name, row.MarketplacePluginName, row.SourceURL)
			var declared *manifest.MarketplacesError
			if errors.As(err, &declared) {
				declared.Text += lockfile.InstallNote("apm-go install")
			}
			return err
		}
		r.declared.NoteOriginChange(name, row.SourceURL)
	}
	return nil
}

func (r *marketplaceResolver) lookup(plugin, name, spec string) (*manifest.DependencyReference, *marketplace.Provenance, error) {
	if err := r.checkOrigins(name, plugin); err != nil {
		return nil, nil, err
	}
	resolved, res, err := r.selection(plugin, name, spec)
	if err != nil {
		return nil, nil, err
	}
	if !r.frozen {
		for _, w := range res.Warnings {
			r.say(func() { ux.Warn(os.Stderr, "%s", w) })
		}
	}
	r.resolved = append(r.resolved, res)
	return resolved, res.Provenance, nil
}

func (r *marketplaceResolver) recordInstalledRefs(lock *lockfile.Lockfile) error {
	var pins []*marketplace.RefPin
	for _, res := range r.resolved {
		rows := marketplaceRows(lock, res.Provenance.DiscoveredVia, res.Provenance.MarketplacePluginName)
		if res.Pin != nil && slices.ContainsFunc(rows, func(row *lockfile.LockedDep) bool { return row.ResolvedRef == res.Pin.Ref }) {
			pins = append(pins, res.Pin)
		}
	}
	return marketplace.RecordRefPins(pins)
}

func (r *marketplaceResolver) selection(plugin, name, spec string) (*manifest.DependencyReference, *marketplace.Resolution, error) {
	res, err := marketplace.ResolvePlugin(marketplace.ReadLocalFrom(gitops.CommandContext(), r.left.readFrom), plugin, name, marketplace.ResolveOptions{VersionSpec: spec, Declared: r.declared})
	if err != nil {
		return nil, nil, err
	}
	resolved := res.DepRef
	if resolved == nil {
		if resolved, err = depRefFromMarketplaceCanonical(res.Canonical); err != nil {
			return nil, nil, err
		}
	}
	resolved.OfferedSkills = res.Skills
	return resolved, res, nil
}

func (r *marketplaceResolver) selectedNow(dep *manifest.DependencyReference) (*manifest.DependencyReference, error) {
	selected, _, err := r.selection(dep.MarketplacePluginName, dep.MarketplaceName, "")
	if err == nil {
		normalizeLocalDep(selected)
	}
	return selected, err
}

func (r *marketplaceResolver) catalogKeeps(dep *manifest.DependencyReference, row *lockfile.LockedDep) bool {
	if !r.declared.IsLocal(dep.MarketplaceName) {
		return true
	}
	selected, err := r.selectedNow(dep)
	return err == nil && rowIsSelection(row, selected, dep.MarketplaceVersionSpec)
}

func rowIsSelection(row *lockfile.LockedDep, selected *manifest.DependencyReference, spec string) bool {
	switch {
	case !rowIsPackage(row, selected):
		return false
	case row.Source == "local" || spec != "":
		return true
	case selected.Reference == "":
		return row.ResolvedRef == ""
	}
	return lockedRowSatisfies(row, selected.Reference)
}

func rowIsPackage(row *lockfile.LockedDep, selected *manifest.DependencyReference) bool {
	if row.Source == "local" || selected.LocalSourcePath != "" {
		return row.Source == "local" && selected.LocalSourcePath != "" && samePath(selected.LocalSourcePath, resolveLocalSourceAbs(row.LocalPath))
	}
	return lockedUniqueKey(row) == refUniqueKey(selected) && resolver.SameRemote(selected, row)
}

func (r *marketplaceResolver) resolveRoots(m *manifest.Manifest, provenance map[string]*marketplace.Provenance) error {
	entries := map[string]*manifest.DependencyReference{}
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
			if r.frozen {
				row := lockedMarketplaceRow(r.lock, dep)
				resolved.SkillSubset = row.SkillSubset
				if !rowIsSelection(row, resolved, dep.MarketplaceVersionSpec) {
					return errFrozenSelection(dep, "", resolved, lockedLabel(row))
				}
			}
			selected := deploy.CanonicalDepKey(resolved) + "\x00" + resolved.LocalSourcePath
			if first := entries[selected]; first != nil && !sameMarketplaceEntry(first, dep) {
				return errSharedPackage(first, dep, resolved)
			}
			entries[selected] = dep
			key := deploy.DepRefKey(resolved)
			delete(provenance, key)
			mergeMarketplaceProvenance(provenance, map[string]*resolver.MarketplaceProvenance{key: found})
			deps[i] = resolved
		}
	}
	return r.claims.roots(m)
}

func marketplaceLabel(dep *manifest.DependencyReference) string {
	return dep.MarketplacePluginName + "@" + dep.MarketplaceName
}

func sameMarketplaceEntry(a, b *manifest.DependencyReference) bool {
	return strings.EqualFold(marketplaceLabel(a), marketplaceLabel(b))
}

func errSharedPackage(first, second, resolved *manifest.DependencyReference) error {
	source := cmp.Or(resolved.LocalDeclaredPath, deploy.DepRefKey(resolved))
	return &manifest.MarketplacesError{Text: fmt.Sprintf("%s and %s in apm.yml are the same package, %s, and apm.lock.yaml records one marketplace entry for a package. Nothing was changed. Keep one of them in apm.yml, then run 'apm-go install'.",
		marketplaceLabel(first), marketplaceLabel(second), manifest.SafeSource(source))}
}

func errFrozenSelection(dep *manifest.DependencyReference, requiredBy string, selected *manifest.DependencyReference, pinned string) error {
	now := cmp.Or(selected.LocalDeclaredPath, withRef(withPort(refUniqueKey(selected), selected.Host, selected.Port), selected.Reference))
	return dependencyError(dep, requiredBy, &manifest.MarketplacesError{Text: fmt.Sprintf("declared source differs from apm.lock.yaml: the catalog now selects %s, but apm.lock.yaml pins %s. apm.yml, apm.lock.yaml and the deployed files were not changed. Run 'apm-go install' without --frozen to lock the catalog's selection, then commit apm.lock.yaml.%s",
		manifest.SafeSource(now), pinned, lockfile.InstallNote("apm-go install"))})
}

func lockedLabel(row *lockfile.LockedDep) string {
	if row.Source == "local" {
		return manifest.SafeSource(row.LocalPath)
	}
	return manifest.SafeSource(withRef(withPort(lockedUniqueKey(row), row.Host, row.Port), row.ResolvedRef))
}

func withPort(key, host string, port int) string {
	if port == 0 {
		return key
	}
	return fmt.Sprintf("%s:%d/%s", host, port, strings.TrimPrefix(key, strings.ToLower(host)+"/"))
}

func withRef(source, ref string) string {
	if ref == "" {
		return source
	}
	return source + "#" + ref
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

func (r *marketplaceResolver) checkLockedDependencies(loader resolver.PackageLoader) error {
	for i := range r.lock.Dependencies {
		row := &r.lock.Dependencies[i]
		m, err := packageManifest(filepath.Join("apm_modules", filepath.FromSlash(row.ModuleDir())))
		if err != nil {
			return fmt.Errorf("frozen install: read apm.yml of %s: %w", row.Label(), err)
		}
		if err := m.RefuseDependencyMarketplaces(); err != nil {
			return err
		}
		if m == nil {
			continue
		}
		for _, dep := range m.ParsedDeps {
			if dep.Source != "marketplace" {
				continue
			}
			if err := r.checkLockedDependency(dep, row.UniqueKey(), loader); err != nil {
				return err
			}
		}
	}
	return nil
}

func (r *marketplaceResolver) checkLockedDependency(dep *manifest.DependencyReference, requiredBy string, loader resolver.PackageLoader) error {
	err := r.declared.RequireDeclared(dep.MarketplaceName)
	if err == nil {
		err = r.checkOrigins(dep.MarketplaceName, dep.MarketplacePluginName)
	}
	if err != nil || !r.declared.IsLocal(dep.MarketplaceName) {
		return dependencyError(dep, requiredBy, err)
	}
	selected, err := r.selectedNow(dep)
	if err != nil {
		return dependencyError(dep, requiredBy, err)
	}
	pinned := "no such package"
	rows := marketplaceRows(r.lock, dep.MarketplaceName, dep.MarketplacePluginName)
	if len(rows) > 0 {
		var labels []string
		for _, row := range rows {
			labels = append(labels, lockedLabel(row))
		}
		pinned = strings.Join(labels, " and ")
	} else {
		for i := range r.lock.Dependencies {
			rows = append(rows, &r.lock.Dependencies[i])
		}
	}
	if !slices.ContainsFunc(rows, func(row *lockfile.LockedDep) bool { return rowIsPackage(row, selected) }) {
		return errFrozenSelection(dep, requiredBy, selected, pinned)
	}
	return copyMissingLocal(loader, r, []*manifest.DependencyReference{selected})
}

func packageManifest(dir string) (*manifest.Manifest, error) {
	if _, err := os.Lstat(dir); deploy.IsAbsent(err) {
		return nil, nil
	}
	rel, err := archive.ResolveIn(dir, "apm.yml")
	if err != nil {
		return nil, err
	}
	file := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Stat(file)
	if errors.Is(err, os.ErrNotExist) || err == nil && !info.IsDir() && !info.Mode().IsRegular() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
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
