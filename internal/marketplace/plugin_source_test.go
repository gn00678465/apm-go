package marketplace

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/semver"
)

func pluginWithSource(t *testing.T, source string) {
	t.Helper()
	t.Setenv("APM_CONFIG_DIR", t.TempDir())
	dir := t.TempDir()
	catalog := `{"name":"mk","owner":{"name":"o"},"plugins":[{"name":"p","source":` + source + `}]}`
	if !json.Valid([]byte(catalog)) {
		t.Fatalf("test setup: %s is no JSON", catalog)
	}
	if err := os.WriteFile(filepath.Join(dir, "marketplace.json"), []byte(catalog), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := AddSource(MarketplaceSource{Name: "mk", URL: dir}); err != nil {
		t.Fatal(err)
	}
}

type remoteParts struct {
	scheme, host string
	port         int
	repo, path   string
	ref          string
}

func partsOf(d *manifest.DependencyReference) remoteParts {
	if d == nil {
		return remoteParts{}
	}
	return remoteParts{d.Scheme, d.Host, d.Port, d.RepoURL, d.VirtualPath, d.Reference}
}

func TestPluginSourceKeepsItsRemote(t *testing.T) {
	for _, tt := range []struct {
		source string
		want   remoteParts
	}{
		{`{"source":"url","url":"https://github.com/acme/in.git"}`, remoteParts{"https", "github.com", 0, "acme/in", "", ""}},
		{`{"source":"url","url":"https://gitlab.com/acme/in.git"}`, remoteParts{"https", "gitlab.com", 0, "acme/in", "", ""}},
		{`{"source":"url","url":"https://gitlab.com/acme/team/in.git"}`, remoteParts{"https", "gitlab.com", 0, "acme/team/in", "", ""}},
		{`{"source":"url","url":"https://git.example.com:8443/acme/in"}`, remoteParts{"https", "git.example.com", 8443, "acme/in", "", ""}},
		{`{"source":"url","url":"http://git.example.com/acme/in"}`, remoteParts{"http", "git.example.com", 0, "acme/in", "", ""}},
		{`{"source":"url","url":"ssh://git@git.example.com:2222/acme/in.git"}`, remoteParts{"ssh", "git.example.com", 2222, "acme/in", "", ""}},
		{`{"source":"url","url":"git@git.example.com:acme/in.git"}`, remoteParts{"git", "git.example.com", 0, "acme/in", "", ""}},
		{`{"source":"url","url":"git.example.com/acme/in"}`, remoteParts{"", "git.example.com", 0, "acme/in", "", ""}},
		{`{"source":"url","url":"https://gitlab.com/acme/in.git#v1.0.0"}`, remoteParts{"https", "gitlab.com", 0, "acme/in", "", "v1.0.0"}},
		{`{"source":"url","url":"https://gitlab.com/acme/in.git","path":"./plugins//in/"}`, remoteParts{}},
		{`{"source":"url","url":"https://gitlab.com/acme/in.git","path":"plugins//in/"}`, remoteParts{"https", "gitlab.com", 0, "acme/in", "plugins/in", ""}},
		{`{"source":"url","url":"https://gitlab.com/acme/in.git","path":"."}`, remoteParts{"https", "gitlab.com", 0, "acme/in", "", ""}},
		{`{"source":"github","repo":"git.example.com/acme/in","ref":"v1.0.0","path":"sub"}`, remoteParts{"", "git.example.com", 0, "acme/in", "sub", "v1.0.0"}},
		{`{"source":"github","repo":"https://git.example.com:8443/acme/in.git","path":"sub"}`, remoteParts{"https", "git.example.com", 8443, "acme/in", "sub", ""}},
		{`{"source":"github","repository":"git@git.example.com:acme/in.git","ref":"v1"}`, remoteParts{"git", "git.example.com", 0, "acme/in", "", "v1"}},
		{`{"source":"gitlab","repo":"gitlab.com/acme/in","ref":"v1.0.0","path":"sub"}`, remoteParts{"", "gitlab.com", 0, "acme/in", "sub", "v1.0.0"}},
		{`{"source":"gitlab","repo":"gitlab.com/acme/team/in","subdir":"sub"}`, remoteParts{"", "gitlab.com", 0, "acme/team/in", "sub", ""}},
		{`{"source":"git-subdir","repo":"git.example.com:8443/acme/in","subdir":"sub"}`, remoteParts{"", "git.example.com", 8443, "acme/in", "sub", ""}},
		{`{"source":"git-subdir","url":"https://github.com/acme/in.git","path":"sub","ref":"v1.0.0"}`, remoteParts{"https", "github.com", 0, "acme/in", "sub", "v1.0.0"}},
		{`{"source":"git-subdir","url":"https://git.example.com:8443/acme/team/in","path":"sub"}`, remoteParts{"https", "git.example.com", 8443, "acme/team/in", "sub", ""}},
		{`{"source":"git-subdir","url":"ssh://git@git.example.com/acme/in","subdir":"sub"}`, remoteParts{"ssh", "git.example.com", 0, "acme/in", "sub", ""}},
		{`{"source":"git-subdir","url":"git@git.example.com:acme/in","path":"sub"}`, remoteParts{"git", "git.example.com", 0, "acme/in", "sub", ""}},
		{`{"source":"gitlab","url":"https://gitlab.com/acme/team/in","path":"sub"}`, remoteParts{"https", "gitlab.com", 0, "acme/team/in", "sub", ""}},
		{`{"source":"github","repo":"acme/in","path":"plugins/x.y","ref":"v1.0.0"}`, remoteParts{"https", "github.com", 0, "acme/in", "plugins/x.y", "v1.0.0"}},
		{`{"source":"git-subdir","url":"acme/in","path":"plugins/x.y"}`, remoteParts{"https", "github.com", 0, "acme/in", "plugins/x.y", ""}},
		{`{"source":"git-subdir","repo":"https://github.com/acme/in","path":"sub"}`, remoteParts{}},
		{`{"source":"git-subdir","url":"file:///srv/acme/in","path":"sub"}`, remoteParts{}},
		{`{"source":"git-subdir","url":"https://github.com/acme/in","path":"../sub"}`, remoteParts{}},
	} {
		t.Run(tt.source, func(t *testing.T) {
			pluginWithSource(t, tt.source)
			got, err := ResolvePlugin(context.Background(), "p", "mk", ResolveOptions{})
			if tt.want.repo == "" {
				if err == nil {
					t.Fatalf("resolved to %+v, want a refusal", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if parts := partsOf(got.DepRef); parts != tt.want {
				t.Errorf("resolved to %+v, want %+v", parts, tt.want)
			}
		})
	}
}

func TestPluginSourceThatNamesNoUsableRemoteIsRefused(t *testing.T) {
	for source, want := range map[string]string{
		`{"source":"gitlab","repo":"acme/in"}`:                                                 "names no host",
		`{"source":"url","url":"https://gitlab.com/acme/in","path":"../x"}`:                    "traversal",
		`{"source":"url","url":"https://gitlab.com/acme/in","path":"a/%2e%2e/x"}`:              "traversal",
		`{"source":"url","url":"https://gitlab.com/acme/in","path":7}`:                         "'path' must be a string",
		`{"source":"url","url":"https://gitlab.com/acme/in","path":"a\u0007b"}`:                "control character",
		`{"source":"github","repo":"git.example.com/acme/in","path":["a"]}`:                    "'path' must be a string",
		`{"source":"github","repo":"acme/in","path":7}`:                                        "'path' must be a string",
		`{"source":"git-subdir","repo":"acme/in","subdir":"../x"}`:                             "traversal",
		`{"source":"url","url":"https://name:SECRETpw@git.example.com/acme/in","path":"../x"}`: "traversal",
	} {
		t.Run(source, func(t *testing.T) {
			pluginWithSource(t, source)
			got, err := ResolvePlugin(context.Background(), "p", "mk", ResolveOptions{})
			if err == nil {
				t.Fatalf("resolved to %+v, want a refusal", got)
			}
			if !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), `"p"`) {
				t.Errorf("refused with %q, want the plugin and %q", err, want)
			}
			if strings.Contains(err.Error(), "SECRETpw") {
				t.Errorf("the refusal prints the password: %q", err)
			}
		})
	}
}

type tagsOfRemote struct {
	asked []remoteParts
	tags  []semver.TagInfo
}

func (l *tagsOfRemote) ListTags(repo string) ([]semver.TagInfo, error) {
	return nil, errors.New("asked for " + repo + " without its host")
}

func (l *tagsOfRemote) ListTagsForRef(ref *manifest.DependencyReference) ([]semver.TagInfo, error) {
	l.asked = append(l.asked, partsOf(ref))
	return l.tags, nil
}

func TestTheUsersVersionIsAskedOfThePluginsOwnRemote(t *testing.T) {
	for spec, want := range map[string]string{"^1.0.0": "v1.2.0", "main": "main", "1.2.4": "1.2.4"} {
		t.Run(spec, func(t *testing.T) {
			pluginWithSource(t, `{"source":"url","url":"https://git.example.com:8443/acme/in","path":"sub"}`)
			tags := &tagsOfRemote{tags: []semver.TagInfo{{Name: "v1.2.0"}, {Name: "v2.0.0"}}}
			got, err := ResolvePlugin(context.Background(), "p", "mk", ResolveOptions{VersionSpec: spec, Tags: tags})
			if err != nil {
				t.Fatal(err)
			}
			if parts, want := partsOf(got.DepRef), (remoteParts{"https", "git.example.com", 8443, "acme/in", "sub", want}); parts != want {
				t.Errorf("resolved to %+v, want %+v", parts, want)
			}
			if spec == "^1.0.0" && (len(tags.asked) != 1 || tags.asked[0].host != "git.example.com" || tags.asked[0].port != 8443) {
				t.Errorf("the range asked %+v", tags.asked)
			}
		})
	}
}

func TestPluginSourceIsPinnedByItsRefOrSHA(t *testing.T) {
	const sha = "0123456789abcdef0123456789ABCDEF01234567"
	catalogRepo := MarketplaceSource{Name: "own", URL: "https://github.com/acme/in", Owner: "acme", Repo: "in", Host: "github.com", Ref: "stable"}
	for name, locator := range map[string]string{
		"url":              `"source":"url","url":"https://github.com/acme/in"`,
		"url, own host":    `"source":"url","url":"https://git.example.com/acme/in"`,
		"url, shorthand":   `"source":"url","url":"acme/in"`,
		"url, fragment":    `"source":"url","url":"https://github.com/acme/in#other"`,
		"github":           `"source":"github","repo":"acme/in"`,
		"github, own host": `"source":"github","repo":"git.example.com/acme/in"`,
		"git-subdir":       `"source":"git-subdir","repo":"acme/in","path":"sub"`,
		"gitlab":           `"source":"gitlab","repo":"gitlab.com/acme/in"`,
	} {
		for _, tt := range []struct{ pin, version, want, refused string }{
			{pin: `"ref":"v1.0.0"`, want: "v1.0.0"},
			{pin: `"sha":" ` + sha + ` "`, want: sha},
			{pin: `"ref":"v1.0.0","sha":"` + sha + `"`, want: sha},
			{pin: `"ref":"v1.0.0","sha":""`, want: "v1.0.0"},
			{pin: `"ref":"v1.0.0","sha":null`, want: "v1.0.0"},
			{pin: `"ref":"v1.0.0","sha":"` + sha + `"`, version: "1.2.4", want: "1.2.4"},
			{pin: `"sha":"0123456"`, refused: `sha "0123456"`},
			{pin: `"sha":"` + sha[:39] + `g"`, refused: "expected a full 40-character commit SHA"},
			{pin: `"sha":1234567`, refused: "sha 1234567"},
			{pin: `"ref":1`, refused: "'ref' must be a string"},
		} {
			t.Run(name+" "+tt.pin+" "+tt.version, func(t *testing.T) {
				pluginWithSource(t, `{`+locator+`,`+tt.pin+`}`)
				got, err := ResolvePlugin(context.Background(), "p", "mk", ResolveOptions{VersionSpec: tt.version})
				if tt.refused != "" {
					if err == nil || !strings.Contains(err.Error(), tt.refused) {
						t.Fatalf("got %+v, %v, want the refusal %q", got, err, tt.refused)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				ref := got.DepRef
				if ref == nil {
					if ref, err = manifest.ParseDepString(got.Canonical); err != nil {
						t.Fatal(err)
					}
				}
				if ref.Reference != tt.want {
					t.Errorf("resolved to ref %q, want %q", ref.Reference, tt.want)
				}
			})
		}
	}
	plugin := &MarketplacePlugin{Name: "p", Source: map[string]any{"source": "github", "repo": "acme/in", "ref": "v1", "sha": sha}}
	if _, ref, err := extractInRepoPathAndRef(plugin, ""); err != nil || ref != sha || !isInMarketplaceSource(plugin, &catalogRepo) {
		t.Errorf("a plugin of the marketplace's own repository is pinned to %q, %v, want the sha", ref, err)
	}
}

func TestPluginOfTheMarketplacesOwnRepositoryKeepsItsRemote(t *testing.T) {
	const relative, bare = `"./plugins/in"`, `"in"`
	for _, tt := range []struct {
		name, url, ref, source, pluginRoot string
		canonical                          string
		want                               remoteParts
	}{
		{name: "github.com", url: "https://github.com/acme/mk", source: relative, canonical: "acme/mk/plugins/in"},
		{name: "github.com at a ref", url: "https://github.com/acme/mk", ref: "v2", source: relative, canonical: "acme/mk/plugins/in#v2"},
		{name: "github.com, pluginRoot", url: "https://github.com/acme/mk", source: bare, pluginRoot: "./plugins", canonical: "acme/mk/plugins/in"},
		{name: "github.com, dotted directory", url: "https://github.com/acme/mk", ref: "v2", source: `"./plugins/x.y"`, want: remoteParts{"https", "github.com", 0, "acme/mk", "plugins/x.y", "v2"}},
		{name: "github.com over SSH", url: "git@github.com:acme/mk.git", source: relative, want: remoteParts{"git", "github.com", 0, "acme/mk", "plugins/in", ""}},
		{name: "ghe.com", url: "https://corp.ghe.com/acme/mk", ref: "v2", source: relative, want: remoteParts{"https", "corp.ghe.com", 0, "acme/mk", "plugins/in", "v2"}},
		{name: "ghe.com, root", url: "https://corp.ghe.com/acme/mk", source: `"./"`, want: remoteParts{"https", "corp.ghe.com", 0, "acme/mk", "", ""}},
		{name: "ghe.com, own repository", url: "https://corp.ghe.com/acme/mk", source: `{"source":"github","repo":"acme/mk","path":"plugins/in"}`, want: remoteParts{"https", "corp.ghe.com", 0, "acme/mk", "plugins/in", ""}},
		{name: "gitlab.com group", url: "https://gitlab.com/acme/team/mk", ref: "main", source: relative, want: remoteParts{"https", "gitlab.com", 0, "acme/team/mk", "plugins/in", ""}},
		{name: "self-hosted, pluginRoot", url: "https://git.example.com/acme/mk", source: bare, pluginRoot: "plugins", want: remoteParts{"https", "git.example.com", 0, "acme/mk", "plugins/in", ""}},
		{name: "self-hosted, port", url: "https://git.example.com:8443/acme/mk.git", source: relative, want: remoteParts{"https", "git.example.com", 8443, "acme/mk", "plugins/in", ""}},
		{name: "self-hosted, SSH", url: "git@git.example.com:acme/mk.git", source: relative, want: remoteParts{"git", "git.example.com", 0, "acme/mk", "plugins/in", ""}},
		{name: "self-hosted, url of the own repository", url: "https://git.example.com/acme/mk", source: `{"source":"url","url":"acme/mk","path":"plugins/in"}`, want: remoteParts{"https", "git.example.com", 0, "acme/mk", "plugins/in", ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			src, err := ParseMarketplaceSource(tt.url, "")
			if err != nil {
				t.Fatal(err)
			}
			src.Name, src.Ref, src.Path = "mk", tt.ref, "marketplace.json"
			plugin := &MarketplacePlugin{Name: "in"}
			if err := json.Unmarshal([]byte(tt.source), &plugin.Source); err != nil {
				t.Fatal(err)
			}
			canonical, ref, err := locatePlugin(plugin, src, tt.pluginRoot)
			if err != nil {
				t.Fatal(err)
			}
			if got := partsOf(ref); got != tt.want || ref == nil && canonical != tt.canonical {
				t.Errorf("located at %q, %+v, want %q, %+v", canonical, got, tt.canonical, tt.want)
			}
		})
	}
}

func TestPluginOfALocalMarketplaceIsBelowItsPluginRoot(t *testing.T) {
	dir := t.TempDir()
	got, err := resolveLocalRelativeSource("in", "./plugins", &MarketplaceSource{Name: "mk", URL: dir})
	if want := filepath.Join(dir, "plugins", "in"); err != nil || got != want {
		t.Errorf("got %q, %v, want %q", got, err, want)
	}
}

func TestRelativePluginOfAManifestURLIsRefused(t *testing.T) {
	src := &MarketplaceSource{Name: "mk", URL: "https://mk.example.com/a/marketplace.json?token=SECRET"}
	for _, source := range []string{"./plugins/in", "./"} {
		canonical, ref, err := locatePlugin(&MarketplacePlugin{Name: "in", Source: source}, src, "")
		if err == nil || !strings.Contains(err.Error(), `the relative source "`+source+`"`) || !strings.Contains(err.Error(), "https://mk.example.com/a/marketplace.json is a file, not a repository") || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%s: got %q, %v, %v, want a refusal that names the file", source, canonical, ref, err)
		}
	}
}
