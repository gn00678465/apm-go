package gitops

import (
	"regexp"
	"strings"
)

const hiddenURL = "[REDACTED]"

var (
	urlSchemeRe   = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://`)
	nextURLRe     = regexp.MustCompile("['\"`][\\s,]+['\"`][A-Za-z][A-Za-z0-9+.-]*://")
	plainHostRe   = regexp.MustCompile(`^(\[[0-9A-Fa-f:.%]*\]|[^:\[\]@]*)(:[0-9]*)?$`)
	scpUserRe     = regexp.MustCompile("(^|[\\s'\"`(<=])([^\\s'\"`()<>=@/\\\\:]+(?::[^\\s'\"`]*)?)@([A-Za-z0-9.-]+|\\[[0-9A-Fa-f:.%]+\\]):([^\\s'\"`]*)")
	scpURLRe      = regexp.MustCompile(`^([^\s@/\\:]+(?::.*)?)@([A-Za-z0-9.-]+|\[[0-9A-Fa-f:.%]+\]):(.*)$`)
	noSchemeRe    = regexp.MustCompile("(^|[\\s'\"`(<=])([^\\s'\"`()<>=@/\\\\:]+:[^\\s'\"`]+)@([A-Za-z0-9.-]+|\\[[0-9A-Fa-f:.%]+\\])([:/][^\\s'\"`])")
	notPasswordRe = regexp.MustCompile(`^([A-Za-z]:[\\/]|[^:]+:[0-9]+/)`)
	quotedPathRe  = regexp.MustCompile("(['\"`])/[^'\"`?\\n]*\\?[^\\n]*=")
	closingQuotes = map[byte]*regexp.Regexp{
		'\'': regexp.MustCompile(`'(?:[\s:;,.)\]]|$)`),
		'"':  regexp.MustCompile(`"(?:[\s:;,.)\]]|$)`),
		'`':  regexp.MustCompile("`(?:[\\s:;,.)\\]]|$)"),
	}
)

func SanitizeGitOutput(s string) string { return sanitizeLines(s, sanitizeText, safeURLRest) }

func SanitizeMessage(s string) string {
	return sanitizeLines(s, dropNoSchemePassword, func(url string) string {
		query, hash := strings.IndexByte(url, '?'), strings.IndexByte(url, '#')
		safe := safeURLRest(url)
		if safe != hiddenURL && hash >= 0 && (query < 0 || hash < query) {
			safe += url[hash:]
		}
		if strings.HasPrefix(url, "git@") && url[len("git@"):] == safe {
			return url
		}
		return safe
	})
}

func sanitizeLines(s string, cleanText, cleanURL func(string) string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = sanitizeLine(line, cleanText, cleanURL)
	}
	return strings.Join(lines, "\n")
}

func SafeURL(raw string) string {
	if at := urlSchemeRe.FindStringIndex(raw); at != nil && !strings.ContainsAny(raw[:at[0]], "/?#@") {
		return raw[:at[1]] + safeURLRest(raw[at[1]:])
	}
	m := scpURLRe.FindStringSubmatch(raw)
	if m == nil {
		return dropNoSchemePassword(raw)
	}
	return safeSCP(m[1], m[2], m[3])
}

func dropNoSchemePassword(text string) string {
	return noSchemeRe.ReplaceAllStringFunc(text, func(found string) string {
		m := noSchemeRe.FindStringSubmatch(found)
		if notPasswordRe.MatchString(m[2]) {
			return found
		}
		return m[1] + m[3] + m[4]
	})
}

func sanitizeLine(line string, cleanText, cleanURL func(string) string) string {
	var out strings.Builder
	for {
		at := urlSchemeRe.FindStringIndex(line)
		if at == nil {
			out.WriteString(cleanText(line))
			return out.String()
		}
		out.WriteString(cleanText(line[:at[0]]))
		out.WriteString(line[at[0]:at[1]])
		rest := line[at[1]:]
		n := urlLength(line[:at[0]], rest)
		url := rest[:n]
		safe := cleanURL(url)
		if safe != url && !strings.HasSuffix(url, safe) {
			safe += url[len(strings.TrimRight(url, "'\"`)>:.,;")):]
		}
		out.WriteString(safe)
		line = rest[n:]
	}
}

func urlLength(before, rest string) int {
	token := before[strings.LastIndexAny(before, " \t")+1:]
	if token == "" || closingQuotes[token[0]] == nil {
		if n := strings.IndexAny(rest, " \t\r"); n >= 0 {
			return n
		}
		return len(rest)
	}
	return quotedLength(closingQuotes[token[0]], rest, urlMayGoOn)
}

func quotedLength(closing *regexp.Regexp, rest string, goesOn func(first, all string) bool) int {
	last := len(rest)
	if next := nextURLRe.FindStringIndex(rest); next != nil {
		last = next[0] + 1
	}
	ends := closing.FindAllStringIndex(rest[:last], -1)
	if len(ends) == 0 {
		return len(strings.TrimRight(rest, "\r"))
	}
	first, end := ends[0][0], ends[len(ends)-1][0]
	if goesOn(rest[:first], rest[:end]) {
		return end
	}
	return first
}

func urlMayGoOn(first, all string) bool {
	authority, _ := splitAuthority(first)
	return strings.ContainsAny(first, "?#") || strings.Contains(all, "@") || !plainHostRe.MatchString(authority)
}

func splitAuthority(url string) (authority, rest string) {
	if n := strings.IndexAny(url, `/?#\`); n >= 0 {
		return url[:n], url[n:]
	}
	return url, ""
}

func safeURLRest(url string) string {
	authority, rest := splitAuthority(url)
	query := strings.IndexAny(url, "?#")
	at := strings.LastIndexByte(authority, '@')
	hidden := strings.Contains(rest, "@")
	if hidden && at < 0 && plainHostRe.MatchString(authority) {
		path := rest
		if query >= 0 {
			path = url[len(authority):query]
		}
		hidden = strings.Contains(authority, ":") && strings.Contains(path, "@")
	}
	switch {
	case hidden && query >= 0:
		return hiddenURL
	case hidden:
		at = strings.LastIndexByte(url, '@')
	}
	url = url[at+1:]
	if n := strings.IndexAny(url, "?#"); n >= 0 {
		url = url[:n]
	}
	return url
}

func sanitizeText(text string) string {
	for from := 0; ; {
		at := quotedPathRe.FindStringSubmatchIndex(text[from:])
		if at == nil {
			break
		}
		start := from + at[0] + 1
		path, _, _ := strings.Cut(text[start:], "?")
		n := quotedLength(closingQuotes[text[start-1]], text[start:], func(first, _ string) bool { return strings.Contains(first, "?") })
		if n > len(path) {
			text = text[:start] + path + text[start+n:]
		}
		from = start + len(path)
	}
	return scpUserRe.ReplaceAllStringFunc(dropNoSchemePassword(text), func(found string) string {
		m := scpUserRe.FindStringSubmatch(found)
		return m[1] + safeSCP(m[2], m[3], m[4])
	})
}

func safeSCP(user, host, path string) string {
	path, _, _ = strings.Cut(path, "?")
	if user == "git" {
		return user + "@" + host + ":" + path
	}
	return host + ":" + path
}
