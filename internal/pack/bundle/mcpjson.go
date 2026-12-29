package bundle

import (
	"bytes"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/apm-go/apm/internal/rootfs"
)

// The six secret-value regexes below are ported LITERALLY from
// core/plugin_manifest.py:100-153 (_URL_USERINFO_RE, _INLINE_SECRET_ARG_RE,
// _SPACE_SECRET_ARG_RE, _ENV_ASSIGN_SECRET_RE, _AUTH_SCHEME_RE,
// _KNOWN_SECRET_TOKEN_RE) -- pattern text and application order must match
// that file exactly (design.md Review Gate B). Go's RE2 (regexp package)
// supports every construct these patterns use (\b, \w, \S, character
// classes, non-capturing groups, case-insensitive (?i)); none use
// lookahead/lookbehind, which RE2 lacks.
var (
	urlUserinfoRe     = regexp.MustCompile(`\b([a-zA-Z][\w+.-]*://)([^/?#\s@]+)@`)
	inlineSecretArgRe = regexp.MustCompile(`(?i)(--?[\w.-]*(?:token|secret|password|credential|apikey|key)[\w.-]*=)(\S+)`)
	spaceSecretArgRe  = regexp.MustCompile(`(?i)(--?[\w.-]*(?:token|secret|password|credential|apikey|api-key|key)[\w.-]*\s+)(\S+)`)
	envAssignSecretRe = regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*(?:token|secret|password|credential|apikey|api_key|key)[A-Za-z0-9_]*=)(\S+)`)
	authSchemeRe      = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+([A-Za-z0-9._~+/=-]{8,})`)
	// _KNOWN_SECRET_TOKEN_RE is deliberately case-SENSITIVE in the Python
	// original (no re.IGNORECASE) -- provider prefixes are canonical-case.
	knownSecretTokenRe = regexp.MustCompile(`\b(?:` +
		`gh[posur]_[A-Za-z0-9]{20,}` +
		`|github_pat_[A-Za-z0-9_]{20,}` +
		`|sk-(?:proj-)?[A-Za-z0-9_-]{20,}` +
		`|sk_(?:live|test)_[A-Za-z0-9]{20,}` +
		`|xox[baprs]-[A-Za-z0-9-]{10,}` +
		`|A(?:KIA|SIA)[A-Z0-9]{12,}` +
		`|AIza[A-Za-z0-9_-]{30,}` +
		`|glpat-[A-Za-z0-9_-]{20,}` +
		`|npm_[A-Za-z0-9]{20,}` +
		`|pypi-[A-Za-z0-9_-]{20,}` +
		`|hf_[A-Za-z0-9]{20,}` +
		`|SG\.[A-Za-z0-9_.-]{20,}` +
		`|sbp_[A-Za-z0-9]{20,}` +
		`|dapi[a-f0-9]{32}` +
		`)\b`)
	// secretFlagNameRe anchors the WHOLE string (^...$) -- it identifies a
	// bare array element that IS a secret flag name (e.g. "--token"), as
	// opposed to inlineSecretArgRe which matches "--token=value" inline.
	secretFlagNameRe = regexp.MustCompile(`(?i)^--?[\w.-]*(?:token|secret|password|credential|apikey|api-key|key)[\w.-]*$`)
	envVarRefRe      = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*|\{(?:env:)?[A-Za-z_][A-Za-z0-9_]*\})$`)
	authSchemeAnyRe  = regexp.MustCompile(`(?i)^(Bearer|Basic)\s+(\S.*)$`)
)

const redacted = "***REDACTED***"

func isEnvVarRef(s string) bool {
	return envVarRefRe.MatchString(strings.TrimSpace(s))
}

func recordSecret(secrets *[]string, s string) {
	if secrets == nil {
		return
	}
	trimmed := strings.TrimSpace(s)
	if trimmed == "" || trimmed == redacted || isEnvVarRef(trimmed) {
		return
	}
	if m := authSchemeAnyRe.FindStringSubmatch(trimmed); len(m) == 3 {
		token := strings.TrimSpace(m[2])
		if token == "" || token == redacted || isEnvVarRef(token) {
			return
		}
		*secrets = append(*secrets, token)
	}
	*secrets = append(*secrets, s)
}

func recordURLUserinfo(secrets *[]string, userinfo string) {
	if secrets == nil || userinfo == "" || userinfo == redacted || isEnvVarRef(userinfo) {
		return
	}
	_, pass, hasColon := strings.Cut(userinfo, ":")
	if hasColon {
		passTrim := strings.TrimSpace(pass)
		if passTrim != "" && passTrim != redacted && !isEnvVarRef(passTrim) {
			recordSecret(secrets, pass)
			recordSecret(secrets, userinfo)
		}
		return
	}
	recordSecret(secrets, userinfo)
}

func collectAndReplace(s string, re *regexp.Regexp, repl string, collect func([]string)) string {
	if collect != nil {
		for _, m := range re.FindAllStringSubmatch(s, -1) {
			collect(m)
		}
	}
	return re.ReplaceAllString(s, repl)
}

func collectSecretsFromJSON(value JSONValue, secrets *[]string) {
	if secrets == nil {
		return
	}
	switch value.Kind {
	case KindObject:
		for _, f := range value.O {
			collectSecretsFromJSON(f.Val, secrets)
		}
	case KindArray:
		for _, item := range value.A {
			collectSecretsFromJSON(item, secrets)
		}
	case KindString:
		recordSecret(secrets, value.S)
	}
}

func jsonEscapedContent(s string) string {
	var buf bytes.Buffer
	writeJSONString(&buf, s)
	out := buf.String()
	return out[1 : len(out)-1]
}

func buildSecretSearchTerms(secrets []string) [][]byte {
	seen := make(map[string]bool, len(secrets))
	var terms [][]byte
	add := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		terms = append(terms, []byte(s))
	}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		add(s)
		add(jsonEscapedContent(s))
		if strings.ContainsRune(s, '\'') {
			add(strings.ReplaceAll(s, "'", "''"))
		}
	}
	return terms
}

func containsAnyTerm(data []byte, terms [][]byte) bool {
	for _, term := range terms {
		if bytes.Contains(data, term) {
			return true
		}
	}
	return false
}

func redactPathSecrets(path string, terms [][]byte) string {
	if len(terms) == 0 {
		return path
	}
	type span struct{ start, end int }
	var spans []span
	for _, term := range terms {
		needle := string(term)
		if needle == "" {
			continue
		}
		for offset := 0; offset < len(path); {
			idx := strings.Index(path[offset:], needle)
			if idx < 0 {
				break
			}
			start := offset + idx
			spans = append(spans, span{start: start, end: start + len(needle)})
			offset = start + 1
		}
	}
	if len(spans) == 0 {
		return path
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end > spans[j].end
	})
	merged := spans[:1]
	for _, s := range spans[1:] {
		last := &merged[len(merged)-1]
		if s.start <= last.end {
			if s.end > last.end {
				last.end = s.end
			}
			continue
		}
		merged = append(merged, s)
	}
	var b strings.Builder
	cursor := 0
	for _, s := range merged {
		b.WriteString(path[cursor:s.start])
		b.WriteString(redacted)
		cursor = s.end
	}
	b.WriteString(path[cursor:])
	return b.String()
}

func redactAndSortPaths(paths []string, terms [][]byte) []string {
	seen := make(map[string]bool, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		masked := redactPathSecrets(p, terms)
		if seen[masked] {
			continue
		}
		seen[masked] = true
		out = append(out, masked)
	}
	sort.Strings(out)
	return out
}

func checkBytesForLeakedSecrets(rel string, data []byte, secrets []string) error {
	terms := buildSecretSearchTerms(secrets)
	if len(terms) == 0 || !containsAnyTerm(data, terms) {
		return nil
	}
	return fmt.Errorf("cannot pack bundle -- value(s) removed during MCP secret sanitization still appear in: %s (redacted from error; remove plaintext credentials or use $ENV_VAR references)", redactPathSecrets(rel, terms))
}

func checkBundleForLeakedSecrets(bundleRW *rootfs.RootWriter, secrets []string) error {
	terms := buildSecretSearchTerms(secrets)
	if len(terms) == 0 {
		return nil
	}
	var leaked []string
	err := fs.WalkDir(bundleRW.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == "." || !d.Type().IsRegular() {
			return nil
		}
		data, err := bundleRW.ReadFile(p)
		if err != nil {
			return err
		}
		if containsAnyTerm(data, terms) {
			leaked = append(leaked, p)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if len(leaked) > 0 {
		leaked = redactAndSortPaths(leaked, terms)
		return fmt.Errorf("cannot pack bundle -- value(s) removed during MCP secret sanitization still appear in: %s (redacted from error; remove plaintext credentials or use $ENV_VAR references)", strings.Join(leaked, ", "))
	}
	return nil
}

// redactSecretValues applies all six regexes in sequence (same order as
// _redact_secret_values, plugin_manifest.py:164-172) and reports whether
// anything changed.
func redactSecretValues(s string) (scrubbed string, changed bool) {
	return redactSecretValuesCollect(s, nil)
}

func redactSecretValuesCollect(s string, secrets *[]string) (scrubbed string, changed bool) {
	var urlCollect, group2Collect, wholeCollect func([]string)
	if secrets != nil {
		urlCollect = func(m []string) { recordURLUserinfo(secrets, m[2]) }
		group2Collect = func(m []string) { recordSecret(secrets, m[2]) }
		wholeCollect = func(m []string) { recordSecret(secrets, m[0]) }
	}
	scrubbed = collectAndReplace(s, urlUserinfoRe, "${1}"+redacted+"@", urlCollect)
	scrubbed = collectAndReplace(scrubbed, inlineSecretArgRe, "${1}"+redacted, group2Collect)
	scrubbed = collectAndReplace(scrubbed, spaceSecretArgRe, "${1}"+redacted, group2Collect)
	scrubbed = collectAndReplace(scrubbed, envAssignSecretRe, "${1}"+redacted, group2Collect)
	scrubbed = collectAndReplace(scrubbed, authSchemeRe, "${1} "+redacted, group2Collect)
	scrubbed = collectAndReplace(scrubbed, knownSecretTokenRe, redacted, wholeCollect)
	return scrubbed, scrubbed != s
}

// sensitiveMCPKeyNames/sensitiveMCPKeySubstrings mirror
// _SENSITIVE_MCP_KEY_NAMES/_SENSITIVE_MCP_KEY_SUBSTRINGS
// (plugin_manifest.py:77-92).
var sensitiveMCPKeyNames = map[string]bool{
	"env": true, "environment": true, "headers": true, "authorization": true,
}
var sensitiveMCPKeySubstrings = []string{
	"token", "secret", "password", "credential", "apikey", "key",
}

// isSensitiveMCPKey mirrors _is_sensitive_mcp_key: lowercase + strip
// underscores, then check the exact-name set followed by the (deliberately
// over-broad) substring set.
func isSensitiveMCPKey(key string) bool {
	normalized := strings.ReplaceAll(strings.ToLower(key), "_", "")
	if sensitiveMCPKeyNames[normalized] {
		return true
	}
	for _, sub := range sensitiveMCPKeySubstrings {
		if strings.Contains(normalized, sub) {
			return true
		}
	}
	return false
}

// SanitizeValue recursively strips credential keys and redacts secret
// values under value, mirroring _sanitize_value (plugin_manifest.py:
// 175-214). path is the dotted/indexed path used to report dropped/redacted
// locations (starts as the server name for a top-level server object).
// dropped accumulates every path where a key was dropped or a value was
// redacted, in traversal order.
func SanitizeValue(value JSONValue, path string, dropped *[]string) JSONValue {
	return sanitizeValueWithSecrets(value, path, dropped, nil)
}

func sanitizeValueWithSecrets(value JSONValue, path string, dropped, secrets *[]string) JSONValue {
	switch value.Kind {
	case KindObject:
		return sanitizeObject(value, path, dropped, secrets)
	case KindArray:
		return sanitizeArray(value, path, dropped, secrets)
	case KindString:
		scrubbed, changed := redactSecretValuesCollect(value.S, secrets)
		if changed {
			*dropped = append(*dropped, path)
		}
		return StringValue(scrubbed)
	default:
		return value
	}
}

func sanitizeObject(value JSONValue, path string, dropped, secrets *[]string) JSONValue {
	cleaned := JSONValue{Kind: KindObject}
	for _, f := range value.O {
		child := f.Key
		if path != "" {
			child = path + "." + f.Key
		}
		if isSensitiveMCPKey(f.Key) {
			*dropped = append(*dropped, child)
			collectSecretsFromJSON(f.Val, secrets)
			continue
		}
		cleaned.O = append(cleaned.O, JSONField{Key: f.Key, Val: sanitizeValueWithSecrets(f.Val, child, dropped, secrets)})
	}
	return cleaned
}

func sanitizeArray(value JSONValue, path string, dropped, secrets *[]string) JSONValue {
	cleaned := JSONValue{Kind: KindArray}
	redactNext := false
	for i, item := range value.A {
		child := fmt.Sprintf("%s[%d]", path, i)
		isFlag := item.Kind == KindString && secretFlagNameRe.MatchString(item.S)
		if redactNext && item.Kind == KindString && !isFlag {
			// Previous element was a bare secret flag (e.g. "--token");
			// this element is its space-separated value -- scrub whole.
			cleaned.A = append(cleaned.A, StringValue(redacted))
			*dropped = append(*dropped, child)
			recordSecret(secrets, item.S)
			redactNext = false
			continue
		}
		cleaned.A = append(cleaned.A, sanitizeValueWithSecrets(item, child, dropped, secrets))
		redactNext = isFlag
	}
	return cleaned
}

// SanitizeServers strips credential keys and redacts secret values across
// every server object in servers (an mcpServers-shaped JSONValue object),
// mirroring _sanitize_mcp_servers (plugin_manifest.py:258-278). Server
// names (the top-level keys) are never credential-tested themselves --
// only recursed into.
func SanitizeServers(servers JSONValue) (cleaned JSONValue, dropped []string) {
	cleaned, dropped, _ = sanitizeServersWithSecrets(servers)
	return cleaned, dropped
}

func sanitizeServersWithSecrets(servers JSONValue) (cleaned JSONValue, dropped, secrets []string) {
	cleaned = JSONValue{Kind: KindObject}
	for _, f := range servers.O {
		cleaned.O = append(cleaned.O, JSONField{Key: f.Key, Val: sanitizeValueWithSecrets(f.Val, f.Key, &dropped, &secrets)})
	}
	return cleaned, dropped, secrets
}

func ReadMCPServers(rootDir string) (JSONValue, error) {
	empty := JSONValue{Kind: KindObject}
	data, err := readRegularFile(filepath.Join(rootDir, ".mcp.json"))
	if err != nil {
		return empty, err
	}
	root, err := DecodeJSONValue(data)
	if err != nil || root.Kind != KindObject {
		return empty, nil
	}
	servers, ok := root.Get("mcpServers")
	if !ok || servers.Kind != KindObject {
		return empty, nil
	}
	return servers, nil
}
