package marketplace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
)

var (
	aliasRe        = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	forbiddenRefRe = regexp.MustCompile(`[\x00-\x20\x7f~^:?*\[\\]`)
)

func declarationErrorf(format string, args ...any) error {
	return &manifest.MarketplacesError{Text: fmt.Sprintf(format, args...)}
}

type declaration struct {
	name    string
	written string
	source  *MarketplaceSource
	catalog *MarketplaceManifest
	noted   bool
}

type Declarations struct {
	entries map[string]*declaration
	notice  func(string)
}

func ParseDeclarations(node *yaml.Node, notice func(string)) (*Declarations, error) {
	if node == nil {
		return nil, nil
	}
	d := &Declarations{entries: map[string]*declaration{}, notice: notice}
	value := manifest.PyYAML11Value(node)
	if value.Tag == "!!null" {
		return d, nil
	}
	if value.Kind != yaml.SequenceNode {
		return nil, declarationErrorf("Failed to parse apm.yml: Invalid 'marketplaces' in apm.yml: expected a list of entries with 'name' and 'source', for example:\n  marketplaces:\n    - name: acme\n      source: acme-org/agent-marketplace")
	}
	index := map[string]int{}
	for i, item := range value.Content {
		entry, err := parseDeclaration(item)
		if err == nil {
			if first, ok := index[strings.ToLower(entry.name)]; ok {
				err = fmt.Errorf("duplicate name '%s' (also marketplaces[%d])", entry.name, first)
			}
		}
		if err != nil {
			return nil, declarationErrorf("Failed to parse apm.yml: Invalid marketplaces[%d] in apm.yml: %v", i, err)
		}
		index[strings.ToLower(entry.name)] = i
		d.entries[strings.ToLower(entry.name)] = entry
	}
	return d, nil
}

func parseDeclaration(item *yaml.Node) (*declaration, error) {
	if item.Kind != yaml.MappingNode {
		return nil, errors.New("expected a mapping with 'name' and 'source'")
	}
	fields := map[string]*yaml.Node{}
	var unknown []string
	for i := 0; i+1 < len(item.Content); i += 2 {
		key := item.Content[i]
		if key.Tag == "!!str" && (key.Value == "name" || key.Value == "source" || key.Value == "ref") {
			fields[key.Value] = item.Content[i+1]
		} else {
			unknown = append(unknown, manifest.ASCIIText(key.Value))
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("unknown key(s) %s; allowed keys are name, source, ref", strings.Join(unknown, ", "))
	}
	text := map[string]string{}
	for _, key := range []string{"name", "source", "ref"} {
		value := fields[key]
		if value == nil || value.Tag == "!!null" {
			continue
		}
		text[key] = strings.TrimSpace(value.Value)
		if value.Tag != "!!str" || text[key] == "" {
			return nil, fmt.Errorf("'%s' must be a non-empty string", key)
		}
	}
	name, written := text["name"], text["source"]
	if name == "" || written == "" {
		return nil, errors.New("'name' and 'source' are required")
	}
	if !IsAlias(name) {
		return nil, fmt.Errorf("name '%s' must only contain letters, digits, '.', '_' and '-'", manifest.ASCIIText(name))
	}
	source, err := parseDeclaredSource(written, text["ref"])
	if err != nil {
		return nil, fmt.Errorf("source '%s' is not valid: %w", shownSource(written), manifest.WithoutCredentials(err, written))
	}
	if source.Kind() == KindLocal && !isFixedLocalPath(written) {
		return nil, fmt.Errorf("local source '%s' must be an absolute path or start with '~/'", manifest.ASCIIText(written))
	}
	source.Name = name
	return &declaration{name: name, written: written, source: source}, nil
}

func ParseDeclaration(entry *yaml.Node) (*MarketplaceSource, error) {
	d, err := parseDeclaration(manifest.PyYAML11Value(entry))
	if err != nil {
		return nil, err
	}
	return d.source, nil
}

func SourceToDeclare(raw, host string) string {
	raw = strings.TrimSpace(raw)
	chosen, err := ParseMarketplaceSource(raw, host)
	if err != nil || host == "" {
		return raw
	}
	if plain, err := ParseMarketplaceSource(raw, ""); err == nil && strings.EqualFold(plain.URL, chosen.URL) {
		return raw
	}
	return host + "/" + raw
}

func isFixedLocalPath(written string) bool {
	path := LocalFilesystemPath(written)
	return filepath.IsAbs(path) || strings.HasPrefix(path, "/") || path == "~" || strings.HasPrefix(path, "~/") ||
		runtime.GOOS == "windows" && strings.HasPrefix(path, `~\`)
}

func IsAlias(name string) bool { return aliasRe.MatchString(name) }

func parseDeclaredSource(written, ref string) (*MarketplaceSource, error) {
	base, fragment := SplitSourceRef(written)
	if scpLikeSourceRe.MatchString(written) && strings.Contains(written, "#") {
		return nil, errors.New("SSH URL fragments are not supported; use --ref REF instead.")
	}
	if fragment != "" && ref != "" {
		return nil, errors.New("Do not combine a git URL #ref with --ref or --branch. Use one ref source.")
	}
	source, err := ParseMarketplaceSource(base, "")
	switch {
	case strings.HasPrefix(strings.ToLower(base), "http://"):
		return nil, errors.New("Insecure HTTP URL rejected. Use HTTPS for marketplace registration.")
	case errors.Is(err, errSourceCredentials):
		return nil, errors.New("HTTPS marketplace URLs must not include userinfo")
	case errors.Is(err, errSourceShape):
		return nil, errors.New("Invalid format. Expected OWNER/REPO, HOST/OWNER/REPO, a full HTTPS URL, a local path, or an SSH remote (git@HOST:OWNER/REPO).")
	case err != nil:
		return nil, err
	}
	switch source.Kind() {
	case KindURL:
		return source, nil
	case KindLocal:
		return source, checkCatalogRef(ref)
	}
	if fragment != "" {
		ref = fragment
	}
	if ref != "" {
		source.Ref = ref
	}
	return source, checkCatalogRef(ref)
}

func isShorthand(raw string) bool {
	return !strings.Contains(raw, "://") && !looksLikeLocalPath(raw) && !isDotRelativeSource(raw) && !scpLikeSourceRe.MatchString(raw)
}

func checkCatalogRef(ref string) error {
	if ref == "" {
		return nil
	}
	parts := strings.Split(ref, "/")
	valid := !forbiddenRefRe.MatchString(ref) && ref[0] != '-' && ref != "@" && !strings.HasSuffix(ref, ".") &&
		!strings.Contains(ref, "..") && !strings.Contains(ref, "@{")
	for _, part := range parts {
		valid = valid && part != "" && part[0] != '.' && !strings.HasSuffix(part, ".lock")
	}
	if !valid {
		return fmt.Errorf("Catalog ref %s is not a valid branch, tag or commit.", manifest.PyRepr(ref))
	}
	if parts[0] == "refs" && (len(parts) < 3 || parts[1] != "heads" && parts[1] != "tags") {
		return fmt.Errorf("Catalog ref %s must name a branch or tag of the catalog origin, or a commit one of them points to.", manifest.PyRepr(ref))
	}
	return nil
}

func (d *Declarations) find(name string) *declaration {
	if d == nil {
		return nil
	}
	return d.entries[strings.ToLower(name)]
}

func (d *Declarations) IsLocal(name string) bool {
	if entry := d.find(name); entry != nil {
		return entry.source.Kind() == KindLocal
	}
	registered, err := registeredSource(name)
	return err == nil && registered != nil && registered.Kind() == KindLocal
}

func (d *Declarations) RequireDeclared(name string) error {
	if d == nil || d.find(name) != nil {
		return nil
	}
	return declarationErrorf("marketplace '%s' is not declared in the root apm.yml, and a transitive dependency may only use marketplaces the root declares. Add it to apm.yml:\n  marketplaces:\n    - name: %s\n      source: <catalog repository URL>", name, name)
}

func (d *Declarations) originConflict(name, lockedOrigin string) string {
	entry := d.find(name)
	if entry == nil || lockedOrigin == "" {
		return ""
	}
	origin := SourceOrigin(entry.source)
	switch {
	case SameOrigin(origin, lockedOrigin):
		return ""
	case origin == "":
		return entry.written
	}
	return shownSource(origin)
}

func (d *Declarations) OriginChanged(name, lockedOrigin string) bool {
	return d.originConflict(name, lockedOrigin) != ""
}

func (d *Declarations) NoteOriginChange(name, lockedOrigin string) {
	entry := d.find(name)
	declared := d.originConflict(name, lockedOrigin)
	if declared == "" || entry.noted {
		return
	}
	entry.noted = true
	d.notice(fmt.Sprintf("Marketplace '%s' in apm.yml now names %s; apm.lock.yaml recorded %s. Re-resolving through apm.yml.", name, declared, shownSource(lockedOrigin)))
}

func (d *Declarations) FrozenOriginError(name, plugin, lockedOrigin string) error {
	return declarationErrorf("marketplace '%s' in apm.yml now points at %s, but apm.lock.yaml recorded '%s' from %s. apm.yml, apm.lock.yaml and the deployed files were not changed. Run 'apm-go install' without --frozen to re-resolve it through the apm.yml marketplaces: map, then commit apm.lock.yaml.",
		name, d.originConflict(name, lockedOrigin), plugin, shownSource(lockedOrigin))
}

func lookupCatalog(ctx context.Context, name string, declared *Declarations) (*MarketplaceSource, *MarketplaceManifest, error) {
	if entry := declared.find(name); entry != nil {
		err := declared.fetch(ctx, entry)
		return entry.source, entry.catalog, err
	}
	source, err := FindByName(name)
	if err != nil {
		return nil, nil, err
	}
	if source == nil {
		return nil, nil, fmt.Errorf(
			"%w: %q; run `apm-go marketplace add OWNER/REPO` to register it, or `apm-go marketplace list` to see registered marketplaces",
			ErrMarketplaceNotFound, name,
		)
	}
	catalog, err := Fetch(ctx, source)
	return source, catalog, err
}

func (d *Declarations) fetch(ctx context.Context, entry *declaration) error {
	if entry.catalog != nil {
		return nil
	}
	catalog, err := Fetch(ctx, entry.source)
	if err != nil {
		reason, hint := FetchReason(entry.source, err), "Check the 'marketplaces:' entry in apm.yml, then retry."
		var rejected *RewriteRejectedError
		if errors.As(err, &rejected) {
			hint = "Correct the matching Git configuration, then retry."
		}
		return declarationErrorf("Failed to fetch marketplace '%s': %s. %s", entry.name, reason, hint)
	}
	entry.catalog = catalog
	registered, err := registeredSource(entry.name)
	if err != nil {
		return err
	}
	if registered != nil {
		d.notice(fmt.Sprintf("Using marketplace '%s' from apm.yml (%s); the registered '%s' (%s) is not used in this project.",
			entry.name, catalogLabel(entry.source), registered.Name, catalogLabel(registered)))
	}
	return nil
}

func FetchReason(source *MarketplaceSource, err error) string {
	var unreachable *UnreachableError
	var rejected *RewriteRejectedError
	shown := SourceLabel(source)
	switch {
	case errors.As(err, &unreachable):
		return fmt.Sprintf("cannot reach %s: %s", shown, unreachable.Reason)
	case errors.As(err, &rejected):
		return rejected.Reason
	case errors.Is(err, errNoLocalPath):
		return fmt.Sprintf("cannot reach %s: local marketplace path does not exist", shown)
	case errors.Is(err, errNoLocalManifest):
		return fmt.Sprintf("no marketplace.json found in '%s' (checked %s)", shown, strings.Join(localManifestProbeOrder, ", "))
	}
	return err.Error()
}

func SourceLabel(source *MarketplaceSource) string {
	if source.Kind() == KindLocal {
		return LocalFilesystemPath(source.URL)
	}
	return SafeSourceURL(source.URL)
}

func catalogLabel(source *MarketplaceSource) string {
	switch source.Kind() {
	case KindGitHub, KindGitLab:
		if source.Owner != "" && source.Repo != "" {
			return source.Owner + "/" + source.Repo
		}
	case KindLocal:
		label := SourceLabel(source)
		if home, err := os.UserHomeDir(); err == nil {
			if rel, err := filepath.Rel(home, label); err == nil && filepath.IsLocal(rel) {
				return filepath.Join("~", rel)
			}
		}
		return label
	case KindGit:
		return strings.TrimPrefix(SourceLabel(source), "https://")
	}
	return SourceLabel(source)
}

func shownSource(raw string) string {
	return manifest.ASCIIText(gitops.SanitizeMessage(manifest.SafeSource(raw)))
}
