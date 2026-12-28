package main

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const (
	mcpWrittenLines = "|   +  s -> Claude, Codex (configured)\n + Configured 1 server\n"
	mcpUpdatedLines = "|   +  s -> Claude, Codex (updated)\n + Updated 1 server\n"
	mcpSameLines    = "|   + s (already configured)\n + All servers up to date\n"
	noChangesLine   = " i No changes -- install state already up to date in <DUR>.\n"
)

func mcpOutputKit(fields string, withPackage bool) map[string]string {
	files := map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n" +
		oneMCP("dependencies", "{name: s, registry: false, transport: stdio, command: run"+fields+"}")}
	if withPackage {
		files["proj/apm.yml"] += "  apm:\n    - ../dep\n"
		files["dep/apm.yml"] = "name: dep\nversion: 1.0.0\n"
		files["dep/.apm/agents/a.agent.md"] = "---\nname: a\ndescription: d\n---\nA\n"
	}
	return files
}

func wantOutput(t *testing.T, step, out string, want, not []string) {
	t.Helper()
	for _, line := range want {
		if !strings.Contains(out, line) {
			t.Errorf("%s: no %q in:\n%s", step, line, out)
		}
	}
	for _, line := range not {
		if strings.Contains(out, line) {
			t.Errorf("%s: %q in:\n%s", step, line, out)
		}
	}
}

func heldMCPConfigs() []string {
	if runtime.GOOS == "windows" {
		return []string{".mcp.json", ".codex/config.toml"}
	}
	return []string{".codex/config.toml"}
}

func TestWriteFailure_TheRerunSaysItWroteTheServer(t *testing.T) {
	t.Parallel()
	nothingWasDone := []string{"already configured", "up to date", "No changes"}
	cases := map[string]struct {
		command     string
		withPackage bool
		wrote, same []string
	}{
		"install":                      {"install", false, []string{mcpWrittenLines, " + Installed 1 MCP server in <DUR>.\n"}, []string{mcpSameLines, noChangesLine}},
		"install with a package":       {"install", true, []string{mcpWrittenLines, " + Installed 1 APM dependency and 1 MCP server in <DUR>.\n"}, []string{mcpSameLines, " + Installed 1 APM dependency in <DUR>.\n"}},
		"update":                       {"update", false, []string{mcpWrittenLines, " + " + serviceOnlyDone + "\n"}, []string{mcpSameLines, " + " + serviceOnlyDone + "\n"}},
		"update of a project with one": {"update", true, []string{"  - s -> claude, codex\n", " + Installed 1 dependency and 1 MCP server\n"}, []string{" i " + upToDate + "\n"}},
	}
	for name, c := range cases {
		for field, values := range map[string][2]string{"args": {", args: [one]", ", args: [two]"}, "env": {", env: {A: one}", ", env: {A: two}"}} {
			for _, held := range heldMCPConfigs() {
				t.Run(name+"/"+field+"/"+held, func(t *testing.T) {
					t.Parallel()
					b := newStaleBox(t, mcpOutputKit(values[0], c.withPackage))
					b.run(t, "install")
					b.write(t, mcpOutputKit(values[1], c.withPackage))
					release := holdUnwritable(t, b.path(held), true)
					for _, step := range []string{"first failure", "second failure"} {
						code, out := b.try(t, c.command)
						if code != 1 {
							t.Errorf("%s: exit %d", step, code)
						}
						wantOutput(t, step, out, []string{"\n  - " + held + ": "}, []string{"up to date", "No changes"})
					}
					release()
					before := b.read(t, held)
					wantOutput(t, "rerun", b.run(t, c.command), c.wrote, nothingWasDone)
					if after := b.read(t, held); after == before || !strings.Contains(after, "two") {
						t.Errorf("the rerun left %s", after)
					}
					wantOutput(t, "nothing to write", b.run(t, c.command), c.same, []string{"(configured)", "(updated)"})
				})
			}
		}
	}
}

func TestWriteFailure_TheRerunOfInstallMCPSaysItWroteTheServer(t *testing.T) {
	t.Parallel()
	for _, held := range heldMCPConfigs() {
		t.Run(held, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"})
			add := func(arg string) []string { return []string{"install", "--mcp", "s", "--force", "--", "run", arg} }
			b.run(t, add("one")...)
			release := holdUnwritable(t, b.path(held), true)
			for range 2 {
				code, out := b.try(t, add("two")...)
				if code != 1 {
					t.Errorf("exit %d", code)
				}
				wantOutput(t, "failure", out, []string{"\n  - " + held + ": "}, []string{"up to date"})
			}
			release()
			wantOutput(t, "rerun", b.run(t, add("two")...), []string{mcpWrittenLines}, []string{"already configured", "up to date"})
			wantOutput(t, "nothing to write", b.run(t, add("two")...), []string{mcpSameLines}, nil)
		})
	}
}

func TestInstall_SaysItPutBackAServerTheUserChanged(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		for name, change := range map[string]func(content string) string{
			"edited":  func(content string) string { return strings.ReplaceAll(content, "one", "mine") },
			"removed": func(string) string { return "{}\n" },
		} {
			t.Run(command+"/"+name, func(t *testing.T) {
				t.Parallel()
				b := newStaleBox(t, mcpOutputKit(", args: [one]", false))
				b.run(t, "install")
				b.write(t, map[string]string{"proj/.mcp.json": change(b.read(t, ".mcp.json"))})
				wantOutput(t, "after the change", b.run(t, command), []string{mcpWrittenLines}, []string{"already configured", "up to date"})
				wantOutput(t, "again", b.run(t, command), []string{mcpSameLines}, nil)
			})
		}
	}
}

func TestInstall_SaysTheRecordOfAServerChanged(t *testing.T) {
	configs := func(b staleBox) map[string]string {
		return map[string]string{"proj/.mcp.json": b.read(t, ".mcp.json"), "proj/.codex/config.toml": b.read(t, ".codex/config.toml")}
	}
	for name, fields := range map[string]string{"the files have it already": ", args: [two]", "no tool takes the field": ", args: [one], nosuch: 1"} {
		t.Run(name, func(t *testing.T) {
			b := newStaleBox(t, mcpOutputKit(", args: [one]", false))
			b.run(t, "install")
			b.write(t, mcpOutputKit(fields, false))
			files := configs(b)
			for f, content := range files {
				if strings.Contains(fields, "two") {
					files[f] = strings.ReplaceAll(content, "one", "two")
				}
			}
			b.write(t, files)
			lock := b.read(t, "apm.lock.yaml")
			_, out := b.try(t, "install")
			wantOutput(t, "install", out, []string{mcpUpdatedLines, " + Installed 1 MCP server in "}, []string{"already configured", "No changes"})
			if got := configs(b); !maps.Equal(got, files) {
				t.Errorf("the config files changed: %v", got)
			}
			if b.read(t, "apm.lock.yaml") == lock {
				t.Error("the lock did not change")
			}
			_, out = b.try(t, "install")
			wantOutput(t, "again", out, []string{mcpSameLines, "No changes"}, nil)
		})
	}
}

func TestWriteFailure_InstallMCPFromARegistryNamesTheCommandThatFinishesIt(t *testing.T) {
	srv := mcpRegistryServer(t, map[string]mockMCPServer{"acme/server": {Name: "acme/server", Remotes: []map[string]any{{"type": "streamable-http", "url": "https://a.example/mcp"}}}})
	for _, target := range []string{"", "codex"} {
		t.Run("target "+target, func(t *testing.T) {
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml":            "name: p\nversion: 1.0.0\ntargets: [codex, copilot]\n",
				"proj/.codex/config.toml": "model = \"m\"\n",
			})
			args, finish := []string{"install", "--mcp", "acme/server", "--registry", srv.URL}, []string{"install"}
			if target != "" {
				args, finish = append(args, "--target", target), append(finish, "--target", target)
			}
			release := holdUnwritable(t, b.path(".codex/config.toml"), true)
			code, out := b.try(t, args...)
			if code != 1 {
				t.Errorf("exit %d", code)
			}
			wantOutput(t, "failure", out, []string{"\n  - .codex/config.toml: ", "Fix the cause, then run 'apm-go " + strings.Join(finish, " ") + "'."}, []string{"same command"})
			release()
			if res := mustRunChild(t, filepath.Join(b.root, "proj"), filepath.Join(b.root, "home"), []string{"MCP_REGISTRY_ALLOW_HTTP=1"}, finish...); res.code != 0 {
				t.Errorf("%v: exit %d\n%s%s", finish, res.code, res.stdout, res.stderr)
			}
			if b.mcpServers(t, "codex")["acme/server"] == nil {
				data, _ := os.ReadFile(b.path(".codex/config.toml"))
				t.Errorf("codex did not get the server:\n%s", data)
			}
		})
	}
}
