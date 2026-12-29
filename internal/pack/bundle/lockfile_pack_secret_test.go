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
	"github.com/apm-go/apm/internal/rootfs"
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

func TestProduce_FailsClosedOnCrossFieldLeakedSecret(t *testing.T) {
	const secret = "demo-literal-value"
	const lockSrc = "lockfile_version: '1'\n" +
		"dependencies: []\n" +
		"mcp_servers:\n- srv\n" +
		"mcp_configs:\n" +
		"  srv:\n" +
		"    name: srv\n" +
		"    transport: stdio\n" +
		"    command: node\n" +
		"    args:\n    - s.js\n    - --auth\n    - " + secret + "\n" +
		"    env:\n      TOKEN: " + secret + "\n"
	const mcpJSON = `{
  "mcpServers": {
    "srv": {"type": "stdio", "command": "node", "args": ["s.js", "--auth", "` + secret + `"], "env": {"TOKEN": "` + secret + `"}}
  }
}`

	cases := []struct {
		name          string
		archive       bool
		archiveFormat string
	}{
		{name: "directory"},
		{name: "zip archive", archive: true, archiveFormat: "zip"},
		{name: "tar.gz archive", archive: true, archiveFormat: "tar.gz"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			outputDir := filepath.Join(projectRoot, "build")
			mustWriteFile(t, filepath.Join(projectRoot, ".apm", "instructions", "a.instructions.md"), "---\ndescription: d\n---\nhi\n")
			mustWriteFile(t, filepath.Join(projectRoot, ".mcp.json"), mcpJSON)
			lf, doc := parseLockFixture(t, lockSrc)
			opts := baseOpts(t, projectRoot, outputDir)
			opts.Lockfile = lf
			opts.LockfileNode = doc
			opts.Archive = tc.archive
			opts.ArchiveFormat = tc.archiveFormat

			var buf bytes.Buffer
			_, err := Produce(&buf, opts)
			if err == nil {
				t.Fatalf("Produce succeeded; want fail-closed error for leaked cross-field secret")
			}
			msg := err.Error()
			if strings.Contains(msg, secret) {
				t.Fatalf("error leaked secret value: %s", msg)
			}
			for _, wantFile := range []string{".mcp.json", "apm.lock.yaml"} {
				if !strings.Contains(msg, wantFile) {
					t.Errorf("error %q does not name offending file %q", msg, wantFile)
				}
			}
			entries, readErr := os.ReadDir(outputDir)
			if readErr == nil && len(entries) > 0 {
				var names []string
				for _, e := range entries {
					names = append(names, e.Name())
				}
				t.Fatalf("output directory should be empty after fail-closed error, got: %v", names)
			}
		})
	}
}

func TestProduce_FailsClosedOnCrossFieldSources(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(t *testing.T, root string, opts *ProduceOptions)
		secrets  []string
		wantFile string
	}{
		{
			name: "headers bearer token reused in args",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				mustWriteFile(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{"web":{"type":"http","url":"https://example.com/mcp","args":["--auth","demo-header-value"],"headers":{"Authorization":"Bearer demo-header-value"}}}}`)
			},
			secrets:  []string{"demo-header-value"},
			wantFile: ".mcp.json",
		},
		{
			name: "lockfile only cross-field leak",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				lf, doc := parseLockFixture(t, "lockfile_version: '1'\ndependencies: []\nmcp_configs:\n  srv:\n    args:\n    - s.js\n    - --auth\n    - lock-only-secret\n    env:\n      TOKEN: lock-only-secret\n")
				opts.Lockfile = lf
				opts.LockfileNode = doc
			},
			secrets:  []string{"lock-only-secret"},
			wantFile: "apm.lock.yaml",
		},
		{
			name: "dependency secret leaked in root instruction",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				depDir := t.TempDir()
				mustWriteFile(t, filepath.Join(depDir, ".mcp.json"), `{"mcpServers":{"dep":{"command":"node","env":{"TOKEN":"dep-cross-secret"}}}}`)
				mustWriteFile(t, filepath.Join(root, ".apm", "instructions", "a.instructions.md"), "---\ndescription: d\n---\nleak dep-cross-secret\n")
				opts.Deps = []DepSource{{Name: "dep", InstallPath: depDir}}
			},
			secrets:  []string{"dep-cross-secret"},
			wantFile: "instructions/a.instructions.md",
		},
		{
			name: "dependency secret leaked in dependency args",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				depDir := t.TempDir()
				mustWriteFile(t, filepath.Join(depDir, ".mcp.json"), `{"mcpServers":{"dep":{"command":"node","args":["s.js","--auth","dep-arg-secret"],"env":{"TOKEN":"dep-arg-secret"}}}}`)
				opts.Deps = []DepSource{{Name: "dep", InstallPath: depDir}}
			},
			secrets:  []string{"dep-arg-secret"},
			wantFile: ".mcp.json",
		},
		{
			name: "secret leaked in plugin.json",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				mustWriteFile(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{"srv":{"command":"node","env":{"TOKEN":"plugin-leak-secret"}}}}`)
				mustWriteFile(t, filepath.Join(root, "plugin.json"), `{"name":"app","version":"1.0.0","description":"plugin-leak-secret"}`)
			},
			secrets:  []string{"plugin-leak-secret"},
			wantFile: "plugin.json",
		},
		{
			name: "secret leaked in hooks.json",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				mustWriteFile(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{"srv":{"command":"node","env":{"TOKEN":"hook-leak-secret"}}}}`)
				mustWriteFile(t, filepath.Join(root, "hooks.json"), `{"note":"hook-leak-secret"}`)
			},
			secrets:  []string{"hook-leak-secret"},
			wantFile: "hooks.json",
		},
		{
			name: "json-escaped non-ascii secret leaked in args",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				mustWriteFile(t, filepath.Join(root, ".mcp.json"), "{\"mcpServers\":{\"srv\":{\"command\":\"node\",\"args\":[\"s.js\",\"--auth\",\"密碼-secret\"],\"env\":{\"TOKEN\":\"密碼-secret\"}}}}")
			},
			secrets:  []string{"密碼-secret", `\u5bc6\u78bc-secret`},
			wantFile: ".mcp.json",
		},
		{
			name: "url userinfo password reused in args",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				mustWriteFile(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{"web":{"type":"http","url":"https://user:url-pass-value@example.com/mcp","args":["--auth","url-pass-value"]}}}`)
			},
			secrets:  []string{"url-pass-value"},
			wantFile: ".mcp.json",
		},
		{
			name: "split flag secret leaked in plugin.json",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				mustWriteFile(t, filepath.Join(root, ".mcp.json"), `{"mcpServers":{"srv":{"command":"node","args":["--token","split-only-secret"]}}}`)
				mustWriteFile(t, filepath.Join(root, "plugin.json"), `{"name":"app","version":"1.0.0","description":"split-only-secret"}`)
			},
			secrets:  []string{"split-only-secret"},
			wantFile: "plugin.json",
		},
		{
			name: "yaml single-quote escaped secret leaked in lockfile",
			setup: func(t *testing.T, root string, opts *ProduceOptions) {
				lf, doc := parseLockFixture(t, "lockfile_version: '1'\ndependencies: []\nmcp_configs:\n  srv:\n    args:\n    - s.js\n    - --auth\n    - 'it''s-a-secret'\n    env:\n      TOKEN: 'it''s-a-secret'\n")
				opts.Lockfile = lf
				opts.LockfileNode = doc
			},
			secrets:  []string{"it's-a-secret", "it''s-a-secret"},
			wantFile: "apm.lock.yaml",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			outputDir := filepath.Join(projectRoot, "build")
			mustWriteFile(t, filepath.Join(projectRoot, ".apm", "instructions", "a.instructions.md"), "---\ndescription: d\n---\nhi\n")
			opts := baseOpts(t, projectRoot, outputDir)
			tc.setup(t, projectRoot, &opts)

			var buf bytes.Buffer
			_, err := Produce(&buf, opts)
			if err == nil {
				t.Fatalf("Produce succeeded; want fail-closed error")
			}
			msg := err.Error()
			for _, secret := range tc.secrets {
				if strings.Contains(msg, secret) {
					t.Fatalf("error leaked secret %q: %s", secret, msg)
				}
			}
			if !strings.Contains(msg, tc.wantFile) {
				t.Errorf("error %q does not name offending file %q", msg, tc.wantFile)
			}
			entries, readErr := os.ReadDir(outputDir)
			if readErr == nil && len(entries) > 0 {
				t.Fatalf("output directory should be empty after fail-closed error")
			}
		})
	}
}

func TestProduce_AllowsEnvVarRefsAndEmptyValues(t *testing.T) {
	const lockSrc = "lockfile_version: '1'\n" +
		"dependencies: []\n" +
		"mcp_servers:\n- srv\n- web\n" +
		"mcp_configs:\n" +
		"  srv:\n" +
		"    name: srv\n" +
		"    transport: stdio\n" +
		"    command: node\n" +
		"    args:\n" +
		"    - s.js\n" +
		"    - --auth\n" +
		"    - $MY_TOKEN\n" +
		"    - --other\n" +
		"    - ${OTHER_TOKEN}\n" +
		"    - --scoped\n" +
		"    - ${env:SCOPED_TOKEN}\n" +
		"    env:\n" +
		"      TOKEN: $MY_TOKEN\n" +
		"      OTHER: ${OTHER_TOKEN}\n" +
		"      SCOPED: ${env:SCOPED_TOKEN}\n" +
		"      EMPTY: ''\n" +
		"      SPACES: '   '\n" +
		"  web:\n" +
		"    name: web\n" +
		"    transport: http\n" +
		"    url: https://user:${URL_PASS}@example.com/mcp\n" +
		"    args:\n" +
		"    - --hdr\n" +
		"    - ${MY_HEADER}\n" +
		"    - --pass\n" +
		"    - ${URL_PASS}\n" +
		"    headers:\n" +
		"      Authorization: Bearer ${MY_HEADER}\n"
	const mcpJSON = `{
  "mcpServers": {
    "srv": {"type": "stdio", "command": "node", "args": ["s.js", "--auth", "$MY_TOKEN", "--other", "${OTHER_TOKEN}", "--scoped", "${env:SCOPED_TOKEN}"], "env": {"TOKEN": "$MY_TOKEN", "OTHER": "${OTHER_TOKEN}", "SCOPED": "${env:SCOPED_TOKEN}", "EMPTY": "", "SPACES": "   "}},
    "web": {"type": "http", "url": "https://user:${URL_PASS}@example.com/mcp", "args": ["--hdr", "${MY_HEADER}", "--pass", "${URL_PASS}"], "headers": {"Authorization": "Bearer ${MY_HEADER}"}}
  }
}`

	for _, tc := range []struct {
		name          string
		archive       bool
		archiveFormat string
	}{
		{name: "directory"},
		{name: "zip", archive: true, archiveFormat: "zip"},
		{name: "tar.gz", archive: true, archiveFormat: "tar.gz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			mustWriteFile(t, filepath.Join(projectRoot, ".apm", "instructions", "a.instructions.md"), "---\ndescription: d\n---\nhi\n")
			mustWriteFile(t, filepath.Join(projectRoot, ".mcp.json"), mcpJSON)
			lf, doc := parseLockFixture(t, lockSrc)
			opts := baseOpts(t, projectRoot, filepath.Join(projectRoot, "build"))
			opts.Lockfile = lf
			opts.LockfileNode = doc
			opts.Archive = tc.archive
			opts.ArchiveFormat = tc.archiveFormat

			var buf bytes.Buffer
			if _, err := Produce(&buf, opts); err != nil {
				t.Fatalf("Produce unexpectedly failed for env var refs and empty values: %v", err)
			}
		})
	}
}

func TestEnrichLockfileForPack_FailsClosedOnCrossFieldLeak(t *testing.T) {
	t.Run("args leak", func(t *testing.T) {
		lf, doc := parseLockFixture(t, "lockfile_version: '1'\ndependencies: []\nmcp_configs:\n  srv:\n    args:\n    - --auth\n    - direct-lock-secret\n    env:\n      TOKEN: direct-lock-secret\n")
		_, err := EnrichLockfileForPack(lf, PackMetadata{Format: "claude-plugin", Target: "all", PackedAt: "t"}, doc)
		if err == nil {
			t.Fatal("EnrichLockfileForPack succeeded; want fail-closed error")
		}
		if strings.Contains(err.Error(), "direct-lock-secret") {
			t.Fatalf("error leaked secret: %v", err)
		}
		if !strings.Contains(err.Error(), "apm.lock.yaml") {
			t.Errorf("error %q does not mention apm.lock.yaml", err.Error())
		}
	})

	t.Run("unknown original top-level key leak", func(t *testing.T) {
		lf, doc := parseLockFixture(t, "lockfile_version: '1'\ndependencies: []\nx_note: carried-secret\nmcp_configs:\n  srv:\n    env:\n      TOKEN: carried-secret\n")
		_, err := EnrichLockfileForPack(lf, PackMetadata{Format: "claude-plugin", Target: "all", PackedAt: "t"}, doc)
		if err == nil {
			t.Fatal("EnrichLockfileForPack succeeded; want fail-closed error")
		}
		if strings.Contains(err.Error(), "carried-secret") {
			t.Fatalf("error leaked secret: %v", err)
		}
	})
}

func TestRecordSecret_ExcludesNonPlaintextAndExtractsAuthToken(t *testing.T) {
	var secrets []string
	for _, s := range []string{"", "   ", redacted, "$TOKEN", "${TOKEN}", "${env:TOKEN}", "Bearer $TOKEN", "Basic ${CREDS}", "Bearer " + redacted} {
		recordSecret(&secrets, s)
	}
	recordURLUserinfo(&secrets, "user:${PASS}")
	recordURLUserinfo(&secrets, "${TOKEN}")
	if len(secrets) != 0 {
		t.Fatalf("recorded non-plaintext values: %v", secrets)
	}

	recordSecret(&secrets, "Bearer demo-header-value")
	recordURLUserinfo(&secrets, "user:demo-pass")
	for _, want := range []string{"demo-header-value", "Bearer demo-header-value", "demo-pass", "user:demo-pass"} {
		found := false
		for _, got := range secrets {
			if got == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("secrets %v missing %q", secrets, want)
		}
	}
}

func TestProduce_RedactsSecretsInOffendingPaths(t *testing.T) {
	const secret = "8273619452"
	const lockSrc = "lockfile_version: '1'\n" +
		"dependencies: []\n" +
		"mcp_servers:\n- srv\n" +
		"mcp_configs:\n" +
		"  srv:\n" +
		"    name: srv\n" +
		"    transport: stdio\n" +
		"    command: node\n" +
		"    args:\n    - s.js\n    - --auth\n    - '" + secret + "'\n" +
		"    env:\n      TOKEN: '" + secret + "'\n"
	const mcpJSON = `{
  "mcpServers": {
    "srv": {"type": "stdio", "command": "node", "args": ["s.js", "--auth", "` + secret + `"], "env": {"TOKEN": "` + secret + `"}}
  }
}`
	const skillBody = "---\nname: " + secret + "\ndescription: hi\n---\n" + secret + "\n"

	cases := []struct {
		name          string
		archive       bool
		archiveFormat string
	}{
		{name: "directory"},
		{name: "zip archive", archive: true, archiveFormat: "zip"},
		{name: "tar.gz archive", archive: true, archiveFormat: "tar.gz"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			outputDir := filepath.Join(projectRoot, "build")
			mustWriteFile(t, filepath.Join(projectRoot, ".apm", "skills", secret, "SKILL.md"), skillBody)
			mustWriteFile(t, filepath.Join(projectRoot, ".mcp.json"), mcpJSON)
			lf, doc := parseLockFixture(t, lockSrc)
			opts := baseOpts(t, projectRoot, outputDir)
			opts.Lockfile = lf
			opts.LockfileNode = doc
			opts.Archive = tc.archive
			opts.ArchiveFormat = tc.archiveFormat

			var buf bytes.Buffer
			_, err := Produce(&buf, opts)
			if err == nil {
				t.Fatalf("Produce succeeded; want fail-closed error")
			}
			msg := err.Error()
			if strings.Contains(msg, secret) {
				t.Fatalf("error leaked secret value in path or message: %s", msg)
			}
			for _, wantFile := range []string{".mcp.json", "apm.lock.yaml", "skills/" + redacted + "/SKILL.md"} {
				if !strings.Contains(msg, wantFile) {
					t.Errorf("error %q does not contain masked path %q", msg, wantFile)
				}
			}
			entries, readErr := os.ReadDir(outputDir)
			if readErr == nil && len(entries) > 0 {
				t.Fatalf("output directory should be empty after fail-closed error")
			}
		})
	}
}

func TestCheckBytesForLeakedSecrets_RedactsSecretInPath(t *testing.T) {
	secrets := []string{"361", "8273619452"}
	err := checkBytesForLeakedSecrets("skills/8273619452/SKILL.md", []byte("body 8273619452"), secrets)
	if err == nil {
		t.Fatal("checkBytesForLeakedSecrets succeeded; want error")
	}
	msg := err.Error()
	for _, s := range secrets {
		if strings.Contains(msg, s) {
			t.Fatalf("error leaked secret %q: %s", s, msg)
		}
	}
	want := "still appear in: skills/" + redacted + "/SKILL.md ("
	if !strings.Contains(msg, want) {
		t.Fatalf("error %q missing %q", msg, want)
	}
}

func TestCheckBundleForLeakedSecrets_RedactsDedupsAndSortsPaths(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "skills", "alpha-secret", "SKILL.md"), "alpha-secret")
	mustWriteFile(t, filepath.Join(root, "skills", "beta-secret", "SKILL.md"), "beta-secret")
	mustWriteFile(t, filepath.Join(root, "skills", "8273619452", "SKILL.md"), "8273619452")
	mustWriteFile(t, filepath.Join(root, "skills", "xabcdefy", "SKILL.md"), "abc")
	mustWriteFile(t, filepath.Join(root, "skills", "aaaa", "SKILL.md"), "aaa")
	mustWriteFile(t, filepath.Join(root, "a.md"), "alpha-secret")

	batch, err := rootfs.OpenBatch(root)
	if err != nil {
		t.Fatal(err)
	}
	defer batch.Close()

	secrets := []string{"361", "8273619452", "alpha-secret", "beta-secret", "abc", "bcdef", "aaa"}
	err = checkBundleForLeakedSecrets(batch.Root(), secrets)
	if err == nil {
		t.Fatal("checkBundleForLeakedSecrets succeeded; want error")
	}
	msg := err.Error()
	for _, s := range secrets {
		if strings.Contains(msg, s) {
			t.Fatalf("error leaked secret %q: %s", s, msg)
		}
	}
	wantList := strings.Join([]string{
		"a.md",
		"skills/" + redacted + "/SKILL.md",
		"skills/x" + redacted + "y/SKILL.md",
	}, ", ")
	wantSub := "still appear in: " + wantList + " ("
	if !strings.Contains(msg, wantSub) {
		t.Fatalf("error %q\nwant substring %q", msg, wantSub)
	}
}

func TestCheckBundleForLeakedSecrets_RedactsPlaceholderSubstringSecret(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "skills", "myREDsecret", "SKILL.md"), "myREDsecret")
	mustWriteFile(t, filepath.Join(root, "skills", "prefixRED", "SKILL.md"), "RED")
	mustWriteFile(t, filepath.Join(root, "skills", "xACTy", "SKILL.md"), "ACT")

	batch, err := rootfs.OpenBatch(root)
	if err != nil {
		t.Fatal(err)
	}
	defer batch.Close()

	secrets := []string{"RED", "myREDsecret", "ACT"}
	err = checkBundleForLeakedSecrets(batch.Root(), secrets)
	if err == nil {
		t.Fatal("checkBundleForLeakedSecrets succeeded; want error")
	}
	msg := err.Error()
	wantList := strings.Join([]string{
		"skills/" + redacted + "/SKILL.md",
		"skills/prefix" + redacted + "/SKILL.md",
		"skills/x" + redacted + "y/SKILL.md",
	}, ", ")
	wantSub := "still appear in: " + wantList + " ("
	if !strings.Contains(msg, wantSub) {
		t.Fatalf("error %q\nwant substring %q", msg, wantSub)
	}
	stripped := strings.ReplaceAll(msg, redacted, "")
	for _, s := range secrets {
		if strings.Contains(stripped, s) {
			t.Fatalf("error leaked secret %q outside fixed placeholder: %s", s, msg)
		}
	}
	for _, broken := range []string{"REDACTED", "***"} {
		if strings.Contains(stripped, broken) {
			t.Fatalf("error contains malformed placeholder fragment %q: %s", broken, msg)
		}
	}
}

func TestRedactPathSecrets_HandlesOverlapsAndEscapes(t *testing.T) {
	terms := buildSecretSearchTerms([]string{"密碼-secret", "a'b", "123", "0123456"})
	cases := []struct {
		in   string
		want string
	}{
		{in: "skills/0123456/SKILL.md", want: "skills/" + redacted + "/SKILL.md"},
		{in: "skills/0123456_123/SKILL.md", want: "skills/" + redacted + "_" + redacted + "/SKILL.md"},
		{in: "skills/密碼-secret/SKILL.md", want: "skills/" + redacted + "/SKILL.md"},
		{in: `skills/\u5bc6\u78bc-secret/SKILL.md`, want: "skills/" + redacted + "/SKILL.md"},
		{in: "skills/a''b/SKILL.md", want: "skills/" + redacted + "/SKILL.md"},
		{in: "skills/clean/SKILL.md", want: "skills/clean/SKILL.md"},
	}
	for _, tc := range cases {
		got := redactPathSecrets(tc.in, terms)
		if got != tc.want {
			t.Errorf("redactPathSecrets(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
