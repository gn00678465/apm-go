package resolver

import (
	"fmt"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

type queueEntry struct {
	ref   *manifest.DependencyReference
	depth int
	chain []string
}

// Resolve performs BFS dependency resolution with fixpoint re-expansion.
// When a diamond constraint narrows a pin, stale children are invalidated
// and the new version's children are expanded.
func Resolve(
	rootManifest *manifest.Manifest,
	lock *lockfile.Lockfile,
	tags TagLister,
	loader PackageLoader,
	cfg ResolverConfig,
) (*ResolutionResult, error) {
	if err := checkNestRejection(rootManifest); err != nil {
		return nil, err
	}
	if err := rootManifest.RefuseRootParent(); err != nil {
		return nil, err
	}

	maxDepth := cfg.maxDepth()
	result := &ResolutionResult{}

	constraints := map[string][]ConstraintEntry{}
	pins := map[string]semver.TagInfo{}
	pinRefs := map[string]string{}
	kinds := map[string]ReferenceKind{}
	depOrder := []string{}
	depDepth := map[string]int{}
	depRefs := map[string]*manifest.DependencyReference{}
	loaded := map[string]*manifest.DependencyReference{}
	// Track which keys were contributed by which parent pin
	childrenOf := map[string][]string{} // parent key -> child keys added by current pin

	queue := []queueEntry{}
	for _, dep := range collectResolutionRootDeps(rootManifest) {
		queue = append(queue, queueEntry{
			ref:   dep,
			depth: 1,
			chain: []string{formatChainEntry(rootManifest.Name, dep)},
		})
	}

	processed := map[string]string{} // key -> pin name that was processed

	for len(queue) > 0 {
		entry := queue[0]
		queue = queue[1:]

		if entry.depth > maxDepth {
			return nil, fmt.Errorf("dependency depth limit (%d) exceeded at: %s",
				maxDepth, strings.Join(entry.chain, " -> "))
		}

		// mkt-029/033: a Source=="marketplace" dependency (an apm.yml dict
		// entry {name, marketplace, version}, root or transitive alike) is
		// collapsed into an ordinary git/local dependency BEFORE any of the
		// BFS's own key-based bookkeeping below runs -- its placeholder
		// RepoURL ("_marketplace/<mkt>/<name>") has no real repository
		// identity to dedupe/pin against. Once collapsed, entry.ref is an
		// ordinary dependency for the rest of this loop iteration (and any
		// re-enqueue) -- ClassifyReference below will never again see
		// KindMarketplace for it.
		if entry.ref.Source == "marketplace" {
			resolved, provenance, err := resolveMarketplaceEntry(cfg.MarketplaceResolve, entry.ref, "")
			if err != nil {
				return nil, err
			}
			entry.ref = resolved
			if provenance != nil {
				if result.MarketplaceProvenance == nil {
					result.MarketplaceProvenance = map[string]*MarketplaceProvenance{}
				}
				// Keyed by depKey (raw), NOT bfsKey: this map is matched up
				// downstream against ResolvedDep.Key, which is always the
				// first-declared literal depKey (see the result-building
				// loop's displayKey), never the canonical bookkeeping key.
				result.MarketplaceProvenance[depKey(resolved)] = provenance
			}
		}

		key := bfsKey(entry.ref)
		kind := ClassifyReference(entry.ref)

		ce := ConstraintEntry{
			Chain:      entry.chain,
			Constraint: entry.ref.Reference,
			Depth:      entry.depth,
			Skills:     entry.ref.OfferedSkills,
			Commit:     entry.ref.PinnedCommit,
		}
		pinnedBefore := len(constraints[key]) > 0 && len(declaredConstraints(constraints[key])) == 0
		constraints[key] = append(constraints[key], ce)
		declared := declaredConstraints(constraints[key])

		if _, exists := kinds[key]; !exists {
			depOrder = append(depOrder, key)
			kinds[key] = kind
			depRefs[key] = entry.ref
		} else if pinnedBefore && ce.Commit == "" {
			kinds[key] = kind
			depRefs[key] = entry.ref
		} else if _, ok := depRefs[key]; !ok {
			kinds[key] = kind
			// mi-fix (MI6): depRefs is per-resolution state cleared by
			// invalidateChildren, but its re-population was gated behind the
			// first-seen kinds check, so a child shared by two independent
			// parents (one re-pinning) never got depRefs re-filled -> result
			// lost VirtualPath / left RepoURL untrimmed. Re-fill it here.
			depRefs[key] = entry.ref
		}

		if d, ok := depDepth[key]; !ok || entry.depth < d {
			depDepth[key] = entry.depth
		}

		if _, done := processed[key]; done && ce.Commit != "" {
			if err := cfg.checkPinnedCommits(key, constraints[key], loaded[key]); err != nil {
				return nil, err
			}
			continue
		}

		// Resolve pin — check lock replay first (req-rs-004)
		var currentPin string
		switch kind {
		case KindRegistry:
			var err error
			currentPin, err = cfg.registryPin(entry.ref, declared, queue, lock)
			if err != nil {
				return nil, err
			}
		case KindGitSemver:
			if pin, ok := lockedTag(depRefs[key], declared, lock); ok {
				pins[key] = pin
				currentPin = pin.Name
				break
			}

			// Fresh resolve: list tags and pick highest in intersection
			var allTags []semver.TagInfo
			var err error
			if referenceTags, ok := tags.(ReferenceTagLister); ok {
				allTags, err = referenceTags.ListTagsForRef(entry.ref)
			} else {
				allTags, err = tags.ListTags(entry.ref.RepoURL)
			}
			if err != nil {
				return nil, fmt.Errorf("listing tags for %s: %w", entry.ref.RepoURL, err)
			}
			winner, err := pickHighestInIntersection(declared, allTags)
			if err != nil {
				return nil, fmt.Errorf("%s", formatConflictDiagnostic(key, declared))
			}
			pins[key] = winner
			currentPin = winner.Name

		case KindGitLiteral:
			if ce.Commit != "" {
				pinRefs[key] = ce.Constraint
				currentPin = ce.Constraint
				break
			}
			ref, err := checkLiteralConflict(declared)
			if err != nil {
				return nil, fmt.Errorf("%s", formatConflictDiagnostic(key, declared))
			}
			if ref != "" || pinnedBefore {
				pinRefs[key] = ref
			}
			currentPin = pinRefs[key]

		default:
			currentPin = entry.ref.Reference
		}

		// Check if this key was already processed with the same pin
		if prevPin, done := processed[key]; done && prevPin == currentPin && !pinnedBefore {
			continue
		}

		// Pin changed (or first time): invalidate stale children
		if _, done := processed[key]; done && !pinnedBefore {
			invalidateChildren(key, childrenOf, depOrder, kinds, constraints, pins, pinRefs, depDepth, depRefs, processed)
		}
		processed[key] = currentPin

		// Load sub-manifest
		resolvedRef := currentPin
		subManifest, err := loader.LoadPackage(entry.ref, resolvedRef)
		if err != nil {
			return nil, fmt.Errorf("loading package %s: %w", key, err)
		}
		loaded[key] = entry.ref
		if err := cfg.checkPinnedCommits(key, constraints[key], entry.ref); err != nil {
			return nil, err
		}
		if pinnedBefore {
			continue
		}
		if subManifest == nil {
			continue // leaf package — no transitive deps
		}

		if err := subManifest.RefuseDependencyMarketplaces(); err != nil {
			return nil, err
		}

		// Track and enqueue children
		var newChildKeys []string
		for _, subDep := range collectRootDeps(subManifest) {
			// Supply-chain guard (HIGH-B): a downloaded, transitive package must
			// not be able to declare a local-filesystem dependency. A
			// `git: <localpath>` would drive a file-transport git clone, and a
			// `path: <dir>` a directory copy, of an attacker-chosen path on the
			// victim's machine -- a local-read primitive the package author
			// should never control. Every subDep in this loop is transitive
			// (depth >= 2); a local dependency is legitimate only in the ROOT
			// project's own apm.yml (depth 1, never routed through here). Checked
			// BEFORE the marketplace collapse below so a `marketplace:` ref that
			// legitimately resolves to a user-registered local marketplace is not
			// caught here (its raw Source is "marketplace", not local).
			if isLocalFilesystemDep(subDep) && (!subDep.IsLocal || isLocalPackage(entry.ref)) {
				return nil, fmt.Errorf(
					"transitive dependency of %q resolves to a local filesystem path (%q); local dependencies are only allowed in the root project's apm.yml, not in a downloaded package",
					key, localDepPathOf(subDep))
			}
			if subDep.NamesOwnRepository() {
				subDep, err = expandOwnRepository(entry.ref, subDep, resolvedRef, cfg)
				if err != nil {
					return nil, err
				}
			}
			// mi-fix (MI1): a transitive marketplace dict dependency must be
			// collapsed to its real ref HERE, before childKey is computed,
			// not left for dequeue-time collapse. Otherwise childKey is the
			// unresolved placeholder "_marketplace/<mkt>/<name>" while the
			// dequeued entry's `processed`/constraints/etc. end up keyed by
			// the RESOLVED key (e.g. "acme/x") -- invalidateChildren then
			// deletes only the placeholder, and the real key survives a
			// parent re-pin. Resolving here keeps childrenOf/dequeue-time
			// keys identical, so invalidation actually reaches the child.
			if subDep.Source == "marketplace" {
				resolved, provenance, err := resolveMarketplaceEntry(cfg.MarketplaceResolve, subDep, key)
				if err != nil {
					return nil, err
				}
				subDep = resolved
				if provenance != nil {
					if result.MarketplaceProvenance == nil {
						result.MarketplaceProvenance = map[string]*MarketplaceProvenance{}
					}
					// See the root-collapse branch above: keyed by depKey
					// (raw), matching ResolvedDep.Key's displayKey.
					result.MarketplaceProvenance[depKey(resolved)] = provenance
				}
			}

			if cfg.CheckDependency != nil {
				if err := cfg.CheckDependency(subDep, key); err != nil {
					return nil, err
				}
			}
			childKey := bfsKey(subDep)
			newChildKeys = append(newChildKeys, childKey)

			subChain := make([]string, len(entry.chain))
			copy(subChain, entry.chain)
			subChain = append(subChain, formatChainEntry(key, subDep))

			queue = append(queue, queueEntry{
				ref:   subDep,
				depth: entry.depth + 1,
				chain: subChain,
			})
		}
		childrenOf[key] = newChildKeys
	}

	// Build result in deterministic first-seen order, excluding invalidated keys
	for _, key := range depOrder {
		if _, ok := processed[key]; !ok {
			continue // invalidated
		}

		// displayKey (BUG-1): the exposed ResolvedDep.Key/RepoURL is the
		// FIRST-DECLARED literal ref's depKey (raw case/spelling), never the
		// canonical bfsKey used for internal dedup above -- first-declared
		// spelling wins for display/apm_modules materialization (mkt-033
		// convention), even though a later differently-cased/spelled
		// reference to the same repository was folded onto this same node.
		displayKey := key
		if ref := depRefs[key]; ref != nil {
			displayKey = depKey(ref)
		}

		dep := ResolvedDep{
			Key:     displayKey,
			RepoURL: displayKey,
			Kind:    kinds[key],
			Depth:   depDepth[key],
		}

		if ref := depRefs[key]; ref != nil {
			dep.Host = ref.Host
			dep.Port = ref.Port
			dep.ArtifactoryPrefix = ref.ArtifactoryPrefix
			dep.VirtualPath = ref.VirtualPath
			dep.TargetSubset = ref.TargetSubset
			dep.Alias = ref.Alias
			dep.Insecure = ref.IsInsecure()
			dep.AllowInsecure = ref.AllowInsecure
			if dep.VirtualPath != "" {
				dep.RepoURL = strings.TrimSuffix(displayKey, "/"+dep.VirtualPath)
			}
		}

		cs := constraints[key]
		if len(cs) > 0 {
			dep.Constraint = cs[0].Constraint
			dep.ResolvedBy = findTightestParent(cs)
			if declared := declaredConstraints(cs); len(declared) < len(cs) {
				if len(declared) > 0 {
					dep.Constraint = declared[0].Constraint
				}
				dep.ResolvedBy = extractParentKey(shallowest(cs))
			}
			dep.OfferedSkills = offeredSkills(cs)
		}

		switch dep.Kind {
		case KindRegistry:
			dep.ResolvedRef = processed[key]
		case KindGitSemver:
			if pin, ok := pins[key]; ok {
				dep.ResolvedTag = pin.Name
				dep.Commit = pin.Commit
			}
		case KindGitLiteral:
			dep.ResolvedRef = pinRefs[key]
		}

		result.Deps = append(result.Deps, dep)
	}

	return result, nil
}

func offeredSkills(entries []ConstraintEntry) []string {
	var skills []string
	for _, e := range entries {
		if e.Depth > 1 && entries[0].Depth == 1 {
			continue
		}
		if len(e.Skills) == 0 {
			return nil
		}
		skills = append(skills, e.Skills...)
	}
	slices.Sort(skills)
	return slices.Compact(skills)
}

// invalidateChildren recursively removes stale children when a parent re-pins.
func invalidateChildren(
	parentKey string,
	childrenOf map[string][]string,
	depOrder []string,
	kinds map[string]ReferenceKind,
	constraints map[string][]ConstraintEntry,
	pins map[string]semver.TagInfo,
	pinRefs map[string]string,
	depDepth map[string]int,
	depRefs map[string]*manifest.DependencyReference,
	processed map[string]string,
) {
	children := childrenOf[parentKey]
	delete(childrenOf, parentKey)

	for _, childKey := range children {
		delete(processed, childKey)
		delete(constraints, childKey)
		delete(pins, childKey)
		delete(pinRefs, childKey)
		delete(depDepth, childKey)
		delete(depRefs, childKey)
		invalidateChildren(childKey, childrenOf, depOrder, kinds, constraints, pins, pinRefs, depDepth, depRefs, processed)
	}
}

// resolveMarketplaceEntry collapses a single Source=="marketplace" dep via
// resolveFn (mkt-029/033). A nil resolveFn (an existing caller that hasn't
// been updated to wire ResolverConfig.MarketplaceResolve) is a hard error --
// fail loud rather than silently falling through to the old, wrong
// default-case handling (a bogus "_marketplace/..." RepoURL reaching
// PackageLoader/TagLister). resolveFn itself returning an unresolved
// marketplace dep back (Source still "marketplace") is likewise treated as
// an error rather than looping forever or being silently accepted.
func resolveMarketplaceEntry(resolveFn MarketplaceResolveFunc, dep *manifest.DependencyReference, requiredBy string) (*manifest.DependencyReference, *MarketplaceProvenance, error) {
	if resolveFn == nil {
		return nil, nil, fmt.Errorf(
			"cannot resolve marketplace dependency %q (marketplace %q): no marketplace resolver configured",
			dep.MarketplacePluginName, dep.MarketplaceName,
		)
	}
	resolved, provenance, err := resolveFn(dep, requiredBy)
	if err != nil {
		return nil, nil, err
	}
	if resolved == nil {
		return nil, nil, fmt.Errorf(
			"marketplace resolver returned no dependency for %q (marketplace %q)",
			dep.MarketplacePluginName, dep.MarketplaceName,
		)
	}
	if resolved.Source == "marketplace" {
		return nil, nil, fmt.Errorf(
			"marketplace resolver returned an unresolved marketplace dependency for %q (marketplace %q)",
			dep.MarketplacePluginName, dep.MarketplaceName,
		)
	}
	return resolved, provenance, nil
}

func checkNestRejection(m *manifest.Manifest) error {
	if m.ConflictResolution == "nest" {
		return fmt.Errorf("conflict_resolution: nest is reserved for v0.2 (Section 7.2 clause 3)")
	}
	return nil
}

func collectRootDeps(m *manifest.Manifest) []*manifest.DependencyReference {
	if m == nil {
		return nil
	}
	return m.ParsedDeps
}

// collectResolutionRootDeps seeds the top-level BFS queue for the manifest
// being resolved: production dependencies.apm followed by
// devDependencies.apm (F3 fix — devDependencies.apm was parsed into
// m.ParsedDevDeps but never fed into the resolver). The prod-then-dev order
// mirrors Python's apm_resolver.py build_dependency_tree, which queues
// root_deps first and root_dev_deps second (both at depth 1).
//
// Only the TRUE resolution root gets this treatment: a transitive
// dependency's own manifest is walked via collectRootDeps (prod only)
// instead, matching Python -- a dependency's own devDependencies never
// propagate to its consumers.
func collectResolutionRootDeps(m *manifest.Manifest) []*manifest.DependencyReference {
	if m == nil {
		return nil
	}
	if len(m.ParsedDevDeps) == 0 {
		return m.ParsedDeps
	}
	all := make([]*manifest.DependencyReference, 0, len(m.ParsedDeps)+len(m.ParsedDevDeps))
	all = append(all, m.ParsedDeps...)
	all = append(all, m.ParsedDevDeps...)
	return all
}

// isLocalFilesystemDep reports whether ref points at a local filesystem path
// rather than a remote repository: either an explicit `path:` dependency
// (IsLocal) or a `git: <path>` dependency whose value is a local path. The
// predicate for the latter is EXACTLY gitops.resolveCloneURL's own local
// branch condition -- a git dependency with no owner/repo whose RepoURL is
// returned verbatim to `git clone` (Owner=="" && Repo=="" && RepoURL!="").
// Every real remote form the manifest parser accepts (https/ssh/scp URL,
// owner/repo shorthand) always populates Owner AND Repo, so this never
// misclassifies a remote; a scheme is deliberately NOT required, so a value
// that somehow carried a scheme yet no owner/repo is still caught. Used to
// refuse such a dependency when it arrives from a transitive (downloaded)
// package.
func isLocalFilesystemDep(ref *manifest.DependencyReference) bool {
	if ref.IsLocal {
		return true
	}
	return ref.Source == "git" && ref.Owner == "" && ref.Repo == "" && ref.RepoURL != ""
}

// localDepPathOf returns the local filesystem path a local dependency points
// at, for use in a diagnostic (LocalPath for a `path:` dep, RepoURL for a
// `git: <path>` dep).
func localDepPathOf(ref *manifest.DependencyReference) string {
	if ref.LocalPath != "" {
		return ref.LocalPath
	}
	return ref.RepoURL
}

func depKey(ref *manifest.DependencyReference) string {
	if ref.IsLocal {
		return ref.LocalPath
	}
	key := ref.RepoURL
	if ref.VirtualPath != "" {
		key += "/" + ref.VirtualPath
	}
	return key
}

// bfsKey returns the identity Resolve's BFS bookkeeping (constraints, pins,
// processed, depRefs, depOrder, childrenOf, depDepth) dedupes queue entries
// on (BUG-1, design.md §2/H7): manifest.CanonicalRepoIdentity plus a
// virtual-path suffix for any reference that has a stable repository
// identity, so two refs naming the "same repository" under a different
// case/URL spelling (e.g. "Owner/Repo" vs "owner/repo") collapse onto ONE
// BFS node -- fetched once, constrained once, and appearing once in the
// resolved graph -- instead of the raw, case-sensitive depKey silently
// treating them as two unrelated dependencies (which is what produced
// "Resolved 2" for one physical repo, first/second-declared shadow
// conflicts, and a "deployed 0 files" ghost entry). Falls back to depKey's
// raw RepoURL/LocalPath for local/parent references, which have no stable
// repository identity (CanonicalRepoIdentity returns "" for them) and must
// keep resolving to their own distinct path.
//
// This is purely an INTERNAL bookkeeping key -- entry.ref itself (passed to
// TagLister/PackageLoader unchanged) and the final ResolvedDep.Key/RepoURL
// (reconstructed from depRefs[key], the first-declared literal ref, in
// Resolve's result-building loop below) both preserve the original,
// first-declared case/spelling. Never expose this key directly.
func bfsKey(ref *manifest.DependencyReference) string {
	if id := manifest.CanonicalRepoIdentity(ref); id != "" {
		if ref.VirtualPath != "" {
			return id + "/" + ref.VirtualPath
		}
		return id
	}
	return depKey(ref)
}

func formatChainEntry(parent string, dep *manifest.DependencyReference) string {
	key := depKey(dep)
	if dep.Reference != "" {
		return key + "@" + dep.Reference
	}
	return key
}

// findTightestParent returns the unique key of the parent that contributed
// the tightest (most restrictive) constraint. For semver ranges, "tightest"
// means the highest lower bound. Falls back to deepest constraint if
// lower bounds can't be compared.
// Returns "" for direct deps (depth 1, no parent).
func findTightestParent(constraints []ConstraintEntry) string {
	if len(constraints) == 0 {
		return ""
	}
	if len(constraints) == 1 {
		return extractParentKey(constraints[0])
	}

	best := constraints[0]
	for _, ce := range constraints[1:] {
		if isTighterConstraint(ce.Constraint, best.Constraint) {
			best = ce
		}
	}
	return extractParentKey(best)
}

// extractParentKey gets the parent's unique key from the chain.
// Chain format: ["acme/a@^1.0.0", "acme/b@^2.0.0"]
// The parent is the second-to-last entry; if chain has only 1 entry, it's a direct dep.
func extractParentKey(ce ConstraintEntry) string {
	if len(ce.Chain) < 2 {
		return "" // direct dep
	}
	parentEntry := ce.Chain[len(ce.Chain)-2]
	// Strip @constraint suffix to get bare key
	if idx := strings.Index(parentEntry, "@"); idx >= 0 {
		return parentEntry[:idx]
	}
	return parentEntry
}

// isTighterConstraint returns true if a is tighter than b.
// Uses semver lower bound comparison when possible.
func isTighterConstraint(a, b string) bool {
	if a == "" || b == "" {
		return a != ""
	}
	// Try to extract lower bounds from the constraints
	aLo := extractLowerBound(a)
	bLo := extractLowerBound(b)
	if aLo != "" && bLo != "" {
		cmp := semver.CompareVersions(aLo, bLo)
		return cmp > 0 // higher lower bound = tighter
	}
	// Fallback: lexicographic (deterministic)
	return a > b
}

// extractLowerBound attempts to get the lower bound version from a range.
// For "^1.5.0" returns "1.5.0", for "~1.2.3" returns "1.2.3",
// for ">=1.0.0 <2.0.0" returns "1.0.0".
func extractLowerBound(constraint string) string {
	c := strings.TrimSpace(constraint)
	if c == "" || c == "*" {
		return ""
	}
	// Strip prefix operators
	for _, prefix := range []string{"^", "~", ">=", ">", "="} {
		if strings.HasPrefix(c, prefix) {
			ver := strings.TrimSpace(c[len(prefix):])
			// Take first space-delimited token (for ">=1.0.0 <2.0.0")
			if idx := strings.IndexByte(ver, ' '); idx >= 0 {
				ver = ver[:idx]
			}
			return ver
		}
	}
	// Bare version
	return c
}
