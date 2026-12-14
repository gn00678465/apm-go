package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/pelletier/go-toml/v2"
)

var actionsEnvValues = map[string]string{
	"QUOTED":  "${{ contains('}}', '${env:AXDEMO}') }}-${env:AXDEMO}",
	"MULTI":   "${{ format(\n  '{0}', '${env:AXDEMO}') }}-${AXDEMO}",
	"ESCAPED": "${{ 'it''s }} ${env:AXDEMO}' }}-${env:AXDEMO}",
}

var actionsExpressions = map[string]string{
	"QUOTED":  "${{ contains('}}', '${env:AXDEMO}') }}",
	"MULTI":   "${{ format(\n  '{0}', '${env:AXDEMO}') }}",
	"ESCAPED": "${{ 'it''s }} ${env:AXDEMO}' }}",
}

func actionsPrims() []Primitive {
	env := map[string]string{}
	headers := map[string]string{}
	for k, v := range actionsEnvValues {
		env[k] = v
		headers["X-"+k] = v
	}
	return []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "local1", Registry: false, Transport: "stdio", Command: "cmd", Env: env}),
		mcpPrim("local", &manifest.MCPDependency{Name: "remote1", Registry: false, Transport: "http", URL: "https://example.com/mcp", Headers: headers}),
	}
}

func readJSONMap(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func stringsAt(t *testing.T, doc map[string]any, path ...string) map[string]string {
	t.Helper()
	var cur any = doc
	for _, p := range path {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("%v: %q is not an object in %v", path, p, cur)
		}
		cur = m[p]
	}
	m, ok := cur.(map[string]any)
	if !ok {
		t.Fatalf("%v: not an object: %v", path, cur)
	}
	out := map[string]string{}
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			t.Fatalf("%v.%s: not a string: %v", path, k, v)
		}
		out[k] = s
	}
	return out
}

func checkActionsValues(t *testing.T, where string, got map[string]string, keyPrefix, outside string) {
	t.Helper()
	for k, expr := range actionsExpressions {
		want := expr + "-" + outside
		if g := got[keyPrefix+k]; g != want {
			t.Errorf("%s %s = %q, want %q: the ${{ ... }} expression as declared, ${AXDEMO} after it as %q", where, keyPrefix+k, g, want, outside)
		}
	}
}

func TestWriteMCP_ActionsExpressionKeptVerbatimInEveryTarget(t *testing.T) {
	t.Setenv("AXDEMO", "SECRET123")
	writers := map[string]interface {
		WriteMCP([]Primitive, string) ([]string, []string, []string, error)
	}{
		"claude":      &claudeAdapter{},
		"codex":       &codexAdapter{},
		"copilot":     &copilotAdapter{},
		"antigravity": &antigravityAdapter{},
		"opencode":    &opencodeAdapter{},
	}
	dirs := map[string]string{}
	for name, w := range writers {
		dir := t.TempDir()
		if _, _, diags, err := w.WriteMCP(actionsPrims(), dir); err != nil {
			t.Fatalf("%s WriteMCP: %v (diags=%v)", name, err, diags)
		}
		dirs[name] = dir
	}

	claude := readJSONMap(t, filepath.Join(dirs["claude"], ".mcp.json"))
	checkActionsValues(t, ".mcp.json env", stringsAt(t, claude, "mcpServers", "local1", "env"), "", "${AXDEMO}")
	for k, v := range stringsAt(t, claude, "mcpServers", "remote1", "headers") {
		if v != actionsEnvValues[k[len("X-"):]] {
			t.Errorf(".mcp.json headers %s = %q, want it as declared %q", k, v, actionsEnvValues[k[len("X-"):]])
		}
	}

	codexData, err := os.ReadFile(filepath.Join(dirs["codex"], ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var codex map[string]any
	if err := toml.Unmarshal(codexData, &codex); err != nil {
		t.Fatal(err)
	}
	checkActionsValues(t, ".codex/config.toml env", stringsAt(t, codex, "mcp_servers", "local1", "env"), "", "SECRET123")
	for k, v := range stringsAt(t, codex, "mcp_servers", "remote1", "http_headers") {
		if v != actionsEnvValues[k[len("X-"):]] {
			t.Errorf(".codex/config.toml http_headers %s = %q, want it as declared %q", k, v, actionsEnvValues[k[len("X-"):]])
		}
	}

	copilot := readJSONMap(t, filepath.Join(dirs["copilot"], ".github", "mcp-config.json"))
	for k, v := range stringsAt(t, copilot, "mcpServers", "local1", "env") {
		if v != actionsEnvValues[k] {
			t.Errorf(".github/mcp-config.json env %s = %q, want it as declared %q", k, v, actionsEnvValues[k])
		}
	}

	agy := readJSONMap(t, filepath.Join(dirs["antigravity"], ".agents", "mcp_config.json"))
	checkActionsValues(t, ".agents/mcp_config.json env", stringsAt(t, agy, "mcpServers", "local1", "env"), "", "SECRET123")
	checkActionsValues(t, ".agents/mcp_config.json headers", stringsAt(t, agy, "mcpServers", "remote1", "headers"), "X-", "SECRET123")

	oc := readJSONMap(t, filepath.Join(dirs["opencode"], "opencode.json"))
	checkActionsValues(t, "opencode.json environment", stringsAt(t, oc, "mcp", "local1", "environment"), "", "SECRET123")
	checkActionsValues(t, "opencode.json headers", stringsAt(t, oc, "mcp", "remote1", "headers"), "X-", "{env:AXDEMO}")
}
