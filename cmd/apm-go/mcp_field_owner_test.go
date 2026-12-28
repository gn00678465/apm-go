package main

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"reflect"
	"runtime"
	"slices"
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

func (b staleBox) mcpState(t *testing.T) map[string]any {
	t.Helper()
	state := map[string]any{}
	for _, target := range deploy.MCPTargets() {
		state[target] = b.mcpServers(t, target)
	}
	_, lock, found := strings.Cut(b.read(t, "apm.lock.yaml"), "mcp_servers:")
	if !found {
		t.Fatal("the lock records no server")
	}
	state["lock"] = lock
	return state
}

var mcpTimeoutField = map[string]string{
	"claude": "timeout", "codex": "tool_timeout_sec", "copilot": "timeout", "antigravity": "timeoutSeconds", "opencode": "timeout",
}

const (
	mcpStdioSrv  = "{name: srv, registry: false, transport: stdio, command: c%s}"
	mcpRemoteSrv = "{name: srv, registry: false, transport: http, url: 'https://a.example/mcp'%s}"
)

func TestMCPFields_FieldTheToolDoesNotTakeStaysTheUsers(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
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

var mcpFieldChanges = map[string][2]string{
	"dropped": {
		fmt.Sprintf(mcpStdioSrv, ", timeout: 5, timeoutSeconds: 5, tool_timeout_sec: 5"),
		fmt.Sprintf(mcpStdioSrv, ", alwaysLoad: true"),
	},
	"no longer taken": {
		fmt.Sprintf(mcpStdioSrv, ", timeout: 5, timeoutSeconds: 5, tool_timeout_sec: 5, tools: [a]"),
		fmt.Sprintf(mcpStdioSrv, ", timeout: soon, timeoutSeconds: soon, tool_timeout_sec: soon, tools: {a: {}}"),
	},
	"remote to stdio": {
		fmt.Sprintf(mcpRemoteSrv, ", headersHelper: h, http_headers_helper: h, oauthClientId: i, oauth: {}"),
		fmt.Sprintf(mcpStdioSrv, ", headersHelper: h, http_headers_helper: h, oauthClientId: i, oauth: {}"),
	},
	"stdio to remote": {
		fmt.Sprintf(mcpStdioSrv, ", cwd: ./x, env_vars: [A]"),
		fmt.Sprintf(mcpRemoteSrv, ", cwd: ./x, env_vars: [A]"),
	},
}

func mcpFieldKit(entry string) map[string]string {
	return map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: " + writeFailTargets + "\n" + oneMCP("dependencies", entry)}
}

func TestWriteFailure_OldMCPFieldsGoOnTheRerun(t *testing.T) {
	t.Parallel()
	for change, entries := range mcpFieldChanges {
		for i, held := range deploy.MCPTargets() {
			if runtime.GOOS != "windows" && slices.Contains([]string{"claude", "opencode"}, held) {
				continue
			}
			t.Run(change+"/"+held, func(t *testing.T) {
				t.Parallel()
				command := []string{"install", "update"}[i%2]
				fresh := newStaleBox(t, mcpFieldKit(entries[1]))
				fresh.run(t, "install")
				b := newStaleBox(t, mcpFieldKit(entries[0]))
				b.run(t, "install")
				b.write(t, mcpFieldKit(entries[1]))
				release := holdUnwritable(t, b.path(mcpUserFiles[held].path), true)
				for range 2 {
					if code, out := b.try(t, command); code != 1 || !strings.Contains(out, "\n  - "+mcpUserFiles[held].path+": ") {
						t.Fatalf("%s: exit %d\n%s", command, code, out)
					}
				}
				release()
				b.run(t, command)
				if got, want := b.mcpState(t), fresh.mcpState(t); !reflect.DeepEqual(got, want) {
					t.Errorf("after the rerun:\n%v\na new install:\n%v", got, want)
				}
			})
		}
	}
}

func TestMCPFields_InstallMCPForOneTargetKeepsTheRecordOfTheOthers(t *testing.T) {
	t.Parallel()
	declared := ", timeout: 5, timeoutSeconds: 5, tool_timeout_sec: 5"
	for _, target := range deploy.MCPTargets() {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			add := []string{"install", "--mcp", "srv", "--force", "--target", target, "--", "c2"}
			fresh := newStaleBox(t, mcpFieldKit(fmt.Sprintf(mcpStdioSrv, "")))
			if code, out := fresh.try(t, add...); code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			if err := os.Remove(fresh.path("apm.lock.yaml")); err != nil {
				t.Fatal(err)
			}
			for _, f := range mcpUserFiles {
				_ = os.Remove(fresh.path(f.path))
			}
			fresh.run(t, "install")

			b := newStaleBox(t, mcpFieldKit(fmt.Sprintf(mcpStdioSrv, declared)))
			b.run(t, "install")
			if code, out := b.try(t, add...); code != 0 {
				t.Fatalf("exit %d\n%s", code, out)
			}
			b.run(t, "install")
			if got, want := b.mcpState(t), fresh.mcpState(t); !reflect.DeepEqual(got, want) {
				t.Errorf("after install:\n%v\na new install:\n%v", got, want)
			}
		})
	}
}

func TestUpdateDryRun_OnlyMCPNamesTheFileItCannotWrite(t *testing.T) {
	t.Parallel()
	const line = " i [dry-run] would reconcile MCP/LSP configuration; no files written\n"
	for _, target := range deploy.MCPTargets() {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			head, file := fmt.Sprintf(mcpHead, target), mcpUserFiles[target].path
			two := oneMCP("dependencies", fmt.Sprintf(mcpStdioSrv, "")) + "    - {name: b, registry: false, transport: stdio, command: c}\n"
			for name, after := range map[string]string{
				"changed": oneMCP("dependencies", fmt.Sprintf(mcpStdioSrv, ", args: [changed]")),
				"removed": oneMCP("dependencies", fmt.Sprintf(mcpStdioSrv, "")),
			} {
				b := newStaleBox(t, map[string]string{"proj/apm.yml": head + two})
				b.run(t, "install")
				release := holdUnwritable(t, b.path(file), true)
				if out := b.run(t, "update", "--dry-run"); out != line {
					t.Errorf("%s: nothing to write: %q, want %q", name, out, line)
				}
				b.write(t, map[string]string{"proj/apm.yml": head + after})
				before := b.deployedTree(t)
				code, out := b.try(t, "update", "--dry-run")
				if code != 1 || !strings.Contains(out, line) || !strings.Contains(out, " "+file+": ") {
					t.Errorf("%s: exit %d, want 1, the line and %s\n%s", name, code, file, out)
				}
				if !maps.Equal(b.deployedTree(t), before) {
					t.Errorf("%s: update --dry-run changed the project", name)
				}
				if code, out := b.try(t, "update"); code != 1 || !strings.Contains(out, " "+file+": ") {
					t.Errorf("%s: update: exit %d, want 1 and %s\n%s", name, code, file, out)
				}
				release()
				if out := b.run(t, "update", "--dry-run"); out != line {
					t.Errorf("%s: writable again: %q, want %q", name, out, line)
				}
			}
		})
	}
}

func TestMCPFields_AValueLeftEmptyIsNotDeclared(t *testing.T) {
	t.Parallel()
	for _, empty := range []string{"", " null", " ~"} {
		for kind, entry := range map[string]string{"stdio": "transport: stdio\n      command: c\n", "remote": "transport: http\n      url: https://a.example/mcp\n"} {
			t.Run(kind+empty, func(t *testing.T) {
				t.Parallel()
				head := "name: p\nversion: 1.0.0\ntargets: " + writeFailTargets + "\ndependencies:\n  mcp:\n    - name: srv\n      registry: false\n      " + entry
				plain := newStaleBox(t, map[string]string{"proj/apm.yml": head})
				want := plain.run(t, "install")
				fields := ""
				for _, name := range []string{"args", "env", "headers", "extra", "cwd", "timeout", "oauth", "tools", "note"} {
					fields += "      " + name + ":" + empty + "\n"
				}
				b := newStaleBox(t, map[string]string{"proj/apm.yml": head + fields})
				if got := b.run(t, "install"); got != want {
					t.Errorf("output %q, want %q", got, want)
				}
				if got, want := b.mcpState(t), plain.mcpState(t); !reflect.DeepEqual(got, want) {
					t.Errorf("got %v, want %v", got, want)
				}
			})
		}
	}
}

func TestWriteFailure_TargetThatCameBackLosesTheOldMCPFields(t *testing.T) {
	t.Parallel()
	kit := func(targets, entry string) map[string]string {
		return map[string]string{"proj/apm.yml": fmt.Sprintf(mcpHead, targets) + oneMCP("dependencies", entry)}
	}
	entries := mcpFieldChanges["dropped"]
	fresh := newStaleBox(t, kit("codex, copilot", entries[1]))
	fresh.run(t, "install")
	b := newStaleBox(t, kit("codex, copilot", entries[0]))
	b.run(t, "install")
	b.write(t, kit("copilot", entries[1]))
	release := holdUnwritable(t, b.path(".codex/config.toml"), true)
	if code, out := b.try(t, "install"); code != 1 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	release()
	b.write(t, kit("codex, copilot", entries[1]))
	b.run(t, "install")
	if got, want := b.mcpState(t), fresh.mcpState(t); !reflect.DeepEqual(got, want) {
		t.Errorf("after the rerun:\n%v\na new install:\n%v", got, want)
	}
}
