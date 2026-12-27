package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
	"github.com/pelletier/go-toml/v2"
)

func (b staleBox) editServer(t *testing.T, target, name string, edit func(server map[string]any)) {
	t.Helper()
	f := mcpUserFiles[target]
	unmarshal, marshal := json.Unmarshal, json.Marshal
	if target == "codex" {
		unmarshal, marshal = toml.Unmarshal, toml.Marshal
	}
	doc := map[string]any{}
	if err := unmarshal([]byte(b.read(t, f.path)), &doc); err != nil {
		t.Fatal(err)
	}
	edit(doc[f.top].(map[string]any)[name].(map[string]any))
	data, err := marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	b.write(t, map[string]string{"proj/" + f.path: string(data)})
}

var mcpTimeoutField = map[string]string{
	"claude": "timeout", "codex": "tool_timeout_sec", "copilot": "timeout", "antigravity": "timeoutSeconds", "opencode": "timeout",
}

const (
	mcpStdioSrv  = "{name: srv, registry: false, transport: stdio, command: c%s}"
	mcpRemoteSrv = "{name: srv, registry: false, transport: http, url: 'https://a.example/mcp'%s}"
)

func TestMCPFields_FieldTheToolDoesNotTakeStaysTheUsers(t *testing.T) {
	for _, target := range deploy.MCPTargets() {
		for kind, entry := range map[string]string{"stdio": mcpStdioSrv, "remote": mcpRemoteSrv} {
			t.Run(target+"/"+kind, func(t *testing.T) {
				t.Parallel()
				other := map[string]string{"stdio": mcpRemoteSrv, "remote": mcpStdioSrv}[kind]
				manifest := func(entry, fields string) map[string]string {
					return map[string]string{"proj/apm.yml": fmt.Sprintf(mcpHead, target) + oneMCP("dependencies", fmt.Sprintf(entry, fields)) +
						"    - {name: gone, registry: false, transport: stdio, command: c}\n"}
				}
				timeout := mcpTimeoutField[target]
				declared := ", note: fromManifest, " + timeout + ": soon"
				mine := map[string]any{"note": "mine", timeout: 9.0}
				if kind == "remote" {
					declared += ", cwd: ./declared"
					mine["cwd"] = "./mine"
				}
				b := newStaleBox(t, manifest(entry, declared))
				b.run(t, "install")
				b.editServer(t, target, "srv", func(server map[string]any) { maps.Copy(server, mine) })
				check := func(step string) {
					t.Helper()
					server, _ := b.mcpServers(t, target)["srv"].(map[string]any)
					for name, want := range mine {
						if got := server[name]; !reflect.DeepEqual(got, want) {
							t.Errorf("%s: %s = %v, want the user's %v", step, name, got, want)
						}
					}
				}
				for _, args := range [][]string{{"install"}, {"update"}, {"install", "--force"}, {"install", "--frozen"}, {"uninstall", "gone"}} {
					if code, out := b.try(t, args...); code != 0 {
						t.Fatalf("%v: exit %d\n%s", args, code, out)
					}
					check(strings.Join(args, " "))
				}
				b.write(t, manifest(other, ", note: fromManifest, "+timeout+": soon"))
				b.run(t, "install")
				check("transport changed")
				b.write(t, manifest(other, ""))
				b.run(t, "install")
				check("fields no longer declared")
				if code, out := b.try(t, "install", "--mcp", "srv", "--force", "--", "c2"); code != 0 {
					t.Fatalf("install --mcp: exit %d\n%s", code, out)
				}
				check("install --mcp")
			})
		}
	}
}

func TestMCPFields_InstallMCPReplacesOnlyWhatTheToolTook(t *testing.T) {
	for _, target := range deploy.MCPTargets() {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			timeout := mcpTimeoutField[target]
			b := newStaleBox(t, map[string]string{"proj/apm.yml": fmt.Sprintf(mcpHead, target) +
				oneMCP("dependencies", fmt.Sprintf(mcpStdioSrv, ", note: fromManifest, "+timeout+": 5"))})
			b.run(t, "install")
			b.editServer(t, target, "srv", func(server map[string]any) { server["note"] = "mine" })
			if code, out := b.try(t, "install", "--mcp", "srv", "--force", "--", "c2"); code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			server := b.mcpServers(t, target)["srv"].(map[string]any)
			if _, there := server[timeout]; there || server["note"] != "mine" {
				t.Errorf("srv = %v, want no %s and the user's note", server, timeout)
			}
		})
	}
}

func TestMCPFields_BundleLeavesTheUsersField(t *testing.T) {
	for _, target := range deploy.MCPTargets() {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml":  fmt.Sprintf(mcpHead, target),
				"b/plugin.json": `{"name": "kit", "version": "1.0.0"}`,
				"b/agents/r.md": "---\nname: r\ndescription: d\n---\nx\n",
				"b/.mcp.json":   `{"mcpServers": {"srv": {"type": "stdio", "command": "c", "note": "fromBundle"}}}`,
			})
			b.run(t, "install", "../b")
			b.editServer(t, target, "srv", func(server map[string]any) { server["note"] = "mine" })
			for _, args := range [][]string{{"install", "../b"}, {"install", "../b", "--force"}} {
				b.run(t, args...)
				if got := b.mcpServers(t, target)["srv"].(map[string]any)["note"]; got != "mine" {
					t.Errorf("%v: note = %v, want the user's", args, got)
				}
			}
		})
	}
}
