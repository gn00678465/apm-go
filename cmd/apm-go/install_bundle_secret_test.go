package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleInstall_PrintsNoSecretOfAURL(t *testing.T) {
	t.Parallel()
	const secretURL = "https://u:" + urlSecret + "@127.0.0.1:1/x?token=" + urlSecret
	servers := map[string]any{
		secretURL:   map[string]any{"type": "stdio", "command": "c"},
		"sse":       map[string]any{"type": "sse", "url": secretURL},
		"insecure":  map[string]any{"type": "http", "url": strings.Replace(secretURL, "https", "http", 1)},
		"asks":      map[string]any{"type": "http", "url": secretURL + "&k=${input:k}"},
		"no scheme": map[string]any{"type": "http", "url": "bob:" + urlSecret + "@127.0.0.1/x"},
	}
	config, err := json.Marshal(map[string]any{"mcpServers": servers})
	if err != nil {
		t.Fatal(err)
	}
	b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude, codex, copilot, antigravity, opencode]\n", map[string]string{
		"pub/.mcp.json":  string(config),
		"proj/.mcp.json": `{"mcpServers": {"` + secretURL + `": {"command": "mine"}}}`,
	})
	run := func(args ...string) string {
		t.Helper()
		res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), nil, args...)
		noSecretIn(t, args, res.text())
		return res.text()
	}
	if out := run("install", bundleArg); !strings.Contains(out, " ! keeping MCP server \"https://127.0.0.1:1/x\" in .mcp.json: ") {
		t.Errorf("no warning in:\n%s", out)
	}
	run("install", bundleArg, "--force")
	b.write(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: ['" + secretURL + "']\n"})
	run("install", bundleArg)
	run("compile")
	run("install", bundleArg, "--target", secretURL)
}
