package manifest

import (
	"encoding/json"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

var (
	noSchemeSourceRe = regexp.MustCompile(`(?s)^([^\s@/\\:]*:.+@)(?:\[[^\]]*\]|[^\s@/\\:]*)[:/\\]`)
	noPasswordRe     = regexp.MustCompile(`@sha[0-9]+:[0-9A-Fa-f]+$|^(?i:localhost|[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+):[0-9]+/(?:[A-Za-z0-9_~-]+(?:\.[A-Za-z0-9_~-]+)*/)*@[A-Za-z0-9_~-]+/[A-Za-z0-9_~-]+(?:\.[A-Za-z0-9_~-]+)*$|^[A-Za-z]:[\\/]|^[A-Za-z][A-Za-z0-9+.-]*://`)
)

func NoSchemeCredentials(source string) string {
	source = strings.TrimSpace(source)
	m := noSchemeSourceRe.FindStringSubmatch(source)
	if m == nil || noPasswordRe.MatchString(source) {
		return ""
	}
	return m[1]
}

func SafeSource(source string) string {
	return strings.Replace(source, NoSchemeCredentials(source), "", 1)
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
