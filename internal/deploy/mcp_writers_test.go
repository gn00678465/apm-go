package deploy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
	"github.com/pelletier/go-toml/v2"
)

func mcpPrim(source string, s *manifest.MCPDependency) Primitive {
	return Primitive{Name: s.Name, Type: TypeMCP, Source: source, MCP: s}
}

// TestResolveMCPServer_RefusesPostResolutionEmbeddedCredentials is a
// regression test (eleventh codex review round): manifest.ValidateMCP's
// embedded-credential guard only ever sees the AUTHORED value (e.g.
// "${MCP_URL}", which has no literal "@"). If the actual environment has
// MCP_URL=https://user:pass@host/mcp, bake-mode resolution substitutes that
// credential in at deploy time, and nothing re-checked the RESOLVED value
// before writing it to a target's config file. resolveMCPServer must refuse
// (not silently deploy) a server whose resolved url contains credentials.
func TestResolveMCPServer_RefusesPostResolutionEmbeddedCredentials(t *testing.T) {
	t.Setenv("MCP_URL", "https://user:pass@evil.example.com/mcp")
	s := &manifest.MCPDependency{Name: "leaky", Registry: false, Transport: "http", URL: "${MCP_URL}"}

	r := resolveMCPServer(s, manifest.ResolveBake, manifest.PosEnvDict, manifest.ResolveBake)
	if !r.Refused {
		t.Fatalf("expected the server to be refused after resolving to a credentialed url, got URL=%q Refused=%v", r.URL, r.Refused)
	}
	found := false
	for _, d := range r.Diags {
		if strings.Contains(d, "embedded credentials") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected a diagnostic naming embedded credentials, got %v", r.Diags)
	}
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestWriteMCP_Antigravity_MatchesOracleDescriptor(t *testing.T) {
	exp := loadOracle(t, "antigravity")
	if exp.MCP == nil {
		t.Skip("oracle has no mcp descriptor for antigravity")
	}

	dir := t.TempDir()
	t.Setenv("MCP_TEST_TOKEN", "secret123")
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "stdio-server", Registry: false, Transport: "stdio",
			Command: "my-server", Args: &[]string{"--flag"},
			Env: map[string]string{"TOKEN": "${MCP_TEST_TOKEN}"},
		}),
		mcpPrim("local", &manifest.MCPDependency{
			Name: "http-server", Registry: false, Transport: "http",
			URL: "https://api.example.com/mcp",
		}),
	}

	files, _, diags, err := (&antigravityAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	if len(files) != 1 || files[0] != exp.MCP.File {
		t.Fatalf("files = %v, want [%s]", files, exp.MCP.File)
	}

	root := readJSON(t, filepath.Join(dir, filepath.FromSlash(exp.MCP.File)))
	servers, ok := root[exp.MCP.Key].(map[string]any)
	if !ok {
		t.Fatalf("root[%q] missing or not a map: %v", exp.MCP.Key, root)
	}

	stdio, ok := servers["stdio-server"].(map[string]any)
	if !ok {
		t.Fatalf("stdio-server entry missing: %v", servers)
	}
	if stdio["command"] != "my-server" {
		t.Errorf("command = %v", stdio["command"])
	}
	if env, ok := stdio["env"].(map[string]any); !ok || env["TOKEN"] != "secret123" {
		t.Errorf("env.TOKEN not resolved: %v", stdio["env"])
	}

	http, ok := servers["http-server"].(map[string]any)
	if !ok {
		t.Fatalf("http-server entry missing: %v", servers)
	}
	if http[exp.MCP.HTTPField] != "https://api.example.com/mcp" {
		t.Errorf("%s = %v, want the resolved URL (oracle field name)", exp.MCP.HTTPField, http[exp.MCP.HTTPField])
	}
}

func TestWriteMCP_Antigravity_SSESkippedRemoteUsesServerUrl(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "sse-server", Registry: false, Transport: "sse", URL: "https://api.example.com/sse"}),
		mcpPrim("local", &manifest.MCPDependency{Name: "http-server", Registry: false, Transport: "http", URL: "https://api.example.com/mcp"}),
	}
	_, written, diags, err := (&antigravityAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	want := `mcp "sse-server": SSE transport is not supported by antigravity; skipped`
	found := false
	for _, d := range diags {
		if d == want {
			found = true
		}
	}
	if !found {
		t.Errorf("diags = %q, want %q: agy does not support the legacy HTTP+SSE transport", diags, want)
	}
	if len(written) != 1 || written[0] != "http-server" {
		t.Errorf("written = %v, want only http-server", written)
	}
	root := readJSON(t, filepath.Join(dir, ".agents", "mcp_config.json"))
	servers := root["mcpServers"].(map[string]any)
	if _, ok := servers["sse-server"]; ok {
		t.Errorf("sse-server must not be written, agy cannot connect to a legacy SSE endpoint: %v", servers)
	}
	entry := servers["http-server"].(map[string]any)
	if entry["serverUrl"] != "https://api.example.com/mcp" {
		t.Errorf("http entry = %v, want serverUrl: apm-go writes serverUrl for every remote antigravity server, which agy accepts", entry)
	}
	if _, hasURL := entry["url"]; hasURL {
		t.Errorf("http entry must not set url next to serverUrl: %v", entry)
	}
}

func TestWriteMCP_Claude_StdioAndHTTP(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "s1", Registry: false, Transport: "stdio", Command: "cmd"}),
		mcpPrim("local", &manifest.MCPDependency{Name: "s2", Registry: false, Transport: "http", URL: "https://x/mcp"}),
	}
	files, _, diags, err := (&claudeAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	if len(files) != 1 || files[0] != ".mcp.json" {
		t.Fatalf("files = %v", files)
	}
	root := readJSON(t, filepath.Join(dir, ".mcp.json"))
	servers := root["mcpServers"].(map[string]any)
	s1 := servers["s1"].(map[string]any)
	if s1["type"] != "stdio" || s1["command"] != "cmd" {
		t.Errorf("s1 = %v", s1)
	}
	s2 := servers["s2"].(map[string]any)
	if s2["type"] != "http" || s2["url"] != "https://x/mcp" {
		t.Errorf("s2 = %v", s2)
	}
}

func TestWriteMCP_Claude_EnvKeepsPlaceholders(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CLAUDE_ENV_TOKEN", "tok-123")
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{
				"LOG_LEVEL": "debug",
				"API_KEY":   "${CLAUDE_ENV_TOKEN}",
				"MISSING":   "${CLAUDE_ENV_UNSET}",
				"WITH_DEF":  "${CLAUDE_ENV_UNSET:-fallback}",
				"MIXED":     "Bearer ${env:CLAUDE_ENV_TOKEN}",
			},
			EnvOrder: []string{"LOG_LEVEL", "API_KEY", "MISSING", "WITH_DEF", "MIXED"},
		}),
	}
	if _, _, diags, err := (&claudeAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"mcpServers\": {\n    \"s1\": {\n      \"type\": \"stdio\",\n      \"command\": \"cmd\",\n      \"env\": {\n" +
		"        \"LOG_LEVEL\": \"debug\",\n" +
		"        \"API_KEY\": \"${CLAUDE_ENV_TOKEN}\",\n" +
		"        \"MISSING\": \"${CLAUDE_ENV_UNSET}\",\n" +
		"        \"WITH_DEF\": \"${CLAUDE_ENV_UNSET:-fallback}\",\n" +
		"        \"MIXED\": \"Bearer ${CLAUDE_ENV_TOKEN}\"\n" +
		"      },\n      \"args\": []\n    }\n  }\n}\n"
	if got := string(data); got != want {
		t.Errorf(".mcp.json:\n%s\nwant every env value as declared with ${env:VAR} as ${VAR}, the form Claude Code expands when it starts the server:\n%s", got, want)
	}
}

func TestWriteMCP_Claude_EnvKeepsActionsExpression(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REVIEW02", "demo-value")
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"MIX": "${{ '${env:REVIEW02}' }}-${env:REVIEW02}"},
		}),
	}
	if _, _, diags, err := (&claudeAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"mcpServers\": {\n    \"s1\": {\n      \"type\": \"stdio\",\n      \"command\": \"cmd\",\n      \"env\": {\n" +
		"        \"MIX\": \"${{ '${env:REVIEW02}' }}-${REVIEW02}\"\n" +
		"      },\n      \"args\": []\n    }\n  }\n}\n"
	if got := string(data); got != want {
		t.Errorf(".mcp.json:\n%s\nwant ${env:VAR} rewritten outside the ${{ ... }} expression only:\n%s", got, want)
	}
}

// ── codex: TOML, SSE unsupported ──

func TestWriteMCP_Codex_TOMLShapeAndSSESkipped(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "stdio1", Registry: false, Transport: "stdio", Command: "cmd", Args: &[]string{"-y"}}),
		mcpPrim("local", &manifest.MCPDependency{Name: "http1", Registry: false, Transport: "http", URL: "https://x/mcp", Headers: map[string]string{"Authorization": "Bearer tok"}}),
		mcpPrim("local", &manifest.MCPDependency{Name: "sse1", Registry: false, Transport: "sse", URL: "https://x/sse"}),
	}
	files, _, diags, err := (&codexAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	if len(files) != 1 || files[0] != ".codex/config.toml" {
		t.Fatalf("files = %v", files)
	}
	foundSkip := false
	for _, d := range diags {
		if strings.Contains(d, "sse1") && strings.Contains(d, "SSE") {
			foundSkip = true
		}
	}
	if !foundSkip {
		t.Errorf("expected SSE-skip diagnostic for sse1, got: %v", diags)
	}

	data, err := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := toml.Unmarshal(data, &root); err != nil {
		t.Fatalf("invalid TOML written: %v\n%s", err, data)
	}
	servers := root["mcp_servers"].(map[string]any)
	if _, ok := servers["sse1"]; ok {
		t.Errorf("sse1 should not be written: %v", servers)
	}
	http1 := servers["http1"].(map[string]any)
	if http1["url"] != "https://x/mcp" {
		t.Errorf("http1 = %v", http1)
	}
	for _, name := range []string{"http1", "stdio1"} {
		if _, ok := servers[name].(map[string]any)["id"]; ok {
			t.Errorf("%s must have no id key: %v", name, servers[name])
		}
	}
	headers, ok := http1["http_headers"].(map[string]any)
	if !ok || headers["Authorization"] != "Bearer tok" {
		t.Errorf("http1.http_headers = %v", http1["http_headers"])
	}
}

func TestWriteMCP_Codex_RedeployDropsOldID(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0755); err != nil {
		t.Fatal(err)
	}
	preexisting := `model = "o3"

[mcp_servers.http1]
url = "https://x/mcp"
id = "http1"
startup_timeout_sec = 30

[mcp_servers.stdio1]
command = "cmd"
id = ""

[mcp_servers.user-own]
command = "mine"
id = "user"
`
	path := filepath.Join(dir, ".codex", "config.toml")
	if err := os.WriteFile(path, []byte(preexisting), 0600); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "http1", Registry: false, Transport: "http", URL: "https://x/mcp"}),
		mcpPrim("local", &manifest.MCPDependency{Name: "stdio1", Registry: false, Transport: "stdio", Command: "cmd"}),
	}
	if _, _, diags, err := (&codexAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := toml.Unmarshal(data, &root); err != nil {
		t.Fatalf("invalid TOML written: %v\n%s", err, data)
	}
	if root["model"] != "o3" {
		t.Errorf("top-level model lost: %v", root)
	}
	servers := root["mcp_servers"].(map[string]any)
	http1 := servers["http1"].(map[string]any)
	if _, ok := http1["id"]; ok {
		t.Errorf("http1 still has id: %v", http1)
	}
	if http1["startup_timeout_sec"] != int64(30) {
		t.Errorf("http1.startup_timeout_sec = %#v, want 30", http1["startup_timeout_sec"])
	}
	if _, ok := servers["stdio1"].(map[string]any)["id"]; ok {
		t.Errorf("stdio1 still has id: %v", servers["stdio1"])
	}
	userOwn := servers["user-own"].(map[string]any)
	if len(userOwn) != 2 || userOwn["command"] != "mine" || userOwn["id"] != "user" {
		t.Errorf("user-own = %v, want {command: mine, id: user}", userOwn)
	}
}

func TestWriteMCP_Codex_RedeployKeepsUserEnabled(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0755); err != nil {
		t.Fatal(err)
	}
	preexisting := `[mcp_servers.stdio1]
command = "cmd"
args = []
enabled = false
startup_timeout_sec = 30
id = ""

[mcp_servers.stdio1.env]
`
	path := filepath.Join(dir, ".codex", "config.toml")
	if err := os.WriteFile(path, []byte(preexisting), 0600); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "stdio1", Registry: false, Transport: "stdio", Command: "cmd"}),
	}
	if _, _, diags, err := (&codexAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}

	want := "[mcp_servers.stdio1]\ncommand = \"cmd\"\nargs = []\nenabled = false\nstartup_timeout_sec = 30\n\n[mcp_servers.stdio1.env]\n"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); got != want {
		t.Errorf("config.toml:\n%s\nwant the user's enabled = false kept, as Codex reads it to disable the server:\n%s", got, want)
	}
}

// ── copilot: translate mode ──

func TestWriteMCP_Copilot_TranslateVerbatimAndLiteralRewrite(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{
				"ALREADY_PLACEHOLDER": "${env:SOME_TOKEN}",
				"AUTHORED_LITERAL":    "sk-literal-secret",
			},
		}),
	}
	files, _, diags, err := (&copilotAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	if len(files) != 1 || files[0] != ".github/mcp-config.json" {
		t.Fatalf("files = %v", files)
	}
	root := readJSON(t, filepath.Join(dir, ".github", "mcp-config.json"))
	servers := root["mcpServers"].(map[string]any)
	s1 := servers["s1"].(map[string]any)
	env := s1["env"].(map[string]any)
	if env["ALREADY_PLACEHOLDER"] != "${env:SOME_TOKEN}" {
		t.Errorf("existing placeholder should pass through verbatim, got %v", env["ALREADY_PLACEHOLDER"])
	}
	if env["AUTHORED_LITERAL"] != "${AUTHORED_LITERAL}" {
		t.Errorf("authored literal should be rewritten to ${AUTHORED_LITERAL}, got %v (secret must not bake into translate-mode config)", env["AUTHORED_LITERAL"])
	}
}

func TestWriteMCP_Copilot_InputRefusedInBakeButPreservedInTranslate(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"KEY": "${input:api-key}"},
		}),
	}
	_, _, _, err := (&copilotAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}
	root := readJSON(t, filepath.Join(dir, ".github", "mcp-config.json"))
	servers := root["mcpServers"].(map[string]any)
	s1, ok := servers["s1"].(map[string]any)
	if !ok {
		t.Fatal("translate mode must still write the server (${input:} preserved for runtime)")
	}
	if s1["env"].(map[string]any)["KEY"] != "${input:api-key}" {
		t.Errorf("KEY = %v, want verbatim ${input:api-key}", s1["env"])
	}
}

func TestWriteMCP_Claude_InputRefusesServerInBakeMode(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"KEY": "${input:api-key}"},
		}),
		mcpPrim("local", &manifest.MCPDependency{Name: "s2", Registry: false, Transport: "stdio", Command: "cmd2"}),
	}
	files, _, diags, err := (&claudeAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
	root := readJSON(t, filepath.Join(dir, ".mcp.json"))
	servers := root["mcpServers"].(map[string]any)
	if _, ok := servers["s1"]; ok {
		t.Errorf("s1 (unresolved input:) must be refused, got: %v", servers)
	}
	if _, ok := servers["s2"]; !ok {
		t.Errorf("s2 should still be written, got: %v", servers)
	}
	found := false
	for _, d := range diags {
		if strings.Contains(d, "s1") && strings.Contains(d, "refused") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected refuse diagnostic for s1, got: %v", diags)
	}
}

// ── opencode: bake mode, "mcp" key (not mcpServers), unified remote shape
// (no transport branch, no SSE skip) ──

var _ MCPTarget = (*opencodeAdapter)(nil)

func TestWriteMCP_Opencode_StdioShape(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPENCODE_TEST_TOKEN", "secret123")
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "stdio-server", Registry: false, Transport: "stdio",
			Command: "my-server", Args: &[]string{"--flag"},
			Env: map[string]string{"TOKEN": "${OPENCODE_TEST_TOKEN}"},
		}),
	}
	files, written, diags, err := (&opencodeAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	if len(files) != 1 || files[0] != "opencode.json" {
		t.Fatalf("files = %v, want [opencode.json]", files)
	}
	if len(written) != 1 || written[0] != "stdio-server" {
		t.Errorf("written = %v", written)
	}

	root := readJSON(t, filepath.Join(dir, "opencode.json"))
	servers, ok := root["mcp"].(map[string]any)
	if !ok {
		t.Fatalf(`root["mcp"] missing or not a map: %v`, root)
	}
	entry, ok := servers["stdio-server"].(map[string]any)
	if !ok {
		t.Fatalf("stdio-server entry missing: %v", servers)
	}
	if entry["type"] != "local" {
		t.Errorf("type = %v, want local", entry["type"])
	}
	if entry["enabled"] != true {
		t.Errorf("enabled = %v, want true", entry["enabled"])
	}
	cmd, ok := entry["command"].([]any)
	if !ok || len(cmd) != 2 || cmd[0] != "my-server" || cmd[1] != "--flag" {
		t.Errorf("command = %v, want a single array [my-server --flag]", entry["command"])
	}
	if _, hasArgs := entry["args"]; hasArgs {
		t.Errorf("entry must not have a separate args field (cmd+args merge into one array): %v", entry)
	}
	env, ok := entry["environment"].(map[string]any)
	if !ok || env["TOKEN"] != "secret123" {
		t.Errorf("environment.TOKEN = %v, want resolved secret123", entry["environment"])
	}
	if _, hasEnv := entry["env"]; hasEnv {
		t.Errorf("entry must use the 'environment' key, not 'env': %v", entry)
	}
}

func TestWriteMCP_Opencode_RemoteUnifiedAcrossTransports(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "http-server", Registry: false, Transport: "http",
			URL: "https://api.example.com/mcp", Headers: map[string]string{"Authorization": "Bearer tok"},
		}),
		mcpPrim("local", &manifest.MCPDependency{
			Name: "sse-server", Registry: false, Transport: "sse",
			URL: "https://api.example.com/sse",
		}),
	}
	_, _, diags, err := (&opencodeAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	root := readJSON(t, filepath.Join(dir, "opencode.json"))
	servers := root["mcp"].(map[string]any)

	http, ok := servers["http-server"].(map[string]any)
	if !ok {
		t.Fatalf("http-server entry missing: %v", servers)
	}
	if http["type"] != "remote" || http["url"] != "https://api.example.com/mcp" || http["enabled"] != true {
		t.Errorf("http-server = %v", http)
	}
	headers, ok := http["headers"].(map[string]any)
	if !ok || headers["Authorization"] != "Bearer tok" {
		t.Errorf("http-server headers = %v", http["headers"])
	}
	if _, hasServerURL := http["serverUrl"]; hasServerURL {
		t.Errorf("opencode must not switch to serverUrl (that is antigravity's shape): %v", http)
	}

	sse, ok := servers["sse-server"].(map[string]any)
	if !ok {
		t.Fatalf("sse-server entry missing: %v", servers)
	}
	if sse["type"] != "remote" || sse["url"] != "https://api.example.com/sse" || sse["enabled"] != true {
		t.Errorf("sse-server = %v, want the same type:remote+url shape as http (no transport branch)", sse)
	}
	if _, hasHeaders := sse["headers"]; hasHeaders {
		t.Errorf("sse-server should have no headers key when none supplied: %v", sse)
	}
}

func TestWriteMCP_Opencode_MergePreservesUserSettingsAndForeignKeys(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	preexisting := `{"mcp":{"untouched":{"type":"local","command":["kept"]}},"theme":"dark"}`
	if err := os.WriteFile(path, []byte(preexisting), 0644); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "new-server", Registry: false, Transport: "stdio", Command: "new"}),
	}
	if _, _, diags, err := (&opencodeAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}

	root := readJSON(t, path)
	if root["theme"] != "dark" {
		t.Errorf("user's other opencode.json settings lost: %v", root)
	}
	servers := root["mcp"].(map[string]any)
	if _, ok := servers["untouched"]; !ok {
		t.Errorf("preexisting server lost: %v", servers)
	}
	if _, ok := servers["new-server"]; !ok {
		t.Errorf("new server not written: %v", servers)
	}
}

func TestWriteMCP_Opencode_ManagedKeysExpansionDropsStaleEnvironmentAndEnabled(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "opencode.json")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	// Simulate a stale entry: an "environment" key left over from a prior run
	// and a hand-toggled "enabled": false. Neither must survive a redeploy
	// now that both keys are in managedMCPKeys (mcp_common.go).
	preexisting := `{"mcp":{"s1":{"type":"local","command":["cmd"],"environment":{"STALE":"leftover"},"enabled":false}}}`
	if err := os.WriteFile(path, []byte(preexisting), 0644); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "s1", Registry: false, Transport: "stdio", Command: "cmd"}),
	}
	if _, _, diags, err := (&opencodeAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}

	root := readJSON(t, path)
	servers := root["mcp"].(map[string]any)
	s1 := servers["s1"].(map[string]any)
	if s1["enabled"] != true {
		t.Errorf("enabled must be overwritten to true (managed key), got %v", s1["enabled"])
	}
	if _, hasEnv := s1["environment"]; hasEnv {
		t.Errorf("stale environment from a prior run must be dropped when this run has no env vars, got %v", s1["environment"])
	}
}

func TestWriteMCP_Opencode_RedeployDoesNotStackDuplicateEntries(t *testing.T) {
	dir := t.TempDir()
	first := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "s1", Registry: false, Transport: "stdio", Command: "cmd", Args: &[]string{"-a"}}),
	}
	if _, _, diags, err := (&opencodeAdapter{}).WriteMCP(first, dir); err != nil {
		t.Fatalf("first WriteMCP: %v (diags=%v)", err, diags)
	}
	second := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "s1", Registry: false, Transport: "stdio", Command: "cmd", Args: &[]string{"-b"}}),
	}
	if _, _, diags, err := (&opencodeAdapter{}).WriteMCP(second, dir); err != nil {
		t.Fatalf("second WriteMCP: %v (diags=%v)", err, diags)
	}

	root := readJSON(t, filepath.Join(dir, "opencode.json"))
	servers := root["mcp"].(map[string]any)
	if len(servers) != 1 {
		t.Fatalf("servers = %v, want exactly 1 entry for s1 (no duplicate stacking)", servers)
	}
	s1 := servers["s1"].(map[string]any)
	cmd := s1["command"].([]any)
	if len(cmd) != 2 || cmd[1] != "-b" {
		t.Errorf("command = %v, want the latest run's args [cmd -b], not stacked from both runs", cmd)
	}
}

// ── shared: non-https skip ──

func TestWriteMCP_NonHTTPSRemoteSkipped(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "insecure", Registry: false, Transport: "http", URL: "http://plain.example.com/mcp"}),
	}
	files, _, diags, err := (&claudeAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}
	// The file is still written (with an empty mcpServers) even though the
	// only declared server was skipped: a redeploy must not leave a stale
	// entry from a PRIOR successful run sitting in the config untouched.
	if len(files) != 1 {
		t.Fatalf("files = %v, want [.mcp.json]", files)
	}
	root := readJSON(t, filepath.Join(dir, ".mcp.json"))
	if servers, ok := root["mcpServers"].(map[string]any); !ok || len(servers) != 0 {
		t.Errorf("mcpServers = %v, want empty map", root["mcpServers"])
	}
	found := false
	for _, d := range diags {
		if strings.Contains(d, "insecure") && strings.Contains(d, "non-https") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected non-https diagnostic, got: %v", diags)
	}
}

// ── merge: preserves existing entries and foreign keys ──

func TestWriteMCP_MergePreservesForeignKeysAndOtherServers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".mcp.json")
	preexisting := `{"mcpServers":{"untouched":{"type":"stdio","command":"kept"}},"otherTopLevelKey":"kept-too"}`
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(preexisting), 0644); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "new-server", Registry: false, Transport: "stdio", Command: "new"}),
	}
	if _, _, diags, err := (&claudeAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}

	root := readJSON(t, path)
	if root["otherTopLevelKey"] != "kept-too" {
		t.Errorf("foreign top-level key lost: %v", root)
	}
	servers := root["mcpServers"].(map[string]any)
	if _, ok := servers["untouched"]; !ok {
		t.Errorf("preexisting server lost: %v", servers)
	}
	if _, ok := servers["new-server"]; !ok {
		t.Errorf("new server not written: %v", servers)
	}
}

// ── AC8: multi-source provenance + single hash for a merged file ──

func TestRun_MCP_MultiSourceProvenanceAndSingleHash(t *testing.T) {
	dir := t.TempDir()
	depA, depB := "acme/a", "acme/b"
	writeDepManifestWithMCP(t, filepath.Join(dir, "apm_modules", depA), "    - name: from-a\n      registry: false\n      transport: stdio\n      command: a-cmd\n")
	writeDepManifestWithMCP(t, filepath.Join(dir, "apm_modules", depB), "    - name: from-b\n      registry: false\n      transport: stdio\n      command: b-cmd\n")

	m := &manifest.Manifest{
		Name:    "test",
		Version: "1.0.0",
		ParsedDeps: []*manifest.DependencyReference{
			{RepoURL: depA, Owner: "acme", Repo: "a", Source: "git"},
			{RepoURL: depB, Owner: "acme", Repo: "b", Source: "git"},
		},
	}
	resolved := &resolver.ResolutionResult{
		Deps: []resolver.ResolvedDep{
			{Key: depA, RepoURL: depA, Kind: resolver.KindGitSemver, Depth: 1},
			{Key: depB, RepoURL: depB, Kind: resolver.KindGitSemver, Depth: 1},
		},
	}

	result, err := Run([]string{"claude"}, dir, m, resolved, nil, "", false, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	if len(result.MCPFiles) != 1 {
		t.Fatalf("MCPFiles = %v, want exactly 1 hashed file", result.MCPFiles)
	}
	hash, ok := result.MCPFiles[".mcp.json"]
	if !ok || hash == "" {
		t.Fatalf("expected .mcp.json hash, got %v", result.MCPFiles)
	}

	if len(result.MCPProvenance) != 2 {
		t.Fatalf("MCPProvenance = %+v, want 2 entries", result.MCPProvenance)
	}
	bySource := map[string]string{}
	for _, p := range result.MCPProvenance {
		if p.File != ".mcp.json" {
			t.Errorf("provenance file = %q, want .mcp.json: %+v", p.File, p)
		}
		bySource[p.Server] = p.Source
	}
	if bySource["from-a"] != "dependency:"+depA {
		t.Errorf("from-a source = %q, want dependency:%s", bySource["from-a"], depA)
	}
	if bySource["from-b"] != "dependency:"+depB {
		t.Errorf("from-b source = %q, want dependency:%s", bySource["from-b"], depB)
	}
}

// ── redeploy correctness: a server that WAS written on a prior run must not
// silently survive once it's refused/skipped or one of its managed fields is
// omitted -- shallow-merge foreign-key preservation must not resurrect stale
// managed state (codex Review Gate B, HIGH + MEDIUM).

func TestWriteMCP_Redeploy_RefusedServerIsRemoved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REDEPLOY_TOKEN", "secret")

	first := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "flaky", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"TOKEN": "${REDEPLOY_TOKEN}"},
		}),
	}
	if _, _, diags, err := (&claudeAdapter{}).WriteMCP(first, dir); err != nil {
		t.Fatalf("first WriteMCP: %v (diags=%v)", err, diags)
	}
	root := readJSON(t, filepath.Join(dir, ".mcp.json"))
	if _, ok := root["mcpServers"].(map[string]any)["flaky"]; !ok {
		t.Fatal("setup: server should be written on first run")
	}

	// Second run: same server name, now refused (unresolved ${input:}).
	second := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "flaky", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"TOKEN": "${input:now-required}"},
		}),
	}
	if _, _, diags, err := (&claudeAdapter{}).WriteMCP(second, dir); err != nil {
		t.Fatalf("second WriteMCP: %v (diags=%v)", err, diags)
	}
	root = readJSON(t, filepath.Join(dir, ".mcp.json"))
	if _, ok := root["mcpServers"].(map[string]any)["flaky"]; ok {
		t.Errorf("refused server from a prior successful run must be removed, got: %v", root["mcpServers"])
	}
}

func TestWriteMCP_Redeploy_OmittedEnvKeyIsDropped(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("REDEPLOY_TOKEN2", "secret")

	first := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"TOKEN": "${REDEPLOY_TOKEN2}"},
		}),
	}
	if _, _, diags, err := (&antigravityAdapter{}).WriteMCP(first, dir); err != nil {
		t.Fatalf("first WriteMCP: %v (diags=%v)", err, diags)
	}
	root := readJSON(t, filepath.Join(dir, ".agents", "mcp_config.json"))
	env := root["mcpServers"].(map[string]any)["s1"].(map[string]any)["env"].(map[string]any)
	if env["TOKEN"] != "secret" {
		t.Fatalf("setup: TOKEN should resolve on first run, got %v", env["TOKEN"])
	}

	// Second run: TOKEN's var is now undefined -> env-dict undefined = omit,
	// not refuse, so the server is still written but the key is dropped.
	os.Unsetenv("REDEPLOY_TOKEN2")
	second := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
			Env: map[string]string{"TOKEN": "${REDEPLOY_TOKEN2}"},
		}),
	}
	if _, _, diags, err := (&antigravityAdapter{}).WriteMCP(second, dir); err != nil {
		t.Fatalf("second WriteMCP: %v (diags=%v)", err, diags)
	}
	root = readJSON(t, filepath.Join(dir, ".agents", "mcp_config.json"))
	s1 := root["mcpServers"].(map[string]any)["s1"].(map[string]any)
	if env, ok := s1["env"].(map[string]any); ok {
		if _, stillPresent := env["TOKEN"]; stillPresent {
			t.Errorf("stale TOKEN from prior run must not survive an omit, got env=%v", env)
		}
	}
}

func TestWriteMCP_MalformedExistingFileErrors(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, ".mcp.json")
	if err := os.WriteFile(path, []byte("{not valid json"), 0644); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{Name: "s1", Registry: false, Transport: "stdio", Command: "cmd"}),
	}
	_, _, _, err := (&claudeAdapter{}).WriteMCP(prims, dir)
	if err == nil {
		t.Fatal("expected an error, not a silent overwrite of a malformed existing file")
	}

	after, readErr := os.ReadFile(path)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(after) != "{not valid json" {
		t.Errorf("malformed file must be left untouched on error, got: %s", after)
	}
}

// ── registry-backed servers never reach a writer (belt-and-suspenders on
// the collection-layer filter from Step 3; writers assume self-defined-only) ──

// ── end-to-end through Run(): pass --target antigravity explicitly so this
// test doesn't depend on the tempdir's auto-detection state.

func TestRun_MCP_AntigravityExplicitTargetEndToEnd(t *testing.T) {
	dir := t.TempDir()
	m := &manifest.Manifest{
		Name:    "test",
		Version: "1.0.0",
		MCPServers: []*manifest.MCPDependency{
			{Name: "e2e-server", Registry: false, Transport: "stdio", Command: "e2e-cmd"},
		},
	}

	targets, _ := ResolveTargets("antigravity", nil, dir)
	if len(targets) != 1 || targets[0] != "antigravity" {
		t.Fatalf("ResolveTargets with explicit flag = %v", targets)
	}

	result, err := Run(targets, dir, m, nil, nil, "", false, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if result.MCPFiles[".agents/mcp_config.json"] == "" {
		t.Fatalf("expected .agents/mcp_config.json hash in MCPFiles, got %v", result.MCPFiles)
	}
	root := readJSON(t, filepath.Join(dir, ".agents", "mcp_config.json"))
	servers := root["mcpServers"].(map[string]any)
	if _, ok := servers["e2e-server"]; !ok {
		t.Errorf("e2e-server not written via full Run() pipeline: %v", servers)
	}
}

func TestWriteMCP_NoServersProducesNoFiles(t *testing.T) {
	dir := t.TempDir()
	files, _, diags, err := (&claudeAdapter{}).WriteMCP(nil, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}
	if len(files) != 0 || len(diags) != 0 {
		t.Errorf("files=%v diags=%v, want both empty", files, diags)
	}
	if _, err := os.Stat(filepath.Join(dir, ".mcp.json")); !os.IsNotExist(err) {
		t.Error("no file should be created when there are no servers")
	}
}

// ── permission enforcement: os.WriteFile only applies perm on file creation,
// not on rewrite of an existing file (POSIX open() semantics) -- a bake-mode
// config can embed resolved secret values verbatim, so 0600 must be enforced
// on every redeploy, not just the first. Skipped on Windows: os.Chmod there
// only toggles the read-only attribute and cannot distinguish 0600 from 0644.

func TestWriteMCP_RedeployTightensPermissionOnExistingFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits are not meaningfully testable on Windows")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, ".codex", "config.toml")
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	// Simulate a pre-existing file left at a looser mode (e.g. git checkout).
	if err := os.WriteFile(path, []byte("[mcp_servers]\n"), 0644); err != nil {
		t.Fatal(err)
	}

	prims := []Primitive{mcpPrim("local", &manifest.MCPDependency{
		Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
	})}
	if _, _, _, err := (&codexAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0600 {
		t.Errorf("config.toml permission = %o, want 0600 (existing 0644 file must be tightened on redeploy)", got)
	}
}

// ── translate-mode remote URL: an unresolved placeholder is preserved
// verbatim by mf-013 (design.md D4), so the shared non-https guard must defer
// to copilot's own runtime resolution rather than dropping the server ──

func TestWriteMCP_Copilot_TranslatePlaceholderURLNotSkippedByHTTPSGuard(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{
		mcpPrim("local", &manifest.MCPDependency{
			Name: "remote-http", Registry: false, Transport: "http", URL: "${input:mcp-url}",
		}),
		mcpPrim("local", &manifest.MCPDependency{
			Name: "remote-sse", Registry: false, Transport: "sse", URL: "${input:mcp-url}",
		}),
		mcpPrim("local", &manifest.MCPDependency{
			Name: "remote-stream", Registry: false, Transport: "streamable-http", URL: "${input:mcp-url}",
		}),
	}
	_, _, diags, err := (&copilotAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v (diags=%v)", err, diags)
	}
	root := readJSON(t, filepath.Join(dir, ".github", "mcp-config.json"))
	servers, _ := root["mcpServers"].(map[string]any)
	for _, name := range []string{"remote-http", "remote-sse", "remote-stream"} {
		s, ok := servers[name].(map[string]any)
		if !ok {
			t.Fatalf("%s was dropped by the https guard instead of deferring to runtime: diags=%v, servers=%v", name, diags, servers)
		}
		if s["url"] != "${input:mcp-url}" {
			t.Errorf("%s url = %v, want verbatim ${input:mcp-url}", name, s["url"])
		}
	}
}

func TestWriteMCP_Copilot_TranslateLiteralHTTPStillSkipped(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{mcpPrim("local", &manifest.MCPDependency{
		Name: "insecure", Registry: false, Transport: "http", URL: "http://plain.example.com/mcp",
	})}
	_, _, diags, err := (&copilotAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}
	root := readJSON(t, filepath.Join(dir, ".github", "mcp-config.json"))
	servers, _ := root["mcpServers"].(map[string]any)
	if _, ok := servers["insecure"]; ok {
		t.Errorf("a literal (non-placeholder) http:// URL must still be skipped in translate mode: servers=%v", servers)
	}
	found := false
	for _, d := range diags {
		if strings.Contains(d, "insecure") && strings.Contains(d, "non-https") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected non-https diagnostic, got: %v", diags)
	}
}

func TestWriteMCP_Copilot_TranslateLiteralHTTPWithPlaceholderPathStillSkipped(t *testing.T) {
	dir := t.TempDir()
	prims := []Primitive{mcpPrim("local", &manifest.MCPDependency{
		Name: "insecure", Registry: false, Transport: "http", URL: "http://plain.example.com/${input:path}",
	})}
	_, _, diags, err := (&copilotAdapter{}).WriteMCP(prims, dir)
	if err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}
	root := readJSON(t, filepath.Join(dir, ".github", "mcp-config.json"))
	servers, _ := root["mcpServers"].(map[string]any)
	if _, ok := servers["insecure"]; ok {
		t.Errorf("literal http:// scheme must still be skipped even when the path has a runtime placeholder: servers=%v", servers)
	}
	found := false
	for _, d := range diags {
		if strings.Contains(d, "insecure") && strings.Contains(d, "non-https") {
			found = true
		}
	}
	if !found {
		t.Errorf("expected non-https diagnostic, got: %v", diags)
	}
}

// ── M8: per-target header credential placeholder encoding ──

func TestTranslateOpencodeHeaders(t *testing.T) {
	got := translateOpencodeHeaders(map[string]string{
		"Authorization": "Bearer ${MY_TOKEN}",
		"X-Env":         "${env:FOO}",
		"X-Static":      "literal",
	})
	if got["Authorization"] != "Bearer {env:MY_TOKEN}" {
		t.Errorf("Authorization = %q, want Bearer {env:MY_TOKEN}", got["Authorization"])
	}
	if got["X-Env"] != "{env:FOO}" {
		t.Errorf("X-Env = %q, want {env:FOO}", got["X-Env"])
	}
	if got["X-Static"] != "literal" {
		t.Errorf("X-Static = %q, want literal (unchanged)", got["X-Static"])
	}
}

func TestSoleEnvVar(t *testing.T) {
	for v, want := range map[string]string{"${VAR}": "VAR", "${env:TOK}": "TOK"} {
		if name, ok := soleEnvVar(v); !ok || name != want {
			t.Errorf("soleEnvVar(%q) = %q,%v; want %q,true", v, name, ok, want)
		}
	}
	for _, v := range []string{"Bearer ${VAR}", "literal", "${VAR}x", "x${VAR}", ""} {
		if name, ok := soleEnvVar(v); ok {
			t.Errorf("soleEnvVar(%q) = %q,true; want false", v, name)
		}
	}
}

func TestBearerEnvVar(t *testing.T) {
	if name, ok := bearerEnvVar("Bearer ${MY_TOKEN}"); !ok || name != "MY_TOKEN" {
		t.Errorf("bearerEnvVar(Bearer ${MY_TOKEN}) = %q,%v; want MY_TOKEN,true", name, ok)
	}
	for _, v := range []string{"Bearer tok", "${MY_TOKEN}", "Basic ${X}", "Bearer ${A}${B}"} {
		if name, ok := bearerEnvVar(v); ok {
			t.Errorf("bearerEnvVar(%q) = %q,true; want false", v, name)
		}
	}
}

func TestEncodeCodexHeaders(t *testing.T) {
	e := map[string]any{}
	encodeCodexHeaders(e, map[string]string{
		"Authorization": "Bearer ${MY_TOKEN}",
		"X-Env":         "${FOO}",
		"X-Static":      "us-east-1",
	})
	if e["bearer_token_env_var"] != "MY_TOKEN" {
		t.Errorf("bearer_token_env_var = %v, want MY_TOKEN", e["bearer_token_env_var"])
	}
	envH, _ := e["env_http_headers"].(map[string]string)
	if envH["X-Env"] != "FOO" {
		t.Errorf("env_http_headers = %v, want X-Env->FOO", e["env_http_headers"])
	}
	staticH, _ := e["http_headers"].(map[string]string)
	if staticH["X-Static"] != "us-east-1" {
		t.Errorf("http_headers = %v, want X-Static->us-east-1", e["http_headers"])
	}
	// The bearer token must not also leak into the plaintext buckets.
	if _, ok := staticH["Authorization"]; ok {
		t.Errorf("Authorization must not appear in http_headers: %v", staticH)
	}
	if _, ok := envH["Authorization"]; ok {
		t.Errorf("Authorization must not appear in env_http_headers: %v", envH)
	}
}

// TestMCPEntry_HeaderPlaceholderPerTarget covers M8 end-to-end at the entry
// builder: a resolved header carrying ${MY_TOKEN} is encoded per each target's
// native runtime-substitution syntax, never baked.
func TestMCPEntry_HeaderPlaceholderPerTarget(t *testing.T) {
	r := &ResolvedMCPServer{
		Name: "github", Transport: "streamable-http", URL: "https://x/mcp",
		Headers: map[string]string{"Authorization": "Bearer ${MY_TOKEN}"},
	}

	claude, _, _ := claudeMCPEntry(r)
	if h := claude["headers"].(map[string]string); h["Authorization"] != "Bearer ${MY_TOKEN}" {
		t.Errorf("claude header = %v, want Bearer ${MY_TOKEN}", claude["headers"])
	}

	oc, _, _ := opencodeMCPEntry(r)
	if h := oc["headers"].(map[string]string); h["Authorization"] != "Bearer {env:MY_TOKEN}" {
		t.Errorf("opencode header = %v, want Bearer {env:MY_TOKEN}", oc["headers"])
	}

	cx, _, _ := codexMCPEntry(r)
	if cx["bearer_token_env_var"] != "MY_TOKEN" {
		t.Errorf("codex bearer_token_env_var = %v, want MY_TOKEN", cx["bearer_token_env_var"])
	}
	if _, ok := cx["http_headers"]; ok {
		t.Errorf("codex must not bake Authorization into http_headers: %v", cx)
	}
}

// TestWriteMCP_DoesNotWriteThroughAHardLink pins the write shape. An MCP
// config can carry a resolved secret verbatim in bake mode, so the file it
// lands on has to be the one the project contains. The previous
// chmod/os.WriteFile/chmod sequence truncated in place, which writes through
// every name the inode has -- and the leading chmod made it worse, applying
// 0600 to the outside file too. A hard link is invisible to Lstat and to
// every path check above it; only the rename-based write leaves it alone.
func TestWriteMCP_DoesNotWriteThroughAHardLink(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "project")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{dir, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(outside, "victim.json")
	const victimContent = `{"SECRET":"must-not-be-destroyed"}`
	if err := os.WriteFile(victim, []byte(victimContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(victim, filepath.Join(dir, ".mcp.json")); err != nil {
		t.Skipf("SKIPPED: cannot create a hard link here: %v", err)
	}

	prims := []Primitive{mcpPrim("local", &manifest.MCPDependency{
		Name: "s1", Registry: false, Transport: "stdio", Command: "cmd",
	})}
	if _, _, _, err := (&claudeAdapter{}).WriteMCP(prims, dir); err != nil {
		t.Fatalf("WriteMCP: %v", err)
	}

	// The config landed...
	written, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil {
		t.Fatalf("read written config: %v", err)
	}
	if !strings.Contains(string(written), "s1") {
		t.Errorf(".mcp.json = %s, want the deployed server", written)
	}
	// ...and the other name kept its own bytes.
	got, err := os.ReadFile(victim)
	if err != nil {
		t.Fatalf("read victim: %v", err)
	}
	if string(got) != victimContent {
		t.Errorf("outside file = %q, want %q untouched", got, victimContent)
	}
}
