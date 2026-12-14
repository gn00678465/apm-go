package deploy

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	toml "github.com/pelletier/go-toml/v2"
	"go.yaml.in/yaml/v4"
)

const codexPropertySeed = 20261215

var codexRemoteKeys = map[string]bool{"url": true, "bearer_token_env_var": true, "http_headers": true, "env_http_headers": true}

var codexUserKeyNames = []string{"startup_timeout_sec", "tool_timeout_sec", "cwd", "enabled_tools", "disabled_tools", "required"}

var codexBareKey = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

type codexServerSpec struct {
	name      string
	remote    bool
	transport string
	command   string
	args      *[]string
	env       map[string]string
	order     []string
	url       string
	headers   map[string]string
	enabled   *yaml.Node
}

type codexUserEdit struct {
	enabled any
	own     map[string]any
	legacy  []string
}

func codexTOMLString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"':
			b.WriteString(`\"`)
		case r == '\\':
			b.WriteString(`\\`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

func codexTOMLKey(k string) string {
	if codexBareKey.MatchString(k) {
		return k
	}
	return codexTOMLString(k)
}

func codexTOMLValue(v any) string {
	switch x := v.(type) {
	case string:
		return codexTOMLString(x)
	case int64:
		return fmt.Sprint(x)
	case bool:
		return fmt.Sprint(x)
	case []any:
		parts := make([]string, len(x))
		for i, e := range x {
			parts[i] = codexTOMLValue(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case map[string]any:
		var parts []string
		for _, k := range sortedAnyKeys(x) {
			parts = append(parts, codexTOMLKey(k)+" = "+codexTOMLValue(x[k]))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	panic(fmt.Sprintf("no TOML for %T", v))
}

func sortedAnyKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func codexHeader(name string) string {
	return "[mcp_servers." + codexTOMLKey(name) + "]"
}

type codexGen struct{ rng *rand.Rand }

func (g codexGen) pick(xs ...string) string { return xs[g.rng.Intn(len(xs))] }

func (g codexGen) text() string {
	pool := []string{"a", "Z", "9", " ", "-", "/", ".", `"`, `\`, "é", "中", "\t", "x_y"}
	n := 1 + g.rng.Intn(6)
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteString(pool[g.rng.Intn(len(pool))])
	}
	return b.String()
}

func (g codexGen) enabledNode() *yaml.Node {
	switch g.rng.Intn(5) {
	case 0:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "true"}
	case 1:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: "false"}
	case 2:
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "no"}
	}
	return nil
}

func (g codexGen) server(name string) codexServerSpec {
	s := codexServerSpec{name: name, enabled: g.enabledNode()}
	if g.rng.Intn(2) == 0 {
		s.remote = true
		s.transport = g.pick("http", "streamable-http")
		s.url = "https://h" + fmt.Sprint(g.rng.Intn(100)) + ".example/" + g.pick("mcp", "v1/mcp", "a-b_c")
		if g.rng.Intn(2) == 0 {
			s.headers = map[string]string{}
			for _, k := range []string{"Authorization", "X-Api", "X-Team"} {
				if g.rng.Intn(2) == 0 {
					s.headers[k] = g.pick("Bearer tok", "static", "v 1")
				}
			}
		}
		return s
	}
	s.command = g.text()
	if g.rng.Intn(3) > 0 {
		args := []string{}
		for i := g.rng.Intn(4); i > 0; i-- {
			args = append(args, g.text())
		}
		s.args = &args
	}
	if g.rng.Intn(2) == 0 {
		s.env = map[string]string{}
		for _, k := range []string{"API_KEY", "HOME_DIR", "LOG", "X1", "PATHX"} {
			if g.rng.Intn(2) == 0 {
				s.env[k] = g.text()
				s.order = append(s.order, k)
			}
		}
		g.rng.Shuffle(len(s.order), func(i, j int) { s.order[i], s.order[j] = s.order[j], s.order[i] })
	}
	return s
}

func (s codexServerSpec) primitive() Primitive {
	d := &manifest.MCPDependency{Name: s.name, Registry: false, Enabled: s.enabled}
	if s.remote {
		d.Transport = s.transport
		d.URL = s.url
		d.Headers = s.headers
		return mcpPrim("local", d)
	}
	d.Transport = "stdio"
	d.Command = s.command
	d.Args = s.args
	d.Env = s.env
	d.EnvOrder = s.order
	return mcpPrim("local", d)
}

func (g codexGen) edit(first codexServerSpec) codexUserEdit {
	e := codexUserEdit{own: map[string]any{}}
	switch g.rng.Intn(3) {
	case 0:
		e.enabled = true
	case 1:
		e.enabled = false
	}
	for _, k := range codexUserKeyNames {
		if g.rng.Intn(3) != 0 {
			continue
		}
		switch g.rng.Intn(4) {
		case 0:
			e.own[k] = int64(g.rng.Intn(500))
		case 1:
			e.own[k] = g.text()
		case 2:
			e.own[k] = g.rng.Intn(2) == 0
		default:
			e.own[k] = []any{g.text(), g.text()}
		}
	}
	candidates := []string{"id", "httpUrl", "type", "serverUrl", "headers"}
	if first.remote {
		candidates = append(candidates, "command", "args", "env")
	} else {
		candidates = append(candidates, "url", "bearer_token_env_var")
	}
	for _, k := range candidates {
		if g.rng.Intn(2) == 0 {
			e.legacy = append(e.legacy, k)
		}
	}
	return e
}

func codexLegacyValue(k string) any {
	switch k {
	case "headers", "env":
		return map[string]any{"OLD": "v"}
	case "args":
		return []any{"old"}
	case "httpUrl", "serverUrl", "url":
		return "https://old.example/mcp"
	case "type":
		return "stdio"
	}
	return ""
}

func (e codexUserEdit) lines() string {
	var b strings.Builder
	if e.enabled != nil {
		fmt.Fprintf(&b, "enabled = %v\n", e.enabled)
	}
	for _, k := range sortedAnyKeys(e.own) {
		b.WriteString(k + " = " + codexTOMLValue(e.own[k]) + "\n")
	}
	for _, k := range e.legacy {
		b.WriteString(k + " = " + codexTOMLValue(codexLegacyValue(k)) + "\n")
	}
	return b.String()
}

func (g codexGen) unmanaged(name string) (string, map[string]any) {
	entry := map[string]any{"command": g.text(), "startup_timeout_sec": int64(g.rng.Intn(90))}
	if g.rng.Intn(2) == 0 {
		entry["enabled"] = g.rng.Intn(2) == 0
	}
	if g.rng.Intn(2) == 0 {
		entry["args"] = []any{g.text()}
	}
	text := codexHeader(name) + "\n"
	for _, k := range sortedAnyKeys(entry) {
		text += k + " = " + codexTOMLValue(entry[k]) + "\n"
	}
	if g.rng.Intn(2) == 0 {
		env := map[string]any{"K": g.text()}
		entry["env"] = env
		text += "\n[mcp_servers." + codexTOMLKey(name) + ".env]\nK = " + codexTOMLValue(env["K"]) + "\n"
	}
	return text, entry
}

func codexServerOrder(text string) []string {
	var names []string
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "[mcp_servers.") || !strings.HasSuffix(line, "]") {
			continue
		}
		rest := strings.TrimSuffix(strings.TrimPrefix(line, "[mcp_servers."), "]")
		var name string
		if strings.HasPrefix(rest, `"`) {
			name = rest[1 : 1+strings.Index(rest[1:], `"`)]
		} else {
			name, _, _ = strings.Cut(rest, ".")
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

func codexEnvOrder(text, name string) []string {
	head := "[mcp_servers." + codexTOMLKey(name) + ".env]"
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != head {
			continue
		}
		var keys []string
		for _, l := range lines[i+1:] {
			if l == "" || strings.HasPrefix(l, "[") {
				break
			}
			k, _, _ := strings.Cut(l, " = ")
			keys = append(keys, k)
		}
		return keys
	}
	return nil
}

func codexParse(t *testing.T, path string) (string, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("seed %d: %s is not TOML: %v\n%s", codexPropertySeed, path, err, data)
	}
	return string(data), doc
}

func codexServers(doc map[string]any) map[string]any {
	servers, _ := doc["mcp_servers"].(map[string]any)
	return servers
}

func codexStringsAny(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func codexExpectedStdio(s codexServerSpec) map[string]any {
	args := []any{}
	if s.args != nil {
		args = codexStringsAny(*s.args)
	}
	env := map[string]any{}
	for k, v := range s.env {
		env[k] = v
	}
	return map[string]any{"command": s.command, "args": args, "env": env}
}

func TestWriteMCP_Codex_PropertyRedeployKeepsUserKeysAndRewritesManaged(t *testing.T) {
	g := codexGen{rand.New(rand.NewSource(codexPropertySeed))}
	base := t.TempDir()
	names := []string{"srv", "a_b", "Up-1", "io.example/demo", "x y", "n.9"}
	for iter := 0; iter < 400; iter++ {
		dir := filepath.Join(base, fmt.Sprint(iter))
		if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
			t.Fatal(err)
		}
		pool := append([]string(nil), names...)
		g.rng.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
		count := 1 + g.rng.Intn(4)
		var first []codexServerSpec
		var prims []Primitive
		for _, n := range pool[:count] {
			s := g.server(n)
			first = append(first, s)
			prims = append(prims, s.primitive())
		}
		path := filepath.Join(dir, ".codex", "config.toml")
		ctx := fmt.Sprintf("seed %d iter %d", codexPropertySeed, iter)
		if _, _, diags, err := (&codexAdapter{}).WriteMCP(prims, dir); err != nil {
			t.Fatalf("%s: first WriteMCP: %v (diags=%v)", ctx, err, diags)
		}
		text, doc := codexParse(t, path)
		var firstOrder []string
		for _, s := range first {
			firstOrder = append(firstOrder, s.name)
		}
		if got := codexServerOrder(text); !reflect.DeepEqual(got, firstOrder) {
			t.Fatalf("%s: servers of a new config.toml must come in the order they are configured: got %q, want %q\n%s", ctx, got, firstOrder, text)
		}
		for _, s := range first {
			entry, _ := codexServers(doc)[s.name].(map[string]any)
			if !s.remote && !reflect.DeepEqual(entry, codexExpectedStdio(s)) {
				t.Fatalf("%s: stdio server %q must be command, args and an env table, empty when none: got %#v, want %#v\n%s", ctx, s.name, entry, codexExpectedStdio(s), text)
			}
			if _, has := entry["enabled"]; has {
				t.Fatalf("%s: server %q: config.toml must not carry apm.yml's enabled\n%s", ctx, s.name, text)
			}
		}

		edits := map[string]codexUserEdit{}
		lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
		for _, s := range first {
			e := g.edit(s)
			edits[s.name] = e
			head := codexHeader(s.name)
			found := false
			for i, l := range lines {
				if l == head {
					if add := e.lines(); add != "" {
						lines[i] = l + "\n" + strings.TrimSuffix(add, "\n")
					}
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s: no table header %s for server %q; a key that is not bare must be in double quotes\n%s", ctx, head, s.name, text)
			}
		}
		edited := strings.Join(lines, "\n") + "\n"
		unmanaged := map[string]any{}
		var headNames, tailNames []string
		topKey := g.text()
		profile := g.text()
		prefix := "model = " + codexTOMLString(topKey) + "\n\n"
		suffix := ""
		for _, n := range pool[count:] {
			if g.rng.Intn(3) != 0 {
				continue
			}
			tableText, entry := g.unmanaged(n)
			unmanaged[n] = entry
			if g.rng.Intn(2) == 0 {
				prefix += tableText + "\n"
				headNames = append(headNames, n)
			} else {
				suffix += "\n" + tableText
				tailNames = append(tailNames, n)
			}
		}
		fileOrder := append(append(append([]string(nil), headNames...), firstOrder...), tailNames...)
		suffix += "\n[profiles.dev]\nnote = " + codexTOMLString(profile) + "\n"
		edited = prefix + edited + suffix
		if err := os.WriteFile(path, []byte(edited), 0o600); err != nil {
			t.Fatal(err)
		}
		var check map[string]any
		if err := toml.Unmarshal([]byte(edited), &check); err != nil {
			t.Fatalf("%s: test built an invalid TOML file: %v\n%s", ctx, err, edited)
		}
		if before := codexServerOrder(edited); !reflect.DeepEqual(before, fileOrder) {
			t.Fatalf("%s: test built the servers in order %q, want %q\n%s", ctx, before, fileOrder, edited)
		}

		var second []codexServerSpec
		var prims2 []Primitive
		for _, s := range first {
			next := s
			if g.rng.Intn(3) == 0 {
				next = g.server(s.name)
			}
			second = append(second, next)
		}
		g.rng.Shuffle(len(second), func(i, j int) { second[i], second[j] = second[j], second[i] })
		for _, s := range second {
			prims2 = append(prims2, s.primitive())
		}
		if _, _, diags, err := (&codexAdapter{}).WriteMCP(prims2, dir); err != nil {
			t.Fatalf("%s: redeploy WriteMCP: %v (diags=%v)\n%s", ctx, err, diags, edited)
		}
		text2, doc2 := codexParse(t, path)
		show := fmt.Sprintf("before:\n%s\nafter:\n%s", edited, text2)

		if got := codexServerOrder(text2); !reflect.DeepEqual(got, fileOrder) {
			t.Errorf("%s: a redeploy must keep the order the file has its servers in: got %q, want %q\n%s", ctx, got, fileOrder, show)
		}
		if got := doc2["model"]; got != topKey {
			t.Errorf("%s: a top-level key of the user must stay: model = %#v, want %q\n%s", ctx, got, topKey, show)
		}
		if prof, _ := doc2["profiles"].(map[string]any); prof == nil || !reflect.DeepEqual(prof["dev"], map[string]any{"note": profile}) {
			t.Errorf("%s: another table of the user must stay: profiles = %#v\n%s", ctx, doc2["profiles"], show)
		}
		servers := codexServers(doc2)
		for n, want := range unmanaged {
			if got := servers[n]; !reflect.DeepEqual(got, want) {
				t.Errorf("%s: server %q, not in this deploy, must not be touched: got %#v, want %#v\n%s", ctx, n, got, want, show)
			}
		}
		for _, s := range second {
			e := edits[s.name]
			entry, _ := servers[s.name].(map[string]any)
			if entry == nil {
				t.Errorf("%s: server %q is missing after the redeploy\n%s", ctx, s.name, show)
				continue
			}
			if got, has := entry["enabled"]; e.enabled == nil && has {
				t.Errorf("%s: server %q: enabled = %#v appears, but the user set none and config.toml does not carry apm.yml's enabled\n%s", ctx, s.name, got, show)
			} else if e.enabled != nil && got != e.enabled {
				t.Errorf("%s: server %q: the user's enabled = %v must stay, got %#v\n%s", ctx, s.name, e.enabled, got, show)
			}
			for k, want := range e.own {
				if got := entry[k]; !reflect.DeepEqual(got, want) {
					t.Errorf("%s: server %q: the user's own key %s = %#v must stay, got %#v\n%s", ctx, s.name, k, want, got, show)
				}
			}
			managed := map[string]any{}
			for k, v := range entry {
				if _, own := e.own[k]; own || k == "enabled" {
					continue
				}
				managed[k] = v
			}
			if s.remote {
				if managed["url"] != s.url {
					t.Errorf("%s: remote server %q: url = %#v, want the declared %q\n%s", ctx, s.name, managed["url"], s.url, show)
				}
				for k := range managed {
					if !codexRemoteKeys[k] {
						t.Errorf("%s: remote server %q: key %s is neither the user's nor one a remote entry has (url, bearer_token_env_var, http_headers, env_http_headers); an old id, httpUrl or another writer's key must be dropped\n%s", ctx, s.name, k, show)
					}
				}
				continue
			}
			if want := codexExpectedStdio(s); !reflect.DeepEqual(managed, want) {
				t.Errorf("%s: stdio server %q: apm-go's keys must be exactly command, args and env as declared now, an old id, httpUrl or another writer's key dropped: got %#v, want %#v\n%s", ctx, s.name, managed, want, show)
			}
			if got := codexEnvOrder(text2, s.name); len(s.order) > 0 && !reflect.DeepEqual(got, s.order) {
				t.Errorf("%s: stdio server %q: env keys must come in the order declared: got %q, want %q\n%s", ctx, s.name, got, s.order, show)
			}
		}
		if t.Failed() {
			return
		}
	}
}
