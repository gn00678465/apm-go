package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const mcpHead = "name: p\nversion: 1.0.0\ntargets: [%s]\n"

func oneMCP(section, entry string) string {
	return section + ":\n  mcp:\n    - " + entry + "\n"
}

func TestMCPFields_WrongTypeIsRefusedBeforeAnyWrite(t *testing.T) {
	t.Parallel()
	const stdio = "{name: srv, registry: false, transport: stdio, command: c, "
	const remote = "{name: srv, registry: false, transport: http, url: 'https://a.example/mcp', "
	cases := map[string]string{
		stdio + "args: a b}":            `MCP server "srv": 'args' must be a list, not a string`,
		stdio + "args: 5}":              `MCP server "srv": 'args' must be a list, not a number`,
		stdio + "args: {a: b}}":         `MCP server "srv": 'args' must be a list, not a mapping`,
		stdio + "args: [a, [b]]}":       `MCP server "srv": 'args' item 2 must be a string, not a list`,
		stdio + "env: [A=b]}":           `MCP server "srv": 'env' must be a mapping, not a list`,
		stdio + "env: {A: [b]}}":        `MCP server "srv": 'env' value of "A" must be a string, not a list`,
		stdio + "cwd: 5}":               `MCP server "srv": 'cwd' must be a string, not a number`,
		stdio + "cwd: ../x}":            `MCP server "srv": 'cwd' must not contain a '..' part`,
		stdio + "extra: x}":             `MCP server "srv": 'extra' must be a mapping, not a string`,
		remote + "headers: 'A: b'}":     `MCP server "srv": 'headers' must be a mapping, not a string`,
		"{name: io.example/a, args: x}": `MCP server "io.example/a": 'args' must be a list, not a string`,
	}
	refused := func(t *testing.T, b staleBox, want string, args ...string) {
		t.Helper()
		before := b.files(t)
		code, out := b.try(t, args...)
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("%v: exit %d, want 1 and %q\n%s", args, code, want, out)
		}
		if after := b.files(t); !slices.Equal(after, before) {
			t.Errorf("%v wrote files: %q, before %q", args, after, before)
		}
	}
	head := fmt.Sprintf(mcpHead, "claude, codex")
	for entry, want := range cases {
		t.Run(want, func(t *testing.T) {
			t.Parallel()
			refused(t, newStaleBox(t, map[string]string{"proj/apm.yml": head + oneMCP("dependencies", entry)}), want, "install")
		})
	}
	bad, want := stdio+"args: a b}", `MCP server "srv": 'args' must be a list, not a string`
	t.Run("every command", func(t *testing.T) {
		t.Parallel()
		b := newStaleBox(t, map[string]string{"proj/apm.yml": head + oneMCP("devDependencies", bad)})
		for _, args := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"update", "--dry-run"}, {"install", "--mcp", "x", "--", "run"}} {
			refused(t, b, want, args...)
		}
	})
	t.Run("a dependency", func(t *testing.T) {
		t.Parallel()
		b := newStaleBox(t, map[string]string{
			"proj/apm.yml": head + "dependencies:\n  apm: [../dep]\n",
			"dep/apm.yml":  "name: dep\nversion: 1.0.0\n" + oneMCP("dependencies", bad),
		})
		refused(t, b, want, "install")
	})
}

const mcpManyFields = `dependencies:
  mcp:
    - name: local
      registry: false
      transport: stdio
      command: c
      args: [a]
      version: 1.2
      package: npm
      tools: [t1]
      cwd: ./x
      timeout: 5
      alwaysLoad: true
      oauth: {clientId: abc}
      startup_timeout_sec: 1.5
      enabled_tools: [b, a]
      enabledTools: [c]
      timeoutSeconds: 9
      note: text
    - name: web
      registry: false
      transport: http
      url: https://a.example/mcp
      tools: {t1: {eager: true}}
      cwd: ./x
      timeout: soon
      headersHelper: h
      oauth: {clientId: abc, z: 1, a: null}
      oauthScopes: [s]
      serverUrl: https://b.example/mcp
`

func mcpFieldLine(target, server, kind, fields string) string {
	return fmt.Sprintf(" ! mcp %q: %s does not take these fields for a %s server, so they are not in %s: %s\n", server, target, kind, mcpUserFiles[target].path, fields)
}

func TestMCPFields_EachTargetGetsWhatItsToolReads(t *testing.T) {
	t.Parallel()
	const alias = "serverUrl (declare it as url)"
	want := map[string]struct {
		local, web map[string]any
		lines      []string
	}{
		"claude": {
			map[string]any{"timeout": 5.0, "alwaysLoad": true},
			map[string]any{"headersHelper": "h", "oauth": map[string]any{"clientId": "abc", "z": 1.0, "a": nil}},
			[]string{
				mcpFieldLine("claude", "local", "stdio", "package, tools, cwd, oauth, startup_timeout_sec, enabled_tools, enabledTools, timeoutSeconds, note"),
				mcpFieldLine("claude", "web", "remote", "tools, cwd, timeout (a number, not a string), oauthScopes, "+alias),
			},
		},
		"codex": {
			map[string]any{"cwd": "./x", "startup_timeout_sec": 1.5, "enabled_tools": []any{"b", "a"}},
			map[string]any{"tools": map[string]any{"t1": map[string]any{"eager": true}}},
			[]string{
				mcpFieldLine("codex", "local", "stdio", "package, tools (a mapping, not a list), timeout, alwaysLoad, oauth, enabledTools, timeoutSeconds, note"),
				mcpFieldLine("codex", "web", "remote", "cwd, timeout, headersHelper, oauth (TOML has no null), oauthScopes, "+alias),
			},
		},
		"copilot": {
			map[string]any{"cwd": "./x", "tools": []any{"t1"}, "timeout": 5.0},
			map[string]any{"oauthScopes": []any{"s"}},
			[]string{
				mcpFieldLine("copilot", "local", "stdio", "package, alwaysLoad, oauth, startup_timeout_sec, enabled_tools, enabledTools, timeoutSeconds, note"),
				mcpFieldLine("copilot", "web", "remote", "tools (a list, not a mapping), cwd, timeout (a number, not a string), headersHelper, oauth, "+alias),
			},
		},
		"antigravity": {
			map[string]any{"cwd": "./x", "enabledTools": []any{"c"}, "timeoutSeconds": 9.0},
			map[string]any{"tools": map[string]any{"t1": map[string]any{"eager": true}}, "oauth": map[string]any{"clientId": "abc", "z": 1.0, "a": nil}},
			[]string{
				mcpFieldLine("antigravity", "local", "stdio", "package, tools (a mapping, not a list), timeout, alwaysLoad, oauth, startup_timeout_sec, enabled_tools, note"),
				mcpFieldLine("antigravity", "web", "remote", "cwd, timeout, headersHelper, oauthScopes, "+alias),
			},
		},
		"opencode": {
			map[string]any{"cwd": "./x", "timeout": 5.0},
			map[string]any{"oauth": map[string]any{"clientId": "abc", "z": 1.0, "a": nil}},
			[]string{
				mcpFieldLine("opencode", "local", "stdio", "package, tools, alwaysLoad, oauth, startup_timeout_sec, enabled_tools, enabledTools, timeoutSeconds, note"),
				mcpFieldLine("opencode", "web", "remote", "tools, cwd, timeout (a number, not a string), headersHelper, oauthScopes, "+alias),
			},
		},
	}
	modeled := []string{"type", "command", "args", "env", "url", "serverUrl", "headers", "enabled"}
	for target, w := range want {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			head := fmt.Sprintf(mcpHead, target)
			b := newStaleBox(t, map[string]string{"proj/apm.yml": head + mcpManyFields})
			check := func(step, out string) {
				t.Helper()
				for _, line := range w.lines {
					if strings.Count(out, line) != 1 {
						t.Errorf("%s: want the line once: %s", step, line)
					}
				}
				if n := strings.Count(out, "does not take these fields"); n != len(w.lines) {
					t.Errorf("%s: %d lines about fields, want %d\n%s", step, n, len(w.lines), out)
				}
				for name, fields := range map[string]map[string]any{"local": w.local, "web": w.web} {
					got := map[string]any{}
					server, _ := b.mcpServers(t, target)[name].(map[string]any)
					for k, v := range server {
						if !slices.Contains(modeled, k) {
							got[k] = v
						}
					}
					if len(server) == 0 || !reflect.DeepEqual(got, fields) {
						t.Errorf("%s: %s of %s = %v, want %v", step, name, target, got, fields)
					}
				}
			}
			check("install", b.run(t, "install"))
			lock := b.read(t, "apm.lock.yaml")
			wantLock := "    package: npm\n    tools:\n    - t1\n    command: c\n    cwd: ./x\n    timeout: 5\n    alwaysLoad: true\n    oauth:\n      clientId: abc\n    startup_timeout_sec: 1.5\n"
			if !strings.Contains(lock, wantLock) {
				t.Errorf("mcp_configs has not\n%s\nin\n%s", wantLock, lock)
			}
			text := b.read(t, mcpUserFiles[target].path)
			again := b.run(t, "install")
			check("install again", again)
			if !strings.Contains(again, "All servers up to date") || b.read(t, "apm.lock.yaml") != lock || b.read(t, mcpUserFiles[target].path) != text {
				t.Errorf("the second install changed something\n%s", again)
			}
			b.run(t, "install", "--frozen")
			check("update", b.run(t, "update"))

			b.write(t, map[string]string{"proj/apm.yml": head + oneMCP("dependencies", "{name: local, registry: false, transport: stdio, command: c, args: [a]}")})
			b.run(t, "install")
			for k := range b.mcpServers(t, target)["local"].(map[string]any) {
				if !slices.Contains(modeled, k) {
					t.Errorf("%s stays in %s after apm.yml no longer declares it", k, mcpUserFiles[target].path)
				}
			}
			if out := b.run(t, "install"); strings.Contains(out, "does not take") {
				t.Errorf("a warning with nothing to warn about\n%s", out)
			}
		})
	}
}

func TestMCPFields_FieldTheUserAddedStays(t *testing.T) {
	t.Parallel()
	head := fmt.Sprintf(mcpHead, "claude") + oneMCP("dependencies", "{name: s, registry: false, transport: stdio, command: c}")
	b := newStaleBox(t, map[string]string{"proj/apm.yml": head})
	b.run(t, "install")
	b.write(t, map[string]string{"proj/.mcp.json": strings.Replace(b.read(t, ".mcp.json"), `"type"`, `"timeout": 9, "type"`, 1)})
	b.run(t, "install")
	if got := b.mcpServers(t, "claude")["s"].(map[string]any)["timeout"]; got != 9.0 {
		t.Errorf("timeout = %v, want the user's 9", got)
	}
}

func TestMCPFields_TypeOfAFieldIsAChange(t *testing.T) {
	t.Parallel()
	entry := func(v string) string {
		return fmt.Sprintf(mcpHead, "claude") + oneMCP("dependencies", "{name: s, registry: false, type: stdio, command: c, timeout: "+v+"}")
	}
	b := newStaleBox(t, map[string]string{"proj/apm.yml": entry("5")})
	b.run(t, "install")
	b.write(t, map[string]string{"proj/apm.yml": entry("'5'")})
	b.run(t, "install")
	if lock := b.read(t, "apm.lock.yaml"); !strings.Contains(lock, "timeout: '5'") {
		t.Errorf("the lock keeps the number\n%s", lock)
	}
	if _, there := b.mcpServers(t, "claude")["s"].(map[string]any)["timeout"]; there {
		t.Error("a timeout that is no number is in .mcp.json")
	}
}

func TestMCPFields_Registry(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		server := map[string]any{"server": map[string]any{"name": "io.example/demo", "version": "1.0.0",
			"remotes": []any{map[string]any{"type": "streamable-http", "url": "https://demo.example/mcp"}}}}
		if strings.HasSuffix(r.URL.Path, "/servers") {
			server = map[string]any{"servers": []any{server}}
		}
		_ = json.NewEncoder(w).Encode(server)
	}))
	t.Cleanup(srv.Close)
	b := newStaleBox(t, map[string]string{"proj/apm.yml": fmt.Sprintf(mcpHead, "claude") +
		oneMCP("dependencies", "{name: io.example/demo, headers: {X-Key: v}, timeout: 5, args: [a], note: n}")})
	env := []string{"MCP_REGISTRY_URL=" + srv.URL, "MCP_REGISTRY_ALLOW_HTTP=1"}
	res := mustRunChild(t, b.path("."), filepath.Join(b.root, "home"), env, "install")
	out := res.stdout + res.stderr
	want := map[string]any{"type": "http", "url": "https://demo.example/mcp", "headers": map[string]any{"X-Key": "v"}, "timeout": 5.0}
	if got := b.mcpServers(t, "claude")["io.example/demo"]; res.code != 0 || !reflect.DeepEqual(got, want) {
		t.Errorf("exit %d, server %v, want %v\n%s", res.code, got, want, out)
	}
	for _, line := range []string{
		mcpFieldLine("claude", "io.example/demo", "remote", "note"),
		" ! mcp \"io.example/demo\": args not used: the MCP registry gives the server, and apm-go configures its remote endpoint; declare the server with registry: false to use them\n",
	} {
		if strings.Count(out, line) != 1 {
			t.Errorf("want once: %s\n%s", line, out)
		}
	}
}

func TestMCPFields_Bundle(t *testing.T) {
	files := func(servers string) map[string]string {
		return map[string]string{
			"proj/apm.yml":  fmt.Sprintf(mcpHead, "claude"),
			"b/plugin.json": `{"name": "kit", "version": "1.0.0"}`,
			"b/agents/r.md": "---\nname: r\ndescription: d\n---\nx\n",
			"b/.mcp.json":   `{"mcpServers": ` + servers + `}`,
		}
	}
	b := newStaleBox(t, files(`{"ok": {"type": "stdio", "command": "c", "timeout": 5, "note": {"b": 1, "a": 2}}, "bad": {"type": "stdio", "command": "c", "args": "a b"}}`))
	out := b.run(t, "install", "../b")
	if got := b.mcpServers(t, "claude")["ok"]; !reflect.DeepEqual(got, map[string]any{"type": "stdio", "command": "c", "args": []any{}, "timeout": 5.0}) {
		t.Errorf("ok = %v", got)
	}
	if b.mcpServers(t, "claude")["bad"] != nil {
		t.Error("a server with a string for args was written")
	}
	for _, line := range []string{
		mcpFieldLine("claude", "ok", "stdio", "note"),
		` ! bundle mcp server "bad": MCP server "bad": 'args' must be a list, not a string; skipped`,
	} {
		if strings.Count(out, line) != 1 {
			t.Errorf("want once: %s\n%s", line, out)
		}
	}
}
