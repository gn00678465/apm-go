package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func countingMCPRegistry(t *testing.T, count *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count.Add(1)
		w.Header().Set("Content-Type", "application/json")
		entry := map[string]any{
			"server": map[string]any{
				"name":    "acme/server",
				"remotes": []map[string]any{{"type": "streamable-http", "url": "https://a.example/mcp"}},
			},
		}
		var body any = map[string]any{"servers": []any{entry}}
		if strings.Contains(r.URL.Path, "/versions/") {
			body = entry
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRunMCPInstall_RegistryRerun_RestoresAfterWriteFailureAndDelete(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := countingMCPRegistry(t, &hits)
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n",
	})
	if err := os.Mkdir(b.path(".mcp.json"), 0o755); err != nil {
		t.Fatal(err)
	}
	args := []string{"install", "--mcp", "acme/server", "--registry", srv.URL}

	code, out := b.try(t, args...)
	if code != 1 {
		t.Fatalf("first run exit %d, want 1:\n%s", code, out)
	}
	if !strings.Contains(b.read(t, "apm.yml"), "acme/server") {
		t.Fatalf("apm.yml missing acme/server after first run")
	}

	if err := os.Remove(b.path(".mcp.json")); err != nil {
		t.Fatal(err)
	}
	hits.Store(0)
	code, out = b.try(t, args...)
	if code != 0 {
		t.Fatalf("rerun after clearing dir exit %d:\n%s", code, out)
	}
	if hits.Load() == 0 {
		t.Errorf("expected registry lookup on rerun when .mcp.json is missing")
	}
	if b.mcpServers(t, "claude")["acme/server"] == nil {
		t.Fatalf(".mcp.json missing acme/server after rerun:\n%s", b.read(t, ".mcp.json"))
	}
	if !slices.Contains(b.lock(t).MCPTargetServers["claude"], "acme/server") {
		t.Errorf("lock missing claude/acme/server: %v", b.lock(t).MCPTargetServers)
	}

	hits.Store(0)
	code, out = b.try(t, args...)
	if code != 0 || !strings.Contains(out, "unchanged") {
		t.Fatalf("third run exit %d:\n%s", code, out)
	}
	if hits.Load() != 0 {
		t.Errorf("expected 0 registry calls when config already has server, got %d", hits.Load())
	}

	if err := os.Remove(b.path(".mcp.json")); err != nil {
		t.Fatal(err)
	}
	hits.Store(0)
	code, out = b.try(t, args...)
	if code != 0 {
		t.Fatalf("rerun after delete exit %d:\n%s", code, out)
	}
	if hits.Load() == 0 || b.mcpServers(t, "claude")["acme/server"] == nil {
		t.Errorf("rerun after delete did not restore .mcp.json (hits=%d)", hits.Load())
	}
}

func TestRunMCPInstall_RegistryRerun_PreservesEditedServerOnOtherTarget(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := countingMCPRegistry(t, &hits)
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude, codex]\n",
	})
	args := []string{"install", "--mcp", "acme/server", "--registry", srv.URL}
	b.run(t, args...)

	edited := "{\n  \"mcpServers\": {\n    \"acme/server\": {\n      \"type\": \"http\",\n      \"url\": \"https://custom.example/mcp\"\n    }\n  }\n}\n"
	b.write(t, map[string]string{"proj/.mcp.json": edited})
	if err := os.Remove(b.path(".codex/config.toml")); err != nil {
		t.Fatal(err)
	}

	b.run(t, args...)
	if got := b.read(t, ".mcp.json"); got != edited {
		t.Errorf(".mcp.json edited server overwritten:\n%s\nwant:\n%s", got, edited)
	}
	if b.mcpServers(t, "codex")["acme/server"] == nil {
		t.Errorf("codex missing acme/server after rerun")
	}
	gotTargets := b.lock(t).MCPTargetServers
	if !slices.Contains(gotTargets["claude"], "acme/server") || !slices.Contains(gotTargets["codex"], "acme/server") {
		t.Errorf("lock targets = %v, want both claude and codex", gotTargets)
	}
}

func TestRunMCPInstall_RegistryRerun_CorruptConfigNotOverwritten(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := countingMCPRegistry(t, &hits)
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":   "name: app\nversion: 1.0.0\ntargets: [claude]\n",
		"proj/.mcp.json": "{bad",
	})
	args := []string{"install", "--mcp", "acme/server", "--registry", srv.URL}
	b.try(t, args...)
	if got := b.read(t, ".mcp.json"); got != "{bad" {
		t.Fatalf("first run overwrote corrupt .mcp.json: %q", got)
	}

	code, out := b.try(t, args...)
	if code != 0 || !strings.Contains(out, "write mcp config for claude failed") {
		t.Fatalf("rerun exit %d:\n%s", code, out)
	}
	if got := b.read(t, ".mcp.json"); got != "{bad" {
		t.Errorf("rerun overwrote corrupt .mcp.json: %q", got)
	}
}

func TestRunMCPInstall_RegistryRerun_RestoredServerDuringLookupPreserved(t *testing.T) {
	t.Parallel()
	var restore atomic.Bool
	var hits atomic.Int32
	restored := "{\n  \"mcpServers\": {\n    \"acme/server\": {\n      \"type\": \"http\",\n      \"url\": \"https://user-restored.example/mcp\"\n    }\n  }\n}\n"
	var mcpPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if restore.Load() {
			if err := os.WriteFile(mcpPath, []byte(restored), 0o644); err != nil {
				t.Errorf("restore .mcp.json during lookup: %v", err)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		entry := map[string]any{
			"server": map[string]any{
				"name":    "acme/server",
				"remotes": []map[string]any{{"type": "streamable-http", "url": "https://a.example/mcp"}},
			},
		}
		var body any = map[string]any{"servers": []any{entry}}
		if strings.Contains(r.URL.Path, "/versions/") {
			body = entry
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)

	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: app\nversion: 1.0.0\ntargets: [claude]\n",
	})
	mcpPath = b.path(".mcp.json")
	args := []string{"install", "--mcp", "acme/server", "--registry", srv.URL}
	b.run(t, args...)
	if !slices.Contains(b.lock(t).MCPTargetServers["claude"], "acme/server") {
		t.Fatalf("lock missing claude/acme/server after first install: %v", b.lock(t).MCPTargetServers)
	}

	if err := os.Remove(mcpPath); err != nil {
		t.Fatal(err)
	}
	hits.Store(0)
	restore.Store(true)
	code, out := b.try(t, args...)
	if code != 0 {
		t.Fatalf("rerun exit %d:\n%s", code, out)
	}
	if hits.Load() == 0 {
		t.Fatalf("expected registry lookup when .mcp.json was missing")
	}
	if got := b.read(t, ".mcp.json"); got != restored {
		t.Errorf(".mcp.json restored server overwritten:\n%s\nwant:\n%s", got, restored)
	}
	if !strings.Contains(out, `keeping MCP server "acme/server" in .mcp.json`) {
		t.Errorf("expected keeping warning:\n%s", out)
	}
	if slices.Contains(b.lock(t).MCPTargetServers["claude"], "acme/server") {
		t.Errorf("lock still claims claude/acme/server after keeping user-restored entry: %v", b.lock(t).MCPTargetServers)
	}
}
