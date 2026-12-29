package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/pack/bundle"
	"github.com/apm-go/apm/internal/yamlcore"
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
		"proj/.mcp.json": `{"mcpServers": {"` + secretURL + `": {"command": "mine"}}}`,
	})
	writeBundleMCPFixture(t, filepath.Join(b.root, "pub", "build", "pub-1.0.0"), config)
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

func writeBundleMCPFixture(t *testing.T, bundleDir string, config []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(bundleDir, ".mcp.json"), config, 0o644); err != nil {
		t.Fatal(err)
	}
	lockPath := filepath.Join(bundleDir, "apm.lock.yaml")
	data, err := os.ReadFile(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := yamlcore.SafeLoad(data)
	if err != nil {
		t.Fatal(err)
	}
	meta, ok := bundle.ParsePackMetadata(doc.Content[0])
	if !ok {
		t.Fatal("missing pack metadata in bundle apm.lock.yaml")
	}
	lf, err := lockfile.ParseLockfile(doc)
	if err != nil {
		t.Fatal(err)
	}
	if meta.BundleFiles == nil {
		meta.BundleFiles = make(map[string]string)
	}
	sum := sha256.Sum256(config)
	meta.BundleFiles[".mcp.json"] = hex.EncodeToString(sum[:])
	updated, err := bundle.EnrichLockfileForPack(lf, meta, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, updated, 0o644); err != nil {
		t.Fatal(err)
	}
}
