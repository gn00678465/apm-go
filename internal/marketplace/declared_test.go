package marketplace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/yamlcore"
)

func declarationNode(t *testing.T, text string) *yaml.Node {
	t.Helper()
	doc, err := yamlcore.SafeLoad([]byte("name: p\nversion: 1.0.0\n" + text))
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := manifest.ParseManifestQuietly(doc)
	if err != nil {
		t.Fatal(err)
	}
	return m.Marketplaces
}

func declare(t *testing.T, text string) (*Declarations, *[]string) {
	t.Helper()
	var said []string
	d, err := ParseDeclarations(declarationNode(t, text), func(s string) { said = append(said, s) })
	if err != nil {
		t.Fatal(err)
	}
	return d, &said
}

func TestParseDeclarationsRefusesMalformedEntries(t *testing.T) {
	const list = "Invalid 'marketplaces' in apm.yml: expected a list of entries with 'name' and 'source', for example:\n  marketplaces:\n    - name: acme\n      source: acme-org/agent-marketplace"
	const first = "Invalid marketplaces[0] in apm.yml: "
	entry := func(fields ...string) string { return "marketplaces:\n  - " + strings.Join(fields, "\n    ") + "\n" }
	for name, c := range map[string]struct{ yml, want string }{
		"scalar":             {"marketplaces: x\n", list},
		"mapping":            {"marketplaces:\n  a: b\n", list},
		"empty mapping":      {"marketplaces: {}\n", list},
		"false":              {"marketplaces: false\n", list},
		"empty string":       {"marketplaces: ''\n", list},
		"scalar entry":       {"marketplaces:\n  - a/b\n", first + "expected a mapping with 'name' and 'source'"},
		"null entry":         {"marketplaces:\n  -\n", first + "expected a mapping with 'name' and 'source'"},
		"unknown keys":       {entry("name: a", "source: a/b", "url: x", "path: y"), first + "unknown key(s) url, path; allowed keys are name, source, ref"},
		"number as key":      {entry("name: a", "source: a/b", "1: x"), first + "unknown key(s) 1; allowed keys are name, source, ref"},
		"no source":          {entry("name: a"), first + "'name' and 'source' are required"},
		"no name":            {entry("source: a/b"), first + "'name' and 'source' are required"},
		"null source":        {entry("name: a", "source:"), first + "'name' and 'source' are required"},
		"empty name":         {entry("name: ''", "source: a/b"), first + "'name' must be a non-empty string"},
		"blank source":       {entry("name: a", "source: '  '"), first + "'source' must be a non-empty string"},
		"number as name":     {entry("name: 12", "source: a/b"), first + "'name' must be a non-empty string"},
		"number as ref":      {entry("name: a", "source: a/b", "ref: 1.0"), first + "'ref' must be a non-empty string"},
		"empty ref":          {entry("name: a", "source: a/b", "ref: ''"), first + "'ref' must be a non-empty string"},
		"plain HTTP":         {entry("name: a", "source: http://h.example/a/b"), first + "source 'http://h.example/a/b' is not valid: Insecure HTTP URL rejected. Use HTTPS for marketplace registration."},
		"one word":           {entry("name: a", "source: justone"), first + "source 'justone' is not valid: Invalid format. Expected OWNER/REPO, HOST/OWNER/REPO, a full HTTPS URL, a local path, or an SSH remote (git@HOST:OWNER/REPO)."},
		"credentials":        {entry("name: a", "source: https://u:s3cret@git.example/a/b"), first + "source 'https://git.example/a/b' is not valid: HTTPS marketplace URLs must not include userinfo"},
		"space in name":      {entry("name: a b", "source: a/b"), first + "name 'a b' must only contain letters, digits, '.', '_' and '-'"},
		"non-ASCII name":     {entry("name: é", "source: a/b"), first + `name '\xe9' must only contain letters, digits, '.', '_' and '-'`},
		"name twice":         {"marketplaces:\n  - name: Shop\n    source: a/b\n  - name: shop\n    source: c/d\n", "Invalid marketplaces[1] in apm.yml: duplicate name 'shop' (also marketplaces[0])"},
		"URL ref twice":      {entry("name: a", "source: https://git.example/a/b#v1", "ref: v2"), first + "source 'https://git.example/a/b#v1' is not valid: Do not combine a git URL #ref with --ref or --branch. Use one ref source."},
		"shorthand ref":      {entry("name: a", "source: a/b#v1", "ref: v2"), first + "source 'a/b#v1' is not valid: Do not combine a git URL #ref with --ref or --branch. Use one ref source."},
		"SSH fragment":       {entry("name: a", "source: git@git.example:a/b.git#v1"), first + "source 'git@git.example:a/b.git#v1' is not valid: SSH URL fragments are not supported; use --ref REF instead."},
		"relative path":      {entry("name: a", "source: ./mk"), first + "local source './mk' must be an absolute path or start with '~/'"},
		"parent path":        {entry("name: a", "source: ../mk"), first + "local source '../mk' must be an absolute path or start with '~/'"},
		"dot directory":      {entry("name: a", "source: .github/plugin/marketplace.json"), first + "local source '.github/plugin/marketplace.json' must be an absolute path or start with '~/'"},
		"ref like a flag":    {entry("name: a", "source: a/b", "ref: --upload-pack=x"), first + "source 'a/b' is not valid: Catalog ref '--upload-pack=x' is not a valid branch, tag or commit."},
		"ref outside origin": {entry("name: a", "source: a/b", "ref: refs/pull/1/head"), first + "source 'a/b' is not valid: Catalog ref 'refs/pull/1/head' must name a branch or tag of the catalog origin, or a commit one of them points to."},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseDeclarations(declarationNode(t, c.yml), nil)
			var declared *manifest.MarketplacesError
			if !errors.As(err, &declared) || err.Error() != "Failed to parse apm.yml: "+c.want {
				t.Fatalf("got  %v\nwant Failed to parse apm.yml: %s", err, c.want)
			}
		})
	}
}

func TestParseDeclarationsRefusesUnusableSources(t *testing.T) {
	for _, source := range []string{".", "ssh://git@git.example/a/b", "https://git.example/a/../b", "http://user:s3cret@git.example/a/b", "name:s3cret@git.example/a/b"} {
		_, err := ParseDeclarations(declarationNode(t, "marketplaces:\n  - name: a\n    source: "+source+"\n"), nil)
		if err == nil || !strings.HasPrefix(err.Error(), "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: source '") {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: the error shows the password: %v", source, err)
		}
	}
}

func TestLocalDeclarationNeedsAPathThatDoesNotDependOnTheWorkingDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	disk := filepath.ToSlash(t.TempDir())
	parse := func(source string) (*Declarations, error) {
		return ParseDeclarations(declarationNode(t, "marketplaces:\n  - name: shop\n    source: '"+source+"'\n"), nil)
	}
	accepted := map[string]string{
		"~/catalog":        filepath.Join(home, "catalog"),
		"file://~/catalog": filepath.Join(home, "catalog"),
		disk:               filepath.FromSlash(disk),
		"file://" + disk:   filepath.FromSlash(disk),
	}
	refused := []string{"./a", "../a", ".github/a", "~a/b", "file://./a", "file://../a", "file://a", "file://a/b", "file://.", "file://", "file://~a/b"}
	if runtime.GOOS == "windows" {
		accepted["file:///"+disk] = filepath.FromSlash(disk)
		accepted[`~\catalog`] = filepath.Join(home, "catalog")
		refused = append(refused, `.\a`, `file://.\a`, "file://C:a")
	} else {
		refused = append(refused, "C:/a", "file://C:/a", `~\catalog`)
	}
	for source, want := range accepted {
		d, err := parse(source)
		if err != nil {
			t.Errorf("%s: %v", source, err)
			continue
		}
		if got := LocalFilesystemPath(d.find("shop").source.URL); got != want {
			t.Errorf("%s names %s, want %s", source, got, want)
		}
	}
	for _, source := range refused {
		want := "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: local source '" + source + "' must be an absolute path or start with '~/'"
		if _, err := parse(source); err == nil || err.Error() != want {
			t.Errorf("%s: error = %v, want %s", source, err, want)
		}
	}
}

func TestParseDeclarationsAcceptsEverySourceForm(t *testing.T) {
	if d, err := ParseDeclarations(nil, nil); d != nil || err != nil {
		t.Fatalf("no marketplaces key: %v, %v", d, err)
	}
	for _, text := range []string{"marketplaces:\n", "marketplaces: []\n"} {
		if d, _ := declare(t, text); d == nil || d.RequireDeclared("shop") == nil {
			t.Errorf("%q is a declaration of no marketplace", text)
		}
	}
	for source, want := range map[string]struct {
		kind SourceKind
		ref  string
	}{
		"acme/catalog":                                      {KindGitHub, "main"},
		"acme/catalog#v1":                                   {KindGitHub, "v1"},
		"https://git.example/a/b":                           {KindGit, "main"},
		"https://git.example/a/b#v1":                        {KindGit, "v1"},
		"https://git.example/marketplace.json":              {KindURL, ""},
		"git@git.example:a/b.git":                           {KindGit, "main"},
		"~/catalog":                                         {KindLocal, ""},
		"' acme/catalog '":                                  {KindGitHub, "main"},
		"https://git.example/a/b\n    ref: feat/x":          {KindGit, "feat/x"},
		"https://git.example/marketplace.json\n    ref: v1": {KindURL, ""},
		"acme/catalog\n    ref:":                            {KindGitHub, "main"},
	} {
		d, _ := declare(t, "marketplaces:\n  - name: ' Shop '\n    source: "+source+"\n")
		entry := d.find("sHOP")
		if entry == nil {
			t.Errorf("%s: not found by its name in another case", source)
			continue
		}
		if entry.source.Kind() != want.kind || want.ref != "" && entry.source.Ref != want.ref {
			t.Errorf("%s: kind %s ref %q, want %s %q", source, entry.source.Kind(), entry.source.Ref, want.kind, want.ref)
		}
	}
}

func localCatalog(t *testing.T, parent, plugin string) string {
	t.Helper()
	dir := filepath.Join(parent, "catalog")
	if err := os.MkdirAll(filepath.Join(dir, plugin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "marketplace.json"), []byte(`{"name":"shop","plugins":[{"name":"`+plugin+`","source":"./`+plugin+`"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(dir)
}

func TestResolvePluginTakesTheDeclaredCatalogOverTheRegisteredOne(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	config := t.TempDir()
	t.Setenv("APM_CONFIG_DIR", config)
	declaredDir, registeredDir := localCatalog(t, t.TempDir(), "demo"), localCatalog(t, home, "demo")
	text := "marketplaces:\n  - name: shop\n    source: " + declaredDir + "\n"

	d, said := declare(t, text)
	res, err := ResolvePlugin(context.Background(), "demo", "shop", ResolveOptions{Declared: d})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(filepath.FromSlash(declaredDir), "demo"); res.Canonical != want {
		t.Errorf("resolved to %s, want %s", res.Canonical, want)
	}
	if entries, _ := os.ReadDir(config); len(entries) != 0 || len(*said) != 0 {
		t.Errorf("a declaration with no registration wrote %v and said %q", entries, *said)
	}

	if err := AddSource(MarketplaceSource{Name: "Shop", URL: filepath.FromSlash(registeredDir)}); err != nil {
		t.Fatal(err)
	}
	d, said = declare(t, text)
	for range 2 {
		if res, err = ResolvePlugin(context.Background(), "demo", "SHOP", ResolveOptions{Declared: d}); err != nil {
			t.Fatal(err)
		}
	}
	if want := filepath.Join(filepath.FromSlash(declaredDir), "demo"); res.Canonical != want {
		t.Errorf("resolved to %s, want %s", res.Canonical, want)
	}
	want := "Using marketplace 'shop' from apm.yml (" + filepath.FromSlash(declaredDir) + "); the registered 'Shop' (" + filepath.Join("~", "catalog") + ") is not used in this project."
	if len(*said) != 1 || (*said)[0] != want {
		t.Errorf("said %q, want once %q", *said, want)
	}
}

func TestIsLocalAsksTheDeclarationBeforeTheRegistration(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	dir := localCatalog(t, t.TempDir(), "demo")
	for _, name := range []string{"both", "here"} {
		if err := AddSource(MarketplaceSource{Name: name, URL: filepath.FromSlash(dir)}); err != nil {
			t.Fatal(err)
		}
	}
	d, _ := declare(t, "marketplaces:\n  - name: both\n    source: acme/catalog\n  - name: shop\n    source: "+dir+"\n")
	for name, want := range map[string]bool{"both": false, "Shop": true, "HERE": true, "none": false} {
		if got := d.IsLocal(name); got != want {
			t.Errorf("IsLocal(%s) = %v, want %v", name, got, want)
		}
	}
}

func TestRefSwapWarningNamesTheDeclaredMarketplaceAlone(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	d, _ := declare(t, "marketplaces:\n  - name: shop\n    source: "+filepath.ToSlash(dir)+"\n")
	resolve := func(ref string) []string {
		t.Helper()
		catalog := `{"name": "shop", "plugins": [{"name": "demo", "version": "1.0.0", "source": {"source": "github", "repo": "a/b", "ref": "` + ref + `"}}]}`
		if err := os.WriteFile(filepath.Join(dir, "marketplace.json"), []byte(catalog), 0o600); err != nil {
			t.Fatal(err)
		}
		res, err := ResolvePlugin(context.Background(), "demo", "shop", ResolveOptions{Declared: d})
		if err != nil {
			t.Fatal(err)
		}
		RecordRefPins([]*RefPin{res.Pin})
		return res.Warnings
	}
	if got := resolve("v1"); len(got) != 0 {
		t.Fatalf("first resolve warned %q", got)
	}
	d, _ = declare(t, "marketplaces:\n  - name: shop\n    source: "+filepath.ToSlash(dir)+"\n")
	want := `Plugin demo@shop ref changed: was "v1", now "v2". This may indicate a ref swap attack.`
	if got := resolve("v2"); len(got) != 1 || got[0] != want {
		t.Errorf("warnings = %q, want %q", got, want)
	}
}

func TestDeclaredCatalogThatCannotBeReadNamesTheEntryToChange(t *testing.T) {
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	missing := filepath.ToSlash(filepath.Join(t.TempDir(), "none"))
	d, _ := declare(t, "marketplaces:\n  - name: shop\n    source: "+missing+"\n")
	_, err := ResolvePlugin(context.Background(), "demo", "shop", ResolveOptions{Declared: d})
	want := "Failed to fetch marketplace 'shop': cannot reach " + filepath.FromSlash(missing) + ": local marketplace path does not exist. Check the 'marketplaces:' entry in apm.yml, then retry."
	if err == nil || err.Error() != want {
		t.Errorf("got  %v\nwant %s", err, want)
	}
}

func TestOriginChangeIsNotedOnceAndOnlyForARecordedOrigin(t *testing.T) {
	d, said := declare(t, "marketplaces:\n  - name: shop\n    source: https://git.example/team/new\n  - name: disk\n    source: ~/catalog\n")
	const old = "https://git.example/team/old"
	for name, c := range map[string]struct {
		marketplace, locked string
		changed             bool
	}{
		"same repository":              {"shop", "ssh://git.example/team/new", false},
		"another repository":           {"SHOP", old, true},
		"lock with no recorded origin": {"shop", "", false},
		"name that is not declared":    {"other", old, false},
		"local declaration":            {"disk", old, true},
	} {
		if got := d.OriginChanged(c.marketplace, c.locked); got != c.changed {
			t.Errorf("%s: changed = %v, want %v", name, got, c.changed)
		}
	}
	d.NoteOriginChange("shop", "")
	d.NoteOriginChange("shop", old)
	d.NoteOriginChange("shop", old)
	want := "Marketplace 'shop' in apm.yml now names https://git.example/team/new; apm.lock.yaml recorded " + old + ". Re-resolving through apm.yml."
	if len(*said) != 1 || (*said)[0] != want {
		t.Errorf("said %q, want once %q", *said, want)
	}
}
