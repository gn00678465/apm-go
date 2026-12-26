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
