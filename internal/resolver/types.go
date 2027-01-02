package resolver

import (
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

// TagLister abstracts git ls-remote for testing.
type TagLister interface {
	ListTags(repoURL string) ([]semver.TagInfo, error)
}

// ReferenceTagLister is an optional extension for tag sources that need the
// full dependency reference to rebuild a remote URL. Plain TagLister mocks
// remain valid; production gitops uses this to preserve host, scheme, and
// ArtifactoryPrefix while resolving semver dependencies.
type ReferenceTagLister interface {
	ListTagsForRef(ref *manifest.DependencyReference) ([]semver.TagInfo, error)
}

// PackageLoader abstracts package download/clone for testing.
// Given a dependency reference and its resolved version, load and parse
// the sub-manifest to discover transitive dependencies.
type PackageLoader interface {
	LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error)
}

type MarketplaceProvenance struct {
	DiscoveredVia         string
	MarketplacePluginName string
	SourceURL             string
	SourceDigest          string
}

type MarketplaceResolveFunc func(dep *manifest.DependencyReference, requiredBy string) (resolved *manifest.DependencyReference, provenance *MarketplaceProvenance, err error)

// ResolverConfig holds resolution configuration.
type ResolverConfig struct {
	RegistryVersions func(*manifest.DependencyReference) (string, []string, error)
	CheckDependency  func(*manifest.DependencyReference, string) error
	LoadedCommit     func(*manifest.DependencyReference) string
	MaxDepth         int // default 50 (req-rs-006)

	// MarketplaceResolve resolves KindMarketplace dependencies (mkt-033).
	// nil (the zero value, e.g. any caller that hasn't been updated to wire
	// it) means a KindMarketplace dependency is a hard error rather than a
	// silent no-op or a bogus placeholder RepoURL reaching PackageLoader/
	// TagLister (fail loud, not fail silent).
	MarketplaceResolve MarketplaceResolveFunc
}

func (c ResolverConfig) maxDepth() int {
	if c.MaxDepth <= 0 {
		return 50
	}
	return c.MaxDepth
}

// ResolvedDep represents a fully resolved dependency in the graph.
type ResolvedDep struct {
	Key               string // unique key (repo_url or repo_url/virtual_path)
	RepoURL           string
	Host              string
	Port              int
	ArtifactoryPrefix string
	VirtualPath       string
	Kind              ReferenceKind
	Constraint        string // original manifest range (verbatim)
	ResolvedTag       string // pinned tag (git-semver)
	ResolvedRef       string // pinned ref (git-literal: branch/tag/SHA)
	Commit            string // resolved commit SHA
	Depth             int
	ResolvedBy        string // chain that contributed tightest constraint
	// TargetSubset is the `targets:` of the reference the resolver kept for
	// this key, the shallowest one (deps/apm_resolver.py:762-773).
	TargetSubset []string
	// Alias, Insecure (an http:// source) and AllowInsecure (its
	// allow_insecure: true) are those of that reference too.
	Alias         string
	Insecure      bool
	AllowInsecure bool
	OfferedSkills []string
}

func (d ResolvedDep) Identity() string {
	ref, err := manifest.ParseDepString(d.RepoURL)
	if err != nil {
		ref = &manifest.DependencyReference{RepoURL: d.RepoURL}
	}
	if d.Host != "" {
		ref.Host = d.Host
	}
	id := manifest.CanonicalRepoIdentity(ref)
	if id == "" || d.VirtualPath == "" {
		return id
	}
	return id + "/" + d.VirtualPath
}

func (d ResolvedDep) ModuleDir() string {
	source := ""
	if d.Kind == KindRegistry {
		source = "registry"
	}
	return manifest.ModuleDirIn(source, d.RepoURL, d.Host, d.VirtualPath, d.Alias)
}

// ConstraintEntry records one constraint path to a package identity.
type ConstraintEntry struct {
	Chain      []string // chain from root: ["owner/repo@^1.2.0", "owner/bar@^2.0.0"]
	Constraint string   // the ref/range for this entry
	Depth      int
	Skills     []string
	Commit     string
}

// ResolutionResult is the output of the resolver.
type ResolutionResult struct {
	Deps        []ResolvedDep
	Diagnostics []manifest.Diagnostic

	// MarketplaceProvenance carries the provenance MarketplaceResolveFunc
	// returned for every KindMarketplace dependency Resolve collapsed during
	// this call (mkt-031), keyed identically to ResolvedDep.Key (the same
	// depKey/deploy.DepRefKey coordinate). nil/empty when no marketplace
	// dependency was resolved. Callers merge this into whatever provenance
	// map they build from other sources (e.g. cmd/apm-go's CLI
	// PLUGIN@MARKETPLACE positional-argument path).
	MarketplaceProvenance map[string]*MarketplaceProvenance
}
