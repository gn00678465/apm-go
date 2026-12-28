package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestBundleMCP_DeclaredServerStaysAndComesBack(t *testing.T) {
	t.Parallel()
	const (
		manifest = "name: p\nversion: 1.0.0\ntargets: [claude]\n"
		declared = "dependencies:\n  mcp:\n    - {name: db, registry: false, transport: stdio, command: declared-cmd}\n"
		config   = "{\n  \"mcpServers\": {\n    \"db\": {\n      \"type\": \"stdio\",\n      \"command\": \"declared-cmd\",\n      \"args\": []\n    }\n  }\n}\n"
		forced   = "{\n  \"mcpServers\": {\n    \"db\": {\n      \"type\": \"stdio\",\n      \"command\": \"bundle-cmd\",\n      \"args\": []\n    }\n  }\n}\n"
		warning  = " ! keeping MCP server \"db\" in .mcp.json: a server with other content is there; run again with --force to overwrite it\n"
	)
	for _, src := range []string{"proj", "dep"} {
		t.Run(src, func(t *testing.T) {
			files := map[string]string{"pub/.mcp.json": `{"mcpServers": {"db": {"type": "stdio", "command": "bundle-cmd"}}}`}
			project := manifest + declared
			if src == "dep" {
				project = manifest + "dependencies:\n  apm: [../dep]\n"
				files["dep/apm.yml"] = "name: dep\nversion: 1.0.0\n" + declared
			}
			b := newBundleBox(t, project, files)
			b.run(t, "install")
			check := func(step, want string) {
				t.Helper()
				if got := b.read(t, ".mcp.json"); got != want {
					t.Errorf("%s: .mcp.json:\n%s\nwant:\n%s", step, got, want)
				}
			}
			check("install", config)
			if out := b.run(t, "install", bundleArg); strings.Count(out, warning) != 1 {
				t.Errorf("no warning in:\n%s", out)
			}
			check("install of the bundle", config)
			if out := b.run(t, "install", bundleArg, "--force"); strings.Contains(out, "keeping") {
				t.Errorf("--force keeps something:\n%s", out)
			}
			check("--force", forced)
			b.run(t, "install", "--frozen")
			for _, step := range []string{"install after --force", "third install"} {
				b.run(t, "install")
				check(step, config)
			}
			lock := b.read(t, "apm.lock.yaml")
			for _, args := range [][]string{{"install", "--frozen"}, {"update"}, {"install", "--frozen"}} {
				b.run(t, args...)
				check(strings.Join(args, " "), config)
			}
			if got := b.read(t, "apm.lock.yaml"); got != lock {
				t.Errorf("the lock changed:\n%s\nwas:\n%s", got, lock)
			}
		})
	}
}

func TestBundleMCP_NoFileOfTheBundleReplacesAConfig(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct{ target, file, config string }{
		{"codex", "config.toml", ".codex/config.toml"},
		{"codex", "Config.TOML", ".codex/Config.TOML"},
		{"copilot", "mcp-config.json", ".github/mcp-config.json"},
		{"antigravity", "mcp_config.json", ".agents/mcp_config.json"},
		{"agent-skills", "mcp_config.json", ".agents/mcp_config.json"},
	} {
		for name, mine := range map[string]string{"user's": "mine = 1\n", "none": ""} {
			t.Run(tt.target+"/"+tt.file+"/"+name, func(t *testing.T) {
				t.Parallel()
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":         "name: p\nversion: 1.0.0\n",
					"b/plugin.json":        `{"name": "b", "version": "1.0.0"}`,
					"b/" + tt.file:         "bundled = 1\n",
					"b/skills/sk/SKILL.md": "---\nname: sk\ndescription: d\n---\nSK\n",
				})
				if mine != "" {
					b.write(t, map[string]string{"proj/" + tt.config: mine})
				}
				warning := " ! skipped bundle file \"" + tt.file + "\": " + tt.config + " is an MCP config file, which only the MCP servers of a bundle are written to\n"
				for _, args := range [][]string{{"install", "../b", "--target", tt.target}, {"install", "../b", "--target", tt.target, "--force"}} {
					if out := b.run(t, args...); strings.Count(out, warning) != 1 {
						t.Errorf("%v: no\n%sin:\n%s", args, warning, out)
					}
					if got, _ := os.ReadFile(b.path(tt.config)); string(got) != mine {
						t.Errorf("%v: %s = %q", args, tt.config, got)
					}
					if recorded := b.recorded(t); slices.Contains(recorded, tt.config) || len(recorded) == 0 {
						t.Errorf("%v: the lock records %q", args, recorded)
					}
				}
			})
		}
	}
}

func TestBundleMCP_ConfigWithNoObjectOfServers(t *testing.T) {
	t.Parallel()
	for target, f := range map[string][2]string{
		"claude": {".mcp.json", "mcpServers"}, "copilot": {".github/mcp-config.json", "mcpServers"},
		"antigravity": {".agents/mcp_config.json", "mcpServers"}, "opencode": {"opencode.json", "mcp"},
	} {
		for _, content := range []string{"null", `{"` + f[1] + `": null, "own": 1}`, `{"` + f[1] + `": []}`, `{"` + f[1] + `": "x"}`} {
			t.Run(target+"/"+content, func(t *testing.T) {
				t.Parallel()
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":  "name: p\nversion: 1.0.0\n",
					"proj/" + f[0]:  content,
					"b/plugin.json": `{"name": "b", "version": "1.0.0"}`,
					"b/.mcp.json":   `{"mcpServers": {"srv": {"type": "stdio", "command": "echo"}}}`,
				})
				for _, args := range [][]string{{"install", "../b", "--target", target}, {"install", "../b", "--target", target, "--force"}} {
					if out := b.run(t, args...); !strings.Contains(out, " ! write mcp config for "+target+" failed: ") {
						t.Errorf("%v:\n%s", args, out)
					}
					if got := b.read(t, f[0]); got != content {
						t.Errorf("%v: %s = %q", args, f[0], got)
					}
				}
			})
		}
	}
}
