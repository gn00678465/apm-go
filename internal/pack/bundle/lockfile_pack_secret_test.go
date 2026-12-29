package bundle

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
	"go.yaml.in/yaml/v4"
)

func parseLockFixture(t *testing.T, src string) (*lockfile.Lockfile, *yaml.Node) {
	t.Helper()
	doc, err := yamlcore.SafeLoad([]byte(src))
	if err != nil {
		t.Fatalf("SafeLoad: %v", err)
	}
	lf, err := lockfile.ParseLockfile(doc)
	if err != nil {
		t.Fatalf("ParseLockfile: %v", err)
	}
	return lf, doc
}

func TestEnrichLockfileForPack_SanitizesMCPConfigs(t *testing.T) {
	const knownGHP = "ghp_0123456789abcdefghij"
	src := strings.Join([]string{
		"lockfile_version: '1'",
		"dependencies: []",
		"mcp_servers:",
		"- srv",
		"- web",
		"- my-keychain",
		"mcp_configs:",
		"  srv:",
		"    name: srv",
		"    transport: stdio",
		"    command: API_KEY=cmd_val_123 node s.js",
		"    args:",
		"    - --token=inline-secret-value",
		"    - --password space-secret-value",
		"    - --token",
		"    - split-secret-value",
		"    - --verbose",
		"    - --token",
		"    - --apikey",
		"    - double-flag-secret-value",
		"    - " + knownGHP,
		"    env:",
		"      TOKEN: demo-literal-value",
		"    environment:",
		"      OTHER: env-obj-secret-value",
		"    custom:",
		"      nested:",
		"        api_key: nested-apikey-secret",
		"        accessKey: nested-accesskey-secret",
		"        note: keep-me",
		"    registry: false",
		"    enabled: true",
		"  web:",
		"    name: web",
		"    transport: http",
		"    url: https://user:url-secret-value@example.com/mcp",
		"    headers:",
		"      Authorization: Bearer demo-header-value",
		"    authorization: Bearer top-auth-secret-value",
		"    x_token: custom-token-secret-value",
		"    registry: false",
		"    enabled: 1e3",
		"  my-keychain:",
		"    name: my-keychain",
		"    transport: stdio",
		"    command: npx",
		"    args:",
		"    - server",
		"    enabled: 1:30",
	}, "\n") + "\n"

	lf, doc := parseLockFixture(t, src)
	origBytes, err := yamlcore.SafeDump(lf.MCPConfigs["srv"])
	if err != nil {
		t.Fatal(err)
	}

	out, err := EnrichLockfileForPack(lf, PackMetadata{Format: "claude-plugin", Target: "all", PackedAt: "2026-12-29T00:00:00Z"}, doc)
	if err != nil {
		t.Fatalf("EnrichLockfileForPack: %v", err)
	}
	text := string(out)

	for _, secret := range []string{
		"demo-literal-value",
		"demo-header-value",
		"cmd_val_123",
		"inline-secret-value",
		"space-secret-value",
		"split-secret-value",
		"double-flag-secret-value",
		knownGHP,
		"env-obj-secret-value",
		"nested-apikey-secret",
		"nested-accesskey-secret",
		"url-secret-value",
		"top-auth-secret-value",
		"custom-token-secret-value",
	} {
		if strings.Contains(text, secret) {
			t.Errorf("bundle lockfile leaked secret %q:\n%s", secret, text)
		}
	}

	afterBytes, err := yamlcore.SafeDump(lf.MCPConfigs["srv"])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origBytes, afterBytes) {
		t.Errorf("EnrichLockfileForPack mutated caller MCPConfigs:\nbefore:\n%s\nafter:\n%s", origBytes, afterBytes)
	}

	parsedDoc, err := yamlcore.SafeLoad(out)
	if err != nil {
		t.Fatalf("output lockfile is not valid safe YAML: %v\n%s", err, text)
	}
	parsedLock, err := lockfile.ParseLockfile(parsedDoc)
	if err != nil {
		t.Fatalf("ParseLockfile(output): %v\n%s", err, text)
	}
	for _, server := range []string{"srv", "web", "my-keychain"} {
		if _, ok := parsedLock.MCPConfigs[server]; !ok {
			t.Errorf("server %q missing from sanitized mcp_configs:\n%s", server, text)
		}
	}
	for _, want := range []string{
		"keep-me",
		"--verbose",
		"***REDACTED***",
		"transport: stdio",
		"transport: http",
		"https://***REDACTED***@example.com/mcp",
		"API_KEY=***REDACTED*** node s.js",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("bundle lockfile missing expected structural content %q:\n%s", want, text)
		}
	}
}

func TestEnrichLockfileForPack_UntaggedScalarAndOriginalFallback(t *testing.T) {
	_, origDoc := parseLockFixture(t, "lockfile_version: '1'\ndependencies: []\nmcp_configs:\n  srv:\n    env:\n      TOKEN: orig-only-secret\n")
	empty := &lockfile.Lockfile{Version: "1"}
	out, err := EnrichLockfileForPack(empty, PackMetadata{Format: "claude-plugin", Target: "all", PackedAt: "t"}, origDoc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "orig-only-secret") {
		t.Errorf("secret leaked from original node:\n%s", out)
	}

	untagged := &lockfile.Lockfile{
		Version: "1",
		MCPConfigs: map[string]*yaml.Node{
			"srv": {
				Kind: yaml.MappingNode,
				Tag:  "!!map",
				Content: []*yaml.Node{
					{Kind: yaml.ScalarNode, Value: "url"},
					{Kind: yaml.ScalarNode, Value: "https://user:untagged-secret@example.com/mcp"},
				},
			},
		},
	}
	out2, err := EnrichLockfileForPack(untagged, PackMetadata{Format: "claude-plugin", Target: "all", PackedAt: "t"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out2), "untagged-secret") {
		t.Errorf("secret leaked from untagged scalar:\n%s", out2)
	}
	if !strings.Contains(string(out2), "https://***REDACTED***@example.com/mcp") {
		t.Errorf("expected redacted URL in output:\n%s", out2)
	}
}

func TestProduce_SanitizesEmbeddedLockfileAcrossBundleAndArchives(t *testing.T) {
	const lockSrc = "lockfile_version: '1'\n" +
		"dependencies: []\n" +
		"mcp_servers:\n- srv\n- web\n" +
		"mcp_configs:\n" +
		"  srv:\n" +
		"    name: srv\n" +
		"    transport: stdio\n" +
		"    command: node\n" +
		"    args:\n    - s.js\n" +
		"    env:\n      TOKEN: demo-literal-value\n" +
		"  web:\n" +
		"    name: web\n" +
		"    transport: http\n" +
		"    url: https://example.com/mcp\n" +
		"    headers:\n      Authorization: Bearer demo-header-value\n"
	secrets := []string{"demo-literal-value", "demo-header-value"}

	cases := []struct {
		name          string
		writeMCPJSON  bool
		archive       bool
		archiveFormat string
	}{
		{name: "directory with mcp.json", writeMCPJSON: true},
		{name: "directory without mcp.json", writeMCPJSON: false},
		{name: "zip archive", writeMCPJSON: true, archive: true, archiveFormat: "zip"},
		{name: "tar.gz archive", writeMCPJSON: true, archive: true, archiveFormat: "tar.gz"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			mustWriteFile(t, filepath.Join(projectRoot, ".apm", "instructions", "a.instructions.md"), "---\ndescription: d\n---\nhi\n")
			if tc.writeMCPJSON {
				mustWriteFile(t, filepath.Join(projectRoot, ".mcp.json"), `{
  "mcpServers": {
    "srv": {"type": "stdio", "command": "node", "args": ["s.js"], "env": {"TOKEN": "demo-literal-value"}},
    "web": {"type": "http", "url": "https://example.com/mcp", "headers": {"Authorization": "Bearer demo-header-value"}}
  }
}`)
			}
			lf, doc := parseLockFixture(t, lockSrc)
			opts := baseOpts(t, projectRoot, filepath.Join(projectRoot, "build"))
			opts.Lockfile = lf
			opts.LockfileNode = doc
			opts.Archive = tc.archive
			opts.ArchiveFormat = tc.archiveFormat

			var buf bytes.Buffer
			res, err := Produce(&buf, opts)
			if err != nil {
				t.Fatalf("Produce: %v", err)
			}

			files := readBundleEntries(t, res.BundleDir, tc.archiveFormat, tc.archive)
			lockBytes, ok := files["apm.lock.yaml"]
			if !ok {
				t.Fatalf("apm.lock.yaml missing from bundle entries: %v", mapKeys(files))
			}
			for path, data := range files {
				for _, secret := range secrets {
					if strings.Contains(string(data), secret) {
						t.Errorf("bundle file %q leaked %q:\n%s", path, secret, data)
					}
				}
			}
			lockText := string(lockBytes)
			for _, want := range []string{"mcp_configs:", "  srv:", "  web:", "command: node", "url: https://example.com/mcp"} {
				if !strings.Contains(lockText, want) {
					t.Errorf("apm.lock.yaml missing %q:\n%s", want, lockText)
				}
			}
		})
	}
}

func readBundleEntries(t *testing.T, path, archiveFormat string, archive bool) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	if !archive {
		err := filepath.WalkDir(path, func(p string, d os.DirEntry, walkErr error) error {
			if walkErr != nil || d.IsDir() {
				return walkErr
			}
			rel, err := filepath.Rel(path, p)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			files[filepath.ToSlash(rel)] = data
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	if archiveFormat == "zip" {
		zr, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		for _, f := range zr.File {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				t.Fatal(err)
			}
			_, rel, ok := strings.Cut(f.Name, "/")
			if !ok {
				rel = f.Name
			}
			files[rel] = data
		}
		return files
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			t.Fatal(err)
		}
		_, rel, ok := strings.Cut(hdr.Name, "/")
		if !ok {
			rel = hdr.Name
		}
		files[rel] = data
	}
	return files
}

func mapKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
