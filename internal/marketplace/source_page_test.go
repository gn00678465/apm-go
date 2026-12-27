package marketplace

import (
	"errors"
	"strings"
	"testing"
)

func TestParseMarketplaceSourceRefusesAPageOfARepository(t *testing.T) {
	t.Setenv("GITLAB_HOST", "gitlab.corp.example.com")
	for _, c := range []struct{ source, repository, ref string }{
		{"https://github.com/acme/mk/tree/dev", "https://github.com/acme/mk", "dev"},
		{"https://github.com/acme/mk/tree/dev/?tab=readme", "https://github.com/acme/mk", "dev"},
		{"https://github.com/acme/mk/tree/feature/x", "https://github.com/acme/mk", "feature/x"},
		{"https://github.com/acme/mk/tree/feature%2Fx", "https://github.com/acme/mk", "feature/x"},
		{"https://github.com/acme/mk/blob/dev/.claude-plugin/marketplace.json", "https://github.com/acme/mk", "dev"},
		{"https://github.com/acme/mk/blob/dev/README.md", "https://github.com/acme/mk", "dev"},
		{"https://github.com/acme/mk/tree", "https://github.com/acme/mk", ""},
		{"https://github.com/acme/mk/issues", "https://github.com/acme/mk", ""},
		{"https://corp.ghe.com/acme/mk/tree/dev", "https://corp.ghe.com/acme/mk", "dev"},
		{"https://gitlab.com/group/sub/mk/-/tree/dev?ref_type=heads", "https://gitlab.com/group/sub/mk", "dev"},
		{"https://gitlab.com/group/mk/-/blob/v1/marketplace.json", "https://gitlab.com/group/mk", "v1"},
		{"https://gitlab.com/group/mk/tree/dev", "https://gitlab.com/group/mk", "dev"},
		{"https://gitlab.com/group/mk/-/issues", "https://gitlab.com/group/mk", ""},
		{"https://gitlab.corp.example.com/group/mk/-/tree/dev", "https://gitlab.corp.example.com/group/mk", "dev"},
		{"https://git.example.com:8443/acme/mk/tree/dev", "https://git.example.com:8443/acme/mk", "dev"},
		{"github.com/acme/mk/tree/dev", "https://github.com/acme/mk", "dev"},
		{"acme/mk/tree/dev", "https://github.com/acme/mk", "dev"},
		{"acme/mk/extra", "https://github.com/acme/mk", ""},
		{"gitlab.com/group/sub/mk/-/tree/dev", "https://gitlab.com/group/sub/mk", "dev"},
	} {
		_, err := ParseMarketplaceSource(c.source, "")
		var page *RepositoryPageError
		if !errors.As(err, &page) || page.Repository != c.repository || page.Ref != c.ref {
			t.Errorf("%s: %+v (%v), want %s at %q", c.source, page, err, c.repository, c.ref)
			continue
		}
		if use := c.repository + "#" + c.ref; !strings.HasSuffix(page.Error(), "use "+strings.TrimSuffix(use, "#")) {
			t.Errorf("%s: %s", c.source, page)
		}
		if again, err := ParseMarketplaceSource(page.Repository, ""); err != nil || again.URL != c.repository {
			t.Errorf("the repository of %s is refused: %v", c.source, err)
		}
	}
}

func TestParseMarketplaceSourceKeepsTheWholeRepositoryPath(t *testing.T) {
	for _, c := range []struct {
		source, owner, repo string
		kind                SourceKind
	}{
		{"https://github.com/acme/mk", "acme", "mk", KindGitHub},
		{"https://github.com/acme/mk.git/", "acme", "mk", KindGitHub},
		{"https://github.com/acme/tree", "acme", "tree", KindGitHub},
		{"https://gitlab.com/group/sub/mk", "group/sub", "mk", KindGitLab},
		{"https://gitlab.com/tree/blob.git", "tree", "blob", KindGitLab},
		{"https://git.example.com/mk", "mk", "", KindGit},
		{"https://git.example.com/a/b/c/mk.git", "a/b/c", "mk", KindGit},
		{"https://git.example.com/scm/team/tree", "scm/team", "tree", KindGit},
		{"https://dev.azure.com/org/project/_git/mk", "org/project/_git", "mk", KindGit},
		{"https://raw.githubusercontent.com/acme/mk/main/marketplace.json", "", "", KindURL},
		{"https://github.com/acme/mk/raw/main/marketplace.json", "", "", KindURL},
		{"https://files.example.com/a/b/blob/c/marketplace.json", "", "", KindURL},
	} {
		got, err := ParseMarketplaceSource(c.source, "")
		if err != nil || got.URL != c.source || got.Owner != c.owner || got.Repo != c.repo || got.Kind() != c.kind {
			t.Errorf("%s: %+v, %v", c.source, got, err)
		}
	}
}

func TestSplitSourceRef(t *testing.T) {
	for _, c := range []struct{ raw, source, ref string }{
		{"https://github.com/acme/mk#v1.2.3", "https://github.com/acme/mk", "v1.2.3"},
		{"HTTPS://github.com/acme/mk#main", "HTTPS://github.com/acme/mk", "main"},
		{"https://github.com/acme/mk", "https://github.com/acme/mk", ""},
		{"acme/mk#feature/x", "acme/mk", "feature/x"},
		{"git.example.com/acme/mk#dev", "git.example.com/acme/mk", "dev"},
		{"acme/mk", "acme/mk", ""},
		{"./local#weird", "./local#weird", ""},
		{".github/mk#weird", ".github/mk#weird", ""},
		{`C:\local#weird`, `C:\local#weird`, ""},
		{"file:///local#weird", "file:///local#weird", ""},
		{"git@github.com:acme/mk.git#x", "git@github.com:acme/mk.git#x", ""},
		{"acme/mk#pkg@1.0", "acme/mk", "pkg@1.0"},
		{"https://github.com/acme/mk#pkg@1.0", "https://github.com/acme/mk", "pkg@1.0"},
		{"bob:pass#word@git.example.com/acme/mk", "bob:pass#word@git.example.com/acme/mk", ""},
		{"https://bob:pass#word@git.example.com/acme/mk", "https://bob:pass#word@git.example.com/acme/mk", ""},
	} {
		if source, ref := SplitSourceRef(c.raw); source != c.source || ref != c.ref {
			t.Errorf("%s = %q, %q", c.raw, source, ref)
		}
	}
}

func TestSSHSourceTakesNoFragment(t *testing.T) {
	if _, err := ParseMarketplaceSource("git@github.com:acme/mk#dev", ""); err == nil || !strings.Contains(err.Error(), "use --ref") {
		t.Errorf("error %v", err)
	}
}

func TestRepositoryURLOfARegisteredPageOrTrailingSlash(t *testing.T) {
	for registered, want := range map[string]string{
		"https://github.com/acme/mk/tree/dev":  "https://github.com/acme/mk.git",
		"https://git.example.com:8443/a/mk/":   "https://git.example.com:8443/a/mk.git",
		"https://git.example.com/a/mk.git/":    "https://git.example.com/a/mk.git",
		"https://gitlab.com/g/s/mk/-/tree/dev": "https://gitlab.com/g/s/mk.git",
	} {
		if got := marketplaceHTTPSGitURL(&MarketplaceSource{URL: registered}); got != want {
			t.Errorf("%s = %s, want %s", registered, got, want)
		}
	}
}
