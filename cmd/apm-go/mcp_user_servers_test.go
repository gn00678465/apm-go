package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	toml "github.com/pelletier/go-toml/v2"
)

type mcpUserFile struct{ path, top string }

var mcpUserFiles = map[string]mcpUserFile{
	"claude":      {".mcp.json", "mcpServers"},
	"codex":       {".codex/config.toml", "mcp_servers"},
	"copilot":     {".github/mcp-config.json", "mcpServers"},
	"antigravity": {".agents/mcp_config.json", "mcpServers"},
	"opencode":    {"opencode.json", "mcp"},
}

func mcpUserText(t *testing.T, target string, commands map[string]string) string {
	t.Helper()
	servers := map[string]any{}
	for name, command := range commands {
		if target == "opencode" {
			servers[name] = map[string]any{"type": "local", "command": []string{command}}
		} else {
			servers[name] = map[string]any{"command": command, "timeout": 7}
		}
	}
	doc := map[string]any{"theme": "dark", mcpUserFiles[target].top: servers}
	marshal := json.Marshal
	if target == "codex" {
		marshal = toml.Marshal
	}
	data, err := marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (b staleBox) mcpServers(t *testing.T, target string) map[string]any {
	t.Helper()
	f := mcpUserFiles[target]
	data, err := os.ReadFile(b.path(f.path))
	if os.IsNotExist(err) {
		return map[string]any{}
	}
	if err != nil {
		t.Fatal(err)
	}
	doc := map[string]any{}
	unmarshal := json.Unmarshal
	if target == "codex" {
		unmarshal = toml.Unmarshal
	}
	if err := unmarshal(data, &doc); err != nil {
		t.Fatalf("%v\n%s", err, data)
	}
	servers, _ := doc[f.top].(map[string]any)
	return servers
}

func mcpDeclare(names ...string) string {
	out := "dependencies:\n  mcp:\n"
	for _, name := range names {
		out += "    - {name: " + name + ", registry: false, transport: stdio, command: declared}\n"
	}
	return out
}

func mcpKeptLine(target, name string) string {
	return fmt.Sprintf(" ! keeping MCP server %q in %s: a server with other content is there; run again with --force to overwrite it\n", name, mcpUserFiles[target].path)
}

func TestMCPUserServer_KeptWithoutForce(t *testing.T) {
	t.Parallel()
	for target, f := range mcpUserFiles {
		for _, from := range []string{"project", "dependency"} {
			t.Run(target+"/"+from, func(t *testing.T) {
				t.Parallel()
				head := "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n"
				files := map[string]string{"proj/apm.yml": head + mcpDeclare("db", "new")}
				if from == "dependency" {
					files["proj/apm.yml"] = head + "dependencies:\n  apm: [../dep]\n"
					files["dep/apm.yml"] = "name: dep\nversion: 1.0.0\n" + mcpDeclare("db", "new")
				}
				files["proj/"+f.path] = mcpUserText(t, target, map[string]string{"db": "my-cmd", "mine": "my-other"})
				b := newStaleBox(t, files)
				mine := b.mcpServers(t, target)
				check := func(step string, wantNew bool) {
					t.Helper()
					got := b.mcpServers(t, target)
					if !reflect.DeepEqual(got["db"], mine["db"]) || !reflect.DeepEqual(got["mine"], mine["mine"]) {
						t.Errorf("%s changed a server of the user's: %v", step, got)
					}
					if _, ok := got["new"]; ok != wantNew {
						t.Errorf("%s: new server there = %v, want %v", step, ok, wantNew)
					}
				}
				for _, args := range [][]string{{"install"}, {"install"}, {"update"}} {
					if out := b.run(t, args...); strings.Count(out, mcpKeptLine(target, "db")) != 1 {
						t.Errorf("%v: want one line about db:\n%s", args, out)
					}
					check(args[0], true)
					lock := b.lock(t)
					if got := lock.MCPTargetServers[target]; !slices.Equal(got, []string{"new"}) || !slices.Equal(lock.MCPServers, []string{"new"}) {
						t.Errorf("%v: the lock records %q for %s and %q", args, got, target, lock.MCPServers)
					}
				}
				b.run(t, "install", "--frozen")
				check("install --frozen", true)
				if from == "dependency" {
					b.run(t, "uninstall", "../dep")
				} else {
					b.run(t, "uninstall", "new")
					out := b.run(t, "uninstall", "db")
					if want := fmt.Sprintf(" ! keeping MCP server \"db\" in %s: apm.lock.yaml does not record that apm-go wrote it there\n", f.path); !strings.Contains(out, want) {
						t.Errorf("uninstall db does not say it is kept:\n%s", out)
					}
				}
				check("uninstall", false)
			})
		}
	}
}

func TestMCPUserServer_ForceAndSameContent(t *testing.T) {
	t.Parallel()
	for target, f := range mcpUserFiles {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			manifest := map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n" + mcpDeclare("db")}
			clean := newStaleBox(t, manifest)
			clean.run(t, "install")
			want, text := clean.mcpServers(t, target), clean.read(t, f.path)
			for _, args := range [][]string{{"install", "--force"}, {"update", "--force"}, {"install"}} {
				b := newStaleBox(t, manifest)
				user := text
				if len(args) > 1 {
					user = mcpUserText(t, target, map[string]string{"db": "my-cmd"})
				}
				b.write(t, map[string]string{"proj/" + f.path: user})
				if out := b.run(t, args...); strings.Contains(out, "keeping") {
					t.Errorf("%v keeps something:\n%s", args, out)
				}
				got, _ := b.mcpServers(t, target)["db"].(map[string]any)
				delete(got, "timeout")
				if !reflect.DeepEqual(got, want["db"]) {
					t.Errorf("%v: db = %v, want %v", args, got, want["db"])
				}
				if got := b.lock(t).MCPTargetServers[target]; !slices.Equal(got, []string{"db"}) {
					t.Errorf("%v: the lock records %q", args, got)
				}
				b.run(t, "install", "--frozen")
				b.run(t, "uninstall", "db")
				if got := b.mcpServers(t, target); len(got) != 0 {
					t.Errorf("%v, then uninstall leaves %v", args, got)
				}
			}
		})
	}
}

func TestMCPUserServer_InstallMCP(t *testing.T) {
	t.Parallel()
	for target, f := range mcpUserFiles {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml":   "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n",
				"proj/" + f.path: mcpUserText(t, target, map[string]string{"db": "my-cmd"}),
			})
			mine := b.mcpServers(t, target)
			if out := b.run(t, "install", "--mcp", "db", "--", "declared"); strings.Count(out, mcpKeptLine(target, "db")) != 1 {
				t.Errorf("no line about db:\n%s", out)
			}
			if got := b.mcpServers(t, target); !reflect.DeepEqual(got, mine) {
				t.Errorf("install --mcp changed %v to %v", mine, got)
			}
			if _, err := os.Stat(b.path("apm.lock.yaml")); !os.IsNotExist(err) {
				t.Errorf("a lock was written: %v", err)
			}
			if out := b.run(t, "install", "--mcp", "db", "--force", "--", "declared"); strings.Contains(out, "keeping") {
				t.Errorf("--force keeps db:\n%s", out)
			}
			if got := b.mcpServers(t, target); reflect.DeepEqual(got, mine) {
				t.Errorf("--force wrote nothing: %v", got)
			}
			if got := b.lock(t).MCPTargetServers[target]; !slices.Equal(got, []string{"db"}) {
				t.Errorf("the lock records %q", got)
			}
		})
	}
}

func TestMCPUserServer_UnreadableConfigIsNeverWritten(t *testing.T) {
	t.Parallel()
	for target, f := range mcpUserFiles {
		broken := map[string]string{"list": `{"` + f.top + `": ["x"]}`, "null": `{"` + f.top + `": null}`, "null document": "null", "no JSON": "{bad"}
		if target == "codex" {
			broken = map[string]string{"list": "mcp_servers = [\"x\"]\n", "no TOML": "[mcp_servers\n"}
		}
		for kind, text := range broken {
			t.Run(target+"/"+kind, func(t *testing.T) {
				t.Parallel()
				b := newStaleBox(t, map[string]string{
					"proj/apm.yml":   "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n" + mcpDeclare("db"),
					"proj/" + f.path: text,
				})
				for _, args := range [][]string{{"install"}, {"install", "--force"}, {"update", "--force"}, {"install", "--mcp", "two", "--force", "--", "x"}} {
					if out := filepath.ToSlash(b.run(t, args...)); !strings.Contains(out, " ! write mcp config for "+target+" failed: existing "+f.path) {
						t.Errorf("%v: no warning:\n%s", args, out)
					}
					if got := b.read(t, f.path); got != text {
						t.Errorf("%v changed %s to %q", args, f.path, got)
					}
				}
			})
		}
	}
}

func TestMCPUserServer_KeptOnOneTargetOnly(t *testing.T) {
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":            "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n" + mcpDeclare("db", "new"),
		"proj/.codex/config.toml": mcpUserText(t, "codex", map[string]string{"db": "my-cmd"}),
	})
	mine := b.mcpServers(t, "codex")["db"]
	b.run(t, "install")
	if got := b.lock(t).MCPTargetServers; !reflect.DeepEqual(got, map[string][]string{"claude": {"db", "new"}, "codex": {"new"}}) {
		t.Errorf("the lock records %v", got)
	}
	b.write(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n" + mcpDeclare("new")})
	if out := b.run(t, "install"); strings.Count(out, "Removed stale MCP server 'db'") != 1 {
		t.Errorf("want db removed from .mcp.json alone:\n%s", out)
	}
	if got := b.mcpServers(t, "codex")["db"]; !reflect.DeepEqual(got, mine) {
		t.Errorf("the user's db is %v, want %v", got, mine)
	}
	if got := b.mcpServers(t, "claude"); len(got) != 1 {
		t.Errorf(".mcp.json has %v", got)
	}
}

func TestMCPUserServer_ServerTheTargetRefuses(t *testing.T) {
	t.Parallel()
	for _, target := range []string{"codex", "antigravity"} {
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml":                      "name: p\nversion: 1.0.0\ntargets: [" + target + "]\ndependencies:\n  mcp:\n    - {name: db, registry: false, transport: sse, url: 'https://a.example/sse'}\n",
			"proj/" + mcpUserFiles[target].path: mcpUserText(t, target, map[string]string{"db": "my-cmd"}),
		})
		mine := b.mcpServers(t, target)
		for _, args := range [][]string{{"install"}, {"install", "--force"}, {"update"}, {"install", "--mcp", "db", "--force", "--transport", "sse", "--url", "https://b.example/sse"}} {
			b.run(t, args...)
			if got := b.mcpServers(t, target); !reflect.DeepEqual(got, mine) {
				t.Errorf("%s: %v changed %v to %v", target, args, mine, got)
			}
		}
	}
}

func TestMCPUserServer_RecordSurvivesAFileThatCannotBeRead(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("db")})
	b.run(t, "install")
	good := b.read(t, ".mcp.json")
	b.write(t, map[string]string{"proj/.mcp.json": "{bad"})
	b.run(t, "install")
	b.write(t, map[string]string{
		"proj/.mcp.json": strings.Replace(good, "declared", "older", 1),
		"proj/apm.yml":   "name: p\nversion: 1.0.0\ntargets: [claude]\n" + mcpDeclare("db"),
	})
	if out := b.run(t, "install"); strings.Contains(out, "keeping") || b.read(t, ".mcp.json") != good {
		t.Errorf("apm-go no longer takes its server as its own:\n%s\n%s", out, b.read(t, ".mcp.json"))
	}
	if _, err := os.Stat(filepath.Join(b.root, "proj", ".claude")); err != nil {
		t.Error(err)
	}
}
