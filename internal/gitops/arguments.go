package gitops

import (
	"regexp"
	"slices"
	"strings"

	"github.com/apm-go/apm/internal/manifest"
)

var (
	argumentCredentials []string
	shorthandRe         = regexp.MustCompile(`^-[A-Za-z]{2}`)
	passwordStartRe     = regexp.MustCompile(`:(?:/?[^/]|/$)`)
)

func RememberArguments(args ...string) (restore func()) {
	prev := argumentCredentials
	all := slices.Clone(prev)
	for _, arg := range args {
		_, value, _ := strings.Cut(arg, "=")
		candidates := []string{arg, value}
		if shorthand := shorthandRe.FindStringIndex(arg); shorthand != nil {
			candidates = append(candidates, arg[2:], arg[shorthand[1]:])
		}
		for _, one := range candidates {
			if credentials := credentialsOf(one); credentials != "" {
				all = append(all, credentials)
				if cut, _, found := strings.Cut(credentials, "="); found && passwordStartRe.MatchString(cut) {
					all = append(all, strings.TrimSpace(cut))
				}
			}
		}
	}
	slices.SortFunc(all, func(a, b string) int { return len(b) - len(a) })
	argumentCredentials = all
	return func() { argumentCredentials = prev }
}

func withoutArgumentCredentials(text string) string {
	for _, credentials := range argumentCredentials {
		text = manifest.RemoveCredentials(text, credentials)
	}
	return text
}

func credentialsOf(source string) string {
	at := urlSchemeRe.FindStringIndex(source)
	if at == nil || at[0] != 0 {
		return manifest.NoSchemeCredentials(source)
	}
	rest := source[at[1]:]
	n := strings.Index(rest, "@"+safeURLRest(rest)) + 1
	if !strings.Contains(rest[:n], ":") {
		return ""
	}
	return rest[:n]
}
