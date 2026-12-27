package marketplace

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestSourceOriginDropsWhatDoesNotIdentifyTheRepository(t *testing.T) {
	for url, want := range map[string]string{
		"https://github.com/Team/Cat.git":        "https://github.com/team/cat",
		"https://git.example:443/a/b":            "https://git.example/a/b",
		"https://git.example:8443/a/b.git":       "https://git.example:8443/a/b",
		"git@git.example:Team/Cat.git":           "ssh://git.example/Team/Cat",
		"deploy@git.example:/a/b":                "ssh://git.example/a/b",
		"ssh://git@git.example:22/a/b.git":       "ssh://git.example/a/b",
		"ssh://git@git.example:2222/a/b":         "ssh://git.example:2222/a/b",
		"https://git.example/a/b?x=1#y":          "https://git.example/a/b",
		"git@github.com:Team/Cat":                "ssh://github.com/team/cat",
		"https://git.example/a/b.git.git":        "https://git.example/a/b.git.git",
		"https://git.example/a/b.git/":           "https://git.example/a/b",
		"https://git.example/a/b/.git":           "https://git.example/a/b",
		"HTTPS://GitLab.com/A/B":                 "https://gitlab.com/a/b",
		"https://git.example/marketplace.json?v": "https://git.example/marketplace.json?v",
	} {
		if got := SourceOrigin(&MarketplaceSource{URL: url}); got != want {
			t.Errorf("SourceOrigin(%s) = %s, want %s", url, got, want)
		}
	}
}

func TestRecordedOriginIsReadBackAsWrittenProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(50, 6))
	pick := func(from ...string) string { return from[rng.IntN(len(from))] }
	type origin struct{ repo, recorded string }
	var seen []origin
	for range 3000 {
		host := pick("git.example", "github.com", "Git.Example:443", "git.example:8443")
		repo := pick("a", "b") + "/" + pick("r", "R", "r.git", "r.git.git", "git", ".git", "r.gitx", "r.js")
		url := pick("https://", "https://u@", "ssh://git@", "") + host + pick("/", "//") + repo + pick("", "/", "//", ".git", ".git/", "/.git", " ")
		recorded := SourceOrigin(&MarketplaceSource{URL: url})
		if again := normalizeRepoURL(recorded); again != recorded {
			t.Fatalf("%q is recorded as %q and read back as %q", url, recorded, again)
		}
		if !SameOrigin(recorded, url) || !SameOrigin(url, recorded) {
			t.Fatalf("%q does not match its own record %q", url, recorded)
		}
		seen = append(seen, origin{url, recorded})
	}
	for range 20000 {
		a, b := seen[rng.IntN(len(seen))], seen[rng.IntN(len(seen))]
		_, x, _ := strings.Cut(a.recorded, "://")
		_, y, _ := strings.Cut(b.recorded, "://")
		if SameOrigin(a.recorded, b.repo) != (x == y) {
			t.Fatalf("the lock records %q for %q; the declaration %q (%q) matches = %v", a.recorded, a.repo, b.repo, b.recorded, x != y)
		}
	}
	for _, pair := range [][2]string{{"https://git.example/a/b.git.git", "https://git.example/a/b"}, {"https://git.example/a/b.git.git", "https://git.example/a/b.git"}} {
		if SameOrigin(SourceOrigin(&MarketplaceSource{URL: pair[0]}), pair[1]) {
			t.Errorf("%s and %s are two repositories", pair[0], pair[1])
		}
	}
}

func TestSameOriginProperty(t *testing.T) {
	rng := rand.New(rand.NewPCG(50, 1))
	word := func() string {
		b := make([]byte, 1+rng.IntN(8))
		for i := range b {
			b[i] = "abcxyzABC019-_"[rng.IntN(14)]
		}
		return "r" + string(b)
	}
	for i := range 500 {
		host, path := strings.ToLower(word())+".example", word()+"/"+word()
		spellings := []string{
			"https://" + host + "/" + path, "https://" + strings.ToUpper(host) + "/" + path + ".git", "https://" + host + ":443/" + path + "/",
			"git@" + host + ":" + path + ".git", "ssh://git@" + host + ":22/" + path, "https://" + word() + ":" + word() + "@" + host + "/" + path, host + "/" + path,
		}
		a, b := spellings[rng.IntN(len(spellings))], spellings[rng.IntN(len(spellings))]
		if !SameOrigin(a, b) || !SameOrigin(b, a) {
			t.Fatalf("case %d: %s and %s are one repository", i, a, b)
		}
		for _, other := range []string{"https://" + host + "/" + path + "x", "https://x" + host + "/" + path, "https://" + host + ":8443/" + path, ""} {
			if SameOrigin(a, other) || SameOrigin(other, a) {
				t.Fatalf("case %d: %s and %q are two repositories", i, a, other)
			}
		}
		if origin := normalizeRepoURL(a); normalizeRepoURL(origin) != origin {
			t.Fatalf("case %d: the origin of %s changes when it is read again: %s", i, a, origin)
		}
	}
}
