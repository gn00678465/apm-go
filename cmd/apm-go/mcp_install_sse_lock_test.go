package main

import (
	"strings"
	"testing"
)

const sseServerLockHead = "lockfile_version: '1'\napm_version: dev\ndependencies: []\n"

const sseServerMCPLock = "mcp_servers:\n- s\nmcp_configs:\n  s:\n    name: s\n    transport: sse\n    registry: false\n    url: https://example.com/sse\n"

func sseServerDeployment(runtime string) string {
	return "- kind: uri\n  target: mcp\n  value: s\n  runtime: " + runtime + "\n  scope: project\n  owners:\n  - .\n  active_owner: .\n  content_hash: null\n"
}

func writeEarlierSSEInstall(t *testing.T, targets, lock string) {
	t.Helper()
	files := map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: " + targets + "\ndependencies:\n  mcp:\n" +
			"    - name: s\n      registry: false\n      transport: sse\n      url: https://example.com/sse\n",
		"apm.lock.yaml":           lock,
		".agents/mcp_config.json": "{\n  \"mcpServers\": {\n    \"s\": {\n      \"serverUrl\": \"https://example.com/sse\"\n    }\n  }\n}",
	}
	if strings.Contains(targets, "claude") {
		files[".mcp.json"] = "{\n  \"mcpServers\": {\n    \"s\": {\n      \"type\": \"sse\",\n      \"url\": \"https://example.com/sse\"\n    }\n  }\n}\n"
	}
	for rel, content := range files {
		writeCompileFile(t, ".", rel, content)
	}
}

func assertSSEInstallMCP(t *testing.T, wantLock string) {
	t.Helper()
	stdout, stderr, code := runCompileCLI(t, "install", "--mcp", "s", "--transport", "sse", "--url", "https://example.com/sse", "--force")
	if code != 0 {
		t.Fatalf("install --mcp: exit %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if want := `mcp "s": SSE transport is not supported by antigravity; skipped`; !strings.Contains(stdout+stderr, want) {
		t.Errorf("install --mcp output lacks %q:\n%s%s", want, stdout, stderr)
	}
	if got, want := readText(t, ".agents/mcp_config.json"), "{\n  \"mcpServers\": {}\n}"; got != want {
		t.Errorf(".agents/mcp_config.json:\n%s\nwant:\n%s", got, want)
	}
	if got := issue50APMVersion.ReplaceAllString(readText(t, "apm.lock.yaml"), "apm_version: dev"); got != wantLock {
		t.Errorf("apm.lock.yaml:\n%s\nwant the server dropped from mcp_target_servers.antigravity alone:\n%s", got, wantLock)
	}
}

func TestInstallMCP_SSEDroppedFromAntigravityLeavesItsLockList(t *testing.T) {
	chdirTemp(t)
	setTestHome(t, t.TempDir())
	writeEarlierSSEInstall(t, "[antigravity]", sseServerLockHead+"deployments:\n"+sseServerDeployment("antigravity")+
		sseServerMCPLock+"mcp_target_servers:\n  antigravity:\n  - s\n")

	assertSSEInstallMCP(t, sseServerLockHead+"deployments: []\n"+sseServerMCPLock)
}

func TestInstallMCP_SSEDroppedFromAntigravityKeepsClaude(t *testing.T) {
	chdirTemp(t)
	setTestHome(t, t.TempDir())
	writeEarlierSSEInstall(t, "[antigravity, claude]", sseServerLockHead+"deployments:\n"+sseServerDeployment("antigravity")+sseServerDeployment("claude")+
		sseServerMCPLock+"mcp_target_servers:\n  antigravity:\n  - s\n  claude:\n  - s\n")

	assertSSEInstallMCP(t, sseServerLockHead+"deployments:\n"+sseServerDeployment("claude")+
		sseServerMCPLock+"mcp_target_servers:\n  claude:\n  - s\n")
	if got, want := readText(t, ".mcp.json"), "{\n  \"mcpServers\": {\n    \"s\": {\n      \"type\": \"sse\",\n      \"url\": \"https://example.com/sse\"\n    }\n  }\n}\n"; got != want {
		t.Errorf(".mcp.json:\n%s\nwant:\n%s", got, want)
	}
}
