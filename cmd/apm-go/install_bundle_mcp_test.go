package main

import (
	"strings"
	"testing"
)

func TestBundleMCP_DeclaredServerStaysAndComesBack(t *testing.T) {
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
