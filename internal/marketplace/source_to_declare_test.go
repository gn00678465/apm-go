package marketplace

import (
	"math/rand/v2"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

func declarationEntry(source, ref string) *yaml.Node {
	text := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.SingleQuotedStyle, Value: value}
	}
	entry := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{text("name"), text("shop"), text("source"), text(source)}}
	if ref != "" {
		entry.Content = append(entry.Content, text("ref"), text(ref))
	}
	return entry
}

func TestSourceToDeclare(t *testing.T) {
	for _, c := range []struct{ raw, host, want string }{
		{"acme/mk", "", "acme/mk"},
		{" acme/mk ", "", "acme/mk"},
		{"acme/mk", "github.com", "acme/mk"},
		{"acme/mk", "GitHub.com", "acme/mk"},
		{"acme/mk", "git.example.com", "git.example.com/acme/mk"},
		{"group/sub/mk", "git.example.com", "git.example.com/group/sub/mk"},
		{"git.example.com/acme/mk", "git.example.com", "git.example.com/acme/mk"},
		{"https://git.example.com/acme/mk.git", "git.example.com", "https://git.example.com/acme/mk.git"},
		{"git@git.example.com:acme/mk", "other.example.com", "git@git.example.com:acme/mk"},
		{"~/shop", "git.example.com", "~/shop"},
	} {
		if got := SourceToDeclare(c.raw, c.host); got != c.want {
			t.Errorf("SourceToDeclare(%q, %q) = %q, want %q", c.raw, c.host, got, c.want)
		}
	}
}

func TestParseDeclarationRefusesWhatAListRefuses(t *testing.T) {
	for _, c := range []struct{ source, ref, want string }{
		{"./shop", "", "must be an absolute path or start with '~/'"},
		{"../shop", "", "must be an absolute path or start with '~/'"},
		{"file://./shop", "", "must be an absolute path or start with '~/'"},
		{"file://shop", "", "must be an absolute path or start with '~/'"},
		{"acme/mk", "a..b", "is not a valid branch, tag or commit"},
		{"acme/mk", "refs/pull/1/head", "must name a branch or tag"},
		{"https://u:s3cret@git.example.com/acme/mk", "", "must not include userinfo"},
		{"~/shop", "", ""},
		{"/srv/shop", "", ""},
		{"acme/mk", "v1", ""},
	} {
		_, err := ParseDeclaration(declarationEntry(c.source, c.ref))
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "s3cret")) {
			t.Errorf("%s %s: %v, want %q", c.source, c.ref, err, c.want)
		}
		list := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{declarationEntry(c.source, c.ref)}}
		if _, listErr := ParseDeclarations(list, nil); (listErr == nil) != (err == nil) {
			t.Errorf("%s %s: the entry alone gives %v, in a list %v", c.source, c.ref, err, listErr)
		}
	}
}

func TestDeclaredSourceReachesWhatAddReachesProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(8, 1228))
	pick := func(from ...string) string { return from[rng.IntN(len(from))] }
	for range 2000 {
		host := pick("github.com", "gitlab.com", "git.example.com", "GitHub.com")
		repo := pick("acme/mk", "acme/mk.git", "group/sub/mk", "acme//mk", "acme%2Fmk")
		raw := pick(repo, host+"/"+repo, "https://"+host+"/"+repo, "git@"+host+":"+repo, "https://"+host+"/x/marketplace.json")
		override := pick("", "", host, "git.example.com")
		added, err := ParseMarketplaceSource(raw, override)
		if err != nil {
			continue
		}
		declared, err := ParseDeclaration(declarationEntry(SourceToDeclare(raw, override), ""))
		if err != nil {
			t.Fatalf("%q --host %q: add takes it, the declaration does not: %v", raw, override, err)
		}
		if !strings.EqualFold(declared.URL, added.URL) || declared.Kind() != added.Kind() {
			t.Fatalf("%q --host %q: add reads %s, the declaration %s", raw, override, added.URL, declared.URL)
		}
	}
}
