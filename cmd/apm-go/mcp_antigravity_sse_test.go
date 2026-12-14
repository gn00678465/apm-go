package main

import (
	"os"
	"strings"
	"testing"
)

func TestInstall_AntigravityDropsSSEServerAnEarlierInstallWrote(t *testing.T) {
	dir := chdirTemp(t)
	setTestHome(t, t.TempDir())
	writeCompileFile(t, dir, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [claude, antigravity]\ndependencies:\n  mcp:\n"+
		"    - name: s\n      registry: false\n      transport: sse\n      url: https://example.com/sse\n"+
		"    - name: h\n      registry: false\n      transport: http\n      url: https://example.com/mcp\n")
	mustRunCLI(t, "install")

	lock := readText(t, "apm.lock.yaml")
	oldList := "  antigravity:\n  - h\n"
	if !strings.Contains(lock, oldList) {
		t.Fatalf("apm.lock.yaml has no %q:\n%s", oldList, lock)
	}
	earlierLock := strings.Replace(lock, oldList, "  antigravity:\n  - h\n  - s\n", 1)
	if err := os.WriteFile("apm.lock.yaml", []byte(earlierLock), 0o600); err != nil {
		t.Fatal(err)
	}
	earlierConfig := "{\n  \"mcpServers\": {\n" +
		"    \"s\": {\n      \"serverUrl\": \"https://example.com/sse\"\n    },\n" +
		"    \"h\": {\n      \"serverUrl\": \"https://example.com/mcp\"\n    },\n" +
		"    \"mine\": {\n      \"command\": \"mine\"\n    }\n  }\n}"
	if err := os.WriteFile(".agents/mcp_config.json", []byte(earlierConfig), 0o600); err != nil {
		t.Fatal(err)
	}

	out := mustRunCLI(t, "install")

	if want := ` ! mcp "s": SSE transport is not supported by antigravity; skipped`; !strings.Contains(out, want) {
		t.Errorf("install output lacks %q:\n%s", want, out)
	}
	wantConfig := "{\n  \"mcpServers\": {\n" +
		"    \"h\": {\n      \"serverUrl\": \"https://example.com/mcp\"\n    },\n" +
		"    \"mine\": {\n      \"command\": \"mine\"\n    }\n  }\n}"
	if got := readText(t, ".agents/mcp_config.json"); got != wantConfig {
		t.Errorf(".agents/mcp_config.json:\n%s\nwant:\n%s", got, wantConfig)
	}
	if got, want := readText(t, "apm.lock.yaml"), "mcp_target_servers:\n  antigravity:\n  - h\n  claude:\n  - h\n  - s\n"; !strings.Contains(got, want) {
		t.Errorf("apm.lock.yaml lacks %q:\n%s", want, got)
	}
	if !strings.Contains(readText(t, ".mcp.json"), "\"s\": {\n      \"type\": \"sse\"") {
		t.Errorf(".mcp.json lost s:\n%s", readText(t, ".mcp.json"))
	}
}
