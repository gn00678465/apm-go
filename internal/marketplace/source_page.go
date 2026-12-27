package marketplace

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
)

type RepositoryPageError struct {
	Source, Repository, Ref string
}

func (e *RepositoryPageError) Error() string {
	use := e.Repository
	if e.Ref != "" {
		use += "#" + e.Ref
	}
	return fmt.Sprintf("marketplace source %q is a page of a repository, not a repository; use %s", e.Source, use)
}

func repositoryPage(source string, u *url.URL) *RepositoryPageError {
	segments := nonEmptySegments(u.Path)
	end := len(segments)
	if classifySourceHost(u.Hostname()) == KindGitHub {
		end = min(end, 2)
	}
	for i := 2; i < end; i++ {
		if s := segments[i]; s == "-" || (s == "tree" || s == "blob") && i+1 < len(segments) {
			end = i
		}
	}
	if end == len(segments) {
		return nil
	}
	page := segments[end:]
	if page[0] == "-" {
		page = page[1:]
	}
	repository := url.URL{Scheme: "https", Host: u.Host, Path: "/" + strings.Join(segments[:end], "/")}
	found := &RepositoryPageError{Source: source, Repository: repository.String()}
	if len(page) > 1 {
		switch page[0] {
		case "tree":
			found.Ref = strings.Join(page[1:], "/")
		case "blob":
			found.Ref = page[1]
		}
	}
	return found
}

func SplitSourceRef(raw string) (source, ref string) {
	source, ref, _ = strings.Cut(raw, "#")
	if strings.HasPrefix(strings.ToLower(raw), "https://") {
		if _, err := url.Parse(source); err == nil || !strings.Contains(ref, "@") {
			return source, ref
		}
	} else if isShorthand(raw) && manifest.NoSchemeCredentials(raw) == "" {
		return source, ref
	}
	return raw, ""
}
