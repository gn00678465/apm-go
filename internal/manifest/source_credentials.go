package manifest

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	noSchemeSourceRe        = regexp.MustCompile(`(?s)^([^\s@/\\:]*:.+@)(\[[^\]]*\]|[^\s@/\\:]*)[:/\\]`)
	registryScopeRe         = regexp.MustCompile(`^(?i:localhost|[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+):[0-9]+/(?:[A-Za-z0-9_~-]+(?:\.[A-Za-z0-9_~-]+)*/)*@[A-Za-z0-9_~-]+/[A-Za-z0-9_~-]+(?:\.[A-Za-z0-9_~-]+)*$`)
	nonRegistryNoPasswordRe = regexp.MustCompile(`^[A-Za-z]:[\\/]|^[A-Za-z][A-Za-z0-9+.-]*://`)
	trailingDigestRe        = regexp.MustCompile(`(?i)@sha[0-9]+:[0-9A-Fa-f]+$`)
)

func NoSchemeCredentials(source string) string {
	return NoSchemeCredentialsForHost(source, "")
}

func NoSchemeCredentialsForHost(source, host string) string {
	source = strings.TrimSpace(source)
	if nonRegistryNoPasswordRe.MatchString(source) {
		return ""
	}
	known := hostNameOnly(host)
	candidates := []string{source}
	for cur := source; ; {
		loc := trailingDigestRe.FindStringIndex(cur)
		if loc == nil || loc[0] == 0 || cur[loc[0]-1] == '/' || cur[loc[0]-1] == '\\' || cur[loc[0]-1] == '@' {
			break
		}
		cur = cur[:loc[0]]
		candidates = append(candidates, cur)
	}
	base := candidates[len(candidates)-1]
	baseMatch := noSchemeSourceRe.FindStringSubmatch(base)
	baseExempt := baseMatch == nil || (registryScopeRe.MatchString(base) && !strings.HasSuffix(strings.ToLower(base), ".git"))
	if known != "" {
		if baseMatch != nil && strings.EqualFold(baseMatch[2], known) {
			return baseMatch[1]
		}
		if baseExempt {
			for i := len(candidates) - 2; i >= 0; i-- {
				if m := noSchemeSourceRe.FindStringSubmatch(candidates[i]); m != nil && strings.EqualFold(m[2], known) {
					return m[1]
				}
			}
		}
	}
	if baseExempt {
		return ""
	}
	return baseMatch[1]
}

func hostNameOnly(host string) string {
	host = strings.TrimSpace(host)
	if host == "" {
		return ""
	}
	if strings.HasPrefix(host, "[") {
		if end := strings.IndexByte(host, ']'); end >= 0 {
			return host[:end+1]
		}
		return host
	}
	if strings.Count(host, ":") == 1 {
		h, _, _ := strings.Cut(host, ":")
		return h
	}
	return host
}

func SafeSource(source string) string {
	return strings.Replace(source, NoSchemeCredentials(source), "", 1)
}

func SafeSourceForHost(source, host string) string {
	return strings.Replace(source, NoSchemeCredentialsForHost(source, host), "", 1)
}

func SplitList(list string) []string {
	items := strings.Split(list, ",")
	hide := NoSchemeCredentials(list) != ""
	for i, item := range items {
		items[i] = strings.TrimSpace(item)
		if safe := SafeSource(items[i]); hide && safe == items[i] {
			items[i] = "[REDACTED]"
		} else {
			items[i] = safe
		}
	}
	return items
}

func RemoveCredentials(text, credentials string) string {
	if credentials == "" {
		return text
	}
	for _, spelled := range spellings(credentials) {
		text = strings.ReplaceAll(text, spelled, "")
	}
	return text
}

func spellings(s string) []string {
	asJSON, _ := json.Marshal(s)
	return []string{s, filepath.FromSlash(s), filepath.ToSlash(s), inner(strconv.Quote(s)), inner(strconv.QuoteToASCII(s)), inner(string(asJSON)), inner(PyRepr(s)), strings.Map(printableASCII, s)}
}

func inner(quoted string) string { return quoted[1 : len(quoted)-1] }

func printableASCII(r rune) rune {
	if r < ' ' || r > '~' {
		return '?'
	}
	return r
}

type sourceError struct {
	err         error
	credentials string
}

func (e *sourceError) Error() string { return RemoveCredentials(e.err.Error(), e.credentials) }
func (e *sourceError) Unwrap() error { return e.err }

func WithoutCredentials(err error, source string) error {
	if credentials := NoSchemeCredentials(source); err != nil && credentials != "" {
		return &sourceError{err, credentials}
	}
	return err
}
