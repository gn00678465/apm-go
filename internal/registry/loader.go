package registry

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/apm-go/apm/internal/archive"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/apm-go/apm/internal/yamlcore"
)

// Resolution is the out-of-band lockfile data a registry install produces. The
// resolver's PackageLoader interface returns only a sub-manifest, so resolved_url
// / resolved_hash / version are collected here keyed by dep unique key.
type Resolution struct {
	ResolvedURL  string
	ResolvedHash string
	Version      string
}

// Loader is a composite PackageLoader: registry-sourced deps go through the HTTP
// consumer (list -> pick exact -> download -> verify -> safe-extract); everything
// else delegates to Next (the git loader).
type Loader struct {
	Registries      map[string]manifest.Registry
	DefaultRegistry string
	ModulesDir      string
	Next            resolver.PackageLoader
	MaxBytes        int64
	MaxEntries      int
	// Cached, when set, returns the resolution the lock records for a
	// package whose directory below ModulesDir still holds what that lock
	// pins for version, which is then not asked for again, as Oracle 0.33.0
	// reuses it (measured, issue #124 item x1).
	Cached func(ref *manifest.DependencyReference, version string) (Resolution, bool)

	LockedHash func(ref *manifest.DependencyReference, version string) string

	Place func(dir string, write func(into string) error) error

	versions    map[[3]string][]VersionEntry
	resolutions map[string]Resolution
	downloaded  map[string]bool
}

// Downloaded reports whether this loader downloaded the package of key (the
// unique key of Resolutions) in this run, rather than taking it from Cached.
func (l *Loader) Downloaded(key string) bool {
	return l.downloaded[key]
}

// Resolutions returns the collected resolved_url/hash/version keyed by dep unique
// key (repo_url or repo_url/virtual_path).
func (l *Loader) Resolutions() map[string]Resolution {
	return l.resolutions
}

func (l *Loader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	if ref == nil || ref.Source != "registry" {
		return l.Next.LoadPackage(ref, resolvedRef)
	}

	name, reg, err := l.source(ref)
	if err != nil {
		return nil, err
	}
	owner, repo, err := splitOwnerRepo(ref.RepoURL)
	if err != nil {
		return nil, err
	}
	key := ref.ModuleDir()
	// sc-002 defense in depth: RepoURL/VirtualPath are only charset-validated
	// at manifest-parse time and do not reject ".." segments, so a plain
	// Contained check after the join alone would miss a ".." that resolves
	// to an unrelated directory still technically inside ModulesDir (e.g. a
	// sibling package) -- ContainedKey rejects any ".." segment outright
	// before the join happens.
	if !archive.ContainedKey(l.ModulesDir, key) {
		return nil, fmt.Errorf("refusing to extract %q outside %s", key, l.ModulesDir)
	}
	destDir := filepath.Join(l.ModulesDir, filepath.FromSlash(key))
	// SafeExtract removes destDir and renames into it, through a symlinked
	// parent too.
	if err := archive.CheckPackageDir(l.ModulesDir, destDir, ref.Alias); err != nil {
		return nil, err
	}
	want := resolvedRef
	if want == "" {
		want = ref.Reference
	}
	if l.Cached != nil {
		if r, ok := l.Cached(ref, want); ok {
			l.record(ref, r)
			return parseSubManifest(destDir)
		}
	}

	client, err := NewClient(reg.URL, ResolveCredential(name), aliasMap(reg), reg.Insecure)
	if err != nil {
		return nil, err
	}

	versions, err := l.list(client, name, owner, repo)
	if err != nil {
		return nil, err
	}
	if want == "" {
		return nil, fmt.Errorf("registry dependency %q requires a version selector", ref.RepoURL)
	}
	var chosen *VersionEntry
	for i := range versions {
		if versions[i].Version == want {
			chosen = &versions[i]
			break
		}
	}
	if chosen == nil {
		return nil, fmt.Errorf("version %q not found for %q in registry %q", want, ref.RepoURL, name)
	}

	body, _, err := client.Download(owner, repo, chosen.Version)
	if err != nil {
		return nil, remediateAuth(err, name)
	}
	// lk-013: verify bytes before extraction; mismatch fails closed and names
	// the entry (entry/expected/actual).
	if err := lockfile.VerifyArchiveBytes(body, chosen.Digest); err != nil {
		return nil, fmt.Errorf("%s: %w", ref.RepoURL, err)
	}
	if l.LockedHash != nil {
		if locked := l.LockedHash(ref, chosen.Version); locked != "" && lockfile.VerifyArchiveBytes(body, locked) != nil {
			return nil, &RepublishedError{Package: uniqueKey(ref), Version: chosen.Version, Locked: locked, Served: lockfile.HashBytes(body)}
		}
	}

	extract := func(into string) error {
		_, err := archive.SafeExtractDir(bytes.NewReader(body), into, ref.VirtualPath, archive.Limits{
			MaxBytes:   l.MaxBytes,
			MaxEntries: l.MaxEntries,
			KeepModes:  true,
		})
		if err != nil {
			return fmt.Errorf("%s %s: %w", ref.RepoURL, chosen.Version, err)
		}
		return nil
	}
	if l.Place != nil {
		err = l.Place(destDir, extract)
	} else {
		err = extract(destDir)
	}
	if err != nil {
		return nil, err
	}

	// lk-016: emit a normalized <algo>:<hex> envelope even if the registry
	// advertised a bare-hex digest (VerifyArchiveBytes already validated it).
	_, digHex, _ := lockfile.ParseHashEnvelope(chosen.Digest)
	if l.downloaded == nil {
		l.downloaded = make(map[string]bool)
	}
	l.downloaded[uniqueKey(ref)] = true
	l.record(ref, Resolution{
		ResolvedURL:  client.ArchiveURL(owner, repo, chosen.Version),
		ResolvedHash: lockfile.HashEnvelope("sha256", digHex),
		Version:      chosen.Version,
	})

	return parseSubManifest(destDir)
}

func (l *Loader) source(ref *manifest.DependencyReference) (string, manifest.Registry, error) {
	name := ref.RegistryName
	if name == "" {
		name = l.DefaultRegistry
	}
	if name == "" {
		return "", manifest.Registry{}, fmt.Errorf("registry dependency %q has no registry and no default registry is configured", ref.RepoURL)
	}
	reg, ok := l.Registries[name]
	if !ok {
		return "", manifest.Registry{}, fmt.Errorf("registry %q is not configured in registries:", name)
	}
	return name, reg, nil
}

func (l *Loader) list(client *Client, name, owner, repo string) ([]VersionEntry, error) {
	key := [3]string{name, owner, repo}
	if versions, ok := l.versions[key]; ok {
		return versions, nil
	}
	versions, err := client.ListVersions(owner, repo)
	if err != nil {
		return nil, remediateAuth(err, name)
	}
	if l.versions == nil {
		l.versions = make(map[[3]string][]VersionEntry)
	}
	l.versions[key] = versions
	return versions, nil
}

func (l *Loader) RegistryVersions(ref *manifest.DependencyReference) (string, []string, error) {
	name, reg, err := l.source(ref)
	if err != nil {
		return "", nil, err
	}
	owner, repo, err := splitOwnerRepo(ref.RepoURL)
	if err != nil {
		return "", nil, err
	}
	client, err := NewClient(reg.URL, ResolveCredential(name), aliasMap(reg), reg.Insecure)
	if err != nil {
		return "", nil, err
	}
	entries, err := l.list(client, name, owner, repo)
	if err != nil {
		return "", nil, err
	}
	versions := make([]string, len(entries))
	for i, v := range entries {
		versions[i] = v.Version
	}
	return name, versions, nil
}

type RepublishedError struct {
	Package, Version, Locked, Served string
}

func (e *RepublishedError) Error() string {
	return fmt.Sprintf("the registry now serves other content as %s %s: apm.lock.yaml records %s, the registry sent %s; "+
		"if you trust the new content, delete the 'resolved_hash:' line of %s in apm.lock.yaml and run the command again",
		e.Package, e.Version, e.Locked, e.Served, e.Package)
}

// record keeps r as the resolution of ref, by its unique key.
func (l *Loader) record(ref *manifest.DependencyReference, r Resolution) {
	if l.resolutions == nil {
		l.resolutions = make(map[string]Resolution)
	}
	l.resolutions[uniqueKey(ref)] = r
}

// uniqueKey is the key of ref in Resolutions: repo_url, or
// repo_url/virtual_path.
func uniqueKey(ref *manifest.DependencyReference) string {
	if ref.VirtualPath != "" {
		return ref.RepoURL + "/" + ref.VirtualPath
	}
	return ref.RepoURL
}

// remediateAuth appends a redacted remediation hint to a 401/403 registry error
// pointing at the env-var credential source (req-sc-007: source descriptor, never
// the literal). Non-auth errors pass through unchanged.
func remediateAuth(err error, registryName string) error {
	var he *HTTPError
	if errors.As(err, &he) && (he.Status == 401 || he.Status == 403) {
		n := envSuffix(registryName)
		return fmt.Errorf("%w; set APM_REGISTRY_TOKEN_%s (or APM_REGISTRY_USER_%s + APM_REGISTRY_PASS_%s)", err, n, n, n)
	}
	return err
}

// RemediateFetchAuth is the lockfile-replay equivalent of remediateAuth: it
// resolves the registry name that owns resolvedURL (to name the env var) and
// appends the 401/403 remediation hint. Used by the frozen network replay path.
func RemediateFetchAuth(err error, resolvedURL string, registries map[string]manifest.Registry) error {
	var he *HTTPError
	if !errors.As(err, &he) || (he.Status != 401 && he.Status != 403) {
		return err
	}
	for name, reg := range registries {
		base := strings.TrimRight(strings.TrimSpace(reg.URL), "/")
		if base != "" && (resolvedURL == base || strings.HasPrefix(resolvedURL, base+"/")) {
			return remediateAuth(err, name)
		}
	}
	return fmt.Errorf("%w; set the APM_REGISTRY_TOKEN_<NAME> for this registry", err)
}

// ClientForURL builds a client for a lockfile-replay fetch: it finds the
// configured registry whose base URL owns resolvedURL (to resolve its
// credential + insecure + aliases), else falls back to an anonymous client
// scoped to the URL's scheme+host (matches the original apm-cli replay path).
func ClientForURL(resolvedURL string, registries map[string]manifest.Registry) (*Client, error) {
	for name, reg := range registries {
		base := strings.TrimRight(strings.TrimSpace(reg.URL), "/")
		if base != "" && (resolvedURL == base || strings.HasPrefix(resolvedURL, base+"/")) {
			return NewClient(reg.URL, ResolveCredential(name), aliasMap(reg), reg.Insecure)
		}
	}
	u, err := url.Parse(resolvedURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("cannot build client for resolved_url %q", resolvedURL)
	}
	return NewClient(u.Scheme+"://"+u.Host, Credential{}, nil, false)
}

// splitOwnerRepo splits "owner/repo" (or longer paths, last segment = repo).
func splitOwnerRepo(repoURL string) (string, string, error) {
	var parts []string
	for _, p := range strings.Split(repoURL, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 2 {
		return "", "", fmt.Errorf("registry dependency %q needs an owner/repo identity", repoURL)
	}
	if len(parts) == 2 {
		return parts[0], parts[1], nil
	}
	return strings.Join(parts[:len(parts)-1], "/"), parts[len(parts)-1], nil
}

// aliasMap builds credsec's host-class alias map ({primaryHost: aliases}) from a
// registry entry. Returns nil when the registry declares no aliases.
func aliasMap(reg manifest.Registry) map[string][]string {
	if len(reg.Aliases) == 0 {
		return nil
	}
	u, err := url.Parse(reg.URL)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	return map[string][]string{u.Hostname(): reg.Aliases}
}

func parseSubManifest(dir string) (*manifest.Manifest, error) {
	data, err := os.ReadFile(filepath.Join(dir, "apm.yml"))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // leaf package
		}
		return nil, err
	}
	node, err := yamlcore.SafeLoad(data)
	if err != nil {
		return nil, fmt.Errorf("parse extracted apm.yml: %w", err)
	}
	m, _, err := manifest.ParseManifest(node)
	if err != nil {
		return nil, fmt.Errorf("validate extracted apm.yml: %w", err)
	}
	return m, nil
}
