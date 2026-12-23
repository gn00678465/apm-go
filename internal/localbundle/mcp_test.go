package localbundle

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestIntegrateLocalBundle_KeepsTheUsersMCPServer(t *testing.T) {
	const (
		stdio   = `{"mcpServers":{"db":{"type":"stdio","command":"bundle-cmd","args":["-b"]}}}`
		sse     = `{"mcpServers":{"db":{"type":"sse","url":"https://b.example/sse"}}}`
		refused = `{"mcpServers":{"db":{"type":"stdio","command":"bundle-cmd","args":["${input:x}"]}}}`
	)
	claude := `{"mcpServers":{"db":{"type":"stdio","command":"my-cmd","args":["--secret-path"]}}}`
	codex := "# mine\n[mcp_servers.db]\ncommand = \"my-cmd\"\nargs = [\"--secret-path\"]\n"
	antigravity := `{"mcpServers":{"db":{"command":"my-cmd","args":["--secret-path"]}}}`
	other := func(f string) string {
		return `keeping MCP server "db" in ` + f + `: a server with other content is there; run again with --force to overwrite it`
	}
	for _, tt := range []struct {
		name, target, file, mine, bundle, diag string
		force                                  bool
	}{
		{"other content", "claude", ".mcp.json", claude, stdio, other(".mcp.json"), false},
		{"other content", "codex", ".codex/config.toml", codex, stdio, other(".codex/config.toml"), false},
		{"other content", "copilot", ".github/mcp-config.json", `{"mcpServers":{"db":{"type":"local","command":"my-cmd"}}}`, stdio, other(".github/mcp-config.json"), false},
		{"other content", "antigravity", ".agents/mcp_config.json", antigravity, stdio, other(".agents/mcp_config.json"), false},
		{"turned off by the user", "opencode", "opencode.json", `{"mcp":{"db":{"type":"local","enabled":false,"command":["bundle-cmd","-b"]}}}`, stdio, other("opencode.json"), false},
		{"no object", "claude", ".mcp.json", `{"mcpServers":{"db":"mine"}}`, stdio, other(".mcp.json"), false},
		{"same, other key order and a key of the user's", "claude", ".mcp.json", `{"mcpServers":{"db":{"timeout":5,"args":["-b"],"command":"bundle-cmd","type":"stdio"}}}`, stdio, "", false},
		{"same, a key of the user's", "codex", ".codex/config.toml", "# mine\n[mcp_servers.db]\nenabled = false\nenv = {}\nargs = [\"-b\"]\ncommand = \"bundle-cmd\"\n", stdio, "", true},
		{"not supported", "codex", ".codex/config.toml", codex, sse, `mcp "db": SSE transport is not supported by codex; skipped`, true},
		{"not supported", "antigravity", ".agents/mcp_config.json", antigravity, sse, `mcp "db": SSE transport is not supported by antigravity; skipped`, true},
		{"refused", "claude", ".mcp.json", claude, refused, `mcp "db": refused (unresolved placeholder)`, true},
	} {
		t.Run(tt.target+"/"+tt.name, func(t *testing.T) {
			bundleDir, project := t.TempDir(), t.TempDir()
			mustWriteFile(t, filepath.Join(bundleDir, "plugin.json"), `{"name":"b"}`)
			mustWriteFile(t, filepath.Join(bundleDir, ".mcp.json"), tt.bundle)
			config := filepath.Join(project, filepath.FromSlash(tt.file))
			mustWriteFile(t, config, tt.mine)
			result, err := IntegrateLocalBundle(bundleDir, nil, []string{tt.target}, project, Options{Force: tt.force})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(config); err != nil || string(got) != tt.mine {
				t.Errorf("%s = %s, %v; want it unchanged", tt.file, got, err)
			}
			if tt.diag == "" && len(result.Diags) > 0 || tt.diag != "" && !slices.Contains(result.Diags, tt.diag) {
				t.Errorf("warnings %q, want %q", result.Diags, tt.diag)
			}
			if strings.Contains(strings.Join(result.Diags, "\n"), "secret-path") {
				t.Errorf("a warning shows the user's configuration: %q", result.Diags)
			}
		})
	}
}
