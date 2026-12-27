package marketplace

import (
	"crypto/sha256"
	"fmt"
	"regexp"
	"strings"
)

var (
	scpOriginRe   = regexp.MustCompile(`^([a-zA-Z0-9_][a-zA-Z0-9_.+-]*)@([^:/\[\]]+):([^?]+)$`)
	originSchemes = map[string]string{"https": "443", "http": "80", "ssh": "22", "git": "9418"}
	foldedHosts   = map[string]bool{"github.com": true, "gitlab.com": true, "bitbucket.org": true}
)

func SourceOrigin(s *MarketplaceSource) string {
	switch s.Kind() {
	case KindLocal:
		return ""
	case KindURL:
		return s.URL
	}
	return normalizeRepoURL(s.URL)
}

func SameOrigin(a, b string) bool {
	return a != "" && b != "" && originKey(a) == originKey(b)
}

func originKey(origin string) string {
	_, key, _ := strings.Cut(normalizeRepoURL(origin), "://")
	address, _, _ := strings.Cut(origin, "#")
	if _, query, _ := strings.Cut(address, "?"); query != "" {
		key += fmt.Sprintf("?sha256:%x", sha256.Sum256([]byte(query)))
	}
	return key
}

func normalizeRepoURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if m := scpOriginRe.FindStringSubmatch(raw); m != nil && !strings.Contains(raw, "://") {
		raw = "ssh://" + m[2] + "/" + strings.TrimLeft(m[3], "/")
	}
	scheme, rest, ok := strings.Cut(raw, "://")
	if !ok {
		scheme, rest = "https", raw
	}
	scheme = strings.ToLower(scheme)
	rest, _, _ = strings.Cut(rest, "#")
	rest, _, _ = strings.Cut(rest, "?")
	authority, path, _ := strings.Cut(rest, "/")
	host := strings.ToLower(authority[strings.LastIndexByte(authority, '@')+1:])
	host = strings.TrimSuffix(host, ":"+originSchemes[scheme])
	path = strings.TrimRight(strings.TrimSpace(path), "/")
	if repo := strings.TrimRight(strings.TrimSuffix(path, ".git"), "/"); repo != "" && !strings.HasSuffix(repo, ".git") {
		path = repo
	}
	if foldedHosts[host] {
		path = strings.ToLower(path)
	}
	return scheme + "://" + host + "/" + path
}
