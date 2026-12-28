package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestMCPUserServer_ALargeNumberIsComparedExactly(t *testing.T) {
	t.Parallel()
	const users, declared = "9007199254740992", "9007199254740993"
	fields := map[string]string{"codex": "startup_timeout_ms", "copilot": "timeout"}
	for target, field := range fields {
		manifest := func(n string) map[string]string {
			return map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n" +
				oneMCP("dependencies", "{name: s, registry: false, transport: stdio, command: run, "+field+": "+n+"}")}
		}
		path := mcpUserFiles[target].path
		for _, command := range []string{"install", "update"} {
			t.Run(target+"/"+command, func(t *testing.T) {
				t.Parallel()
				from := newStaleBox(t, manifest(users))
				from.run(t, "install")
				config := from.read(t, path)
				if strings.Count(config, users) != 1 {
					t.Fatalf("no %s in:\n%s", users, config)
				}

				b := newStaleBox(t, manifest(declared))
				b.write(t, map[string]string{"proj/" + path: config})
				if out := b.run(t, command); !strings.Contains(out, mcpKeptLine(target, "s")) {
					t.Errorf("no warning:\n%s", out)
				}
				if got := b.read(t, path); got != config {
					t.Errorf("a server of the user's was changed:\n%s", got)
				}

				b.run(t, command, "--force")
				if got := b.read(t, path); !strings.Contains(got, declared) {
					t.Fatalf("--force left:\n%s", got)
				}
				b.write(t, map[string]string{"proj/" + path: config})
				wantOutput(t, "a server the lock records", b.run(t, "install"), []string{"(configured)"}, []string{"already configured", "up to date"})
				if got := b.read(t, path); !strings.Contains(got, declared) || strings.Contains(got, users) {
					t.Errorf("a server the lock records: %s", got)
				}
			})
		}
	}
}

func TestMCPUserServer_ATOMLFloatIsComparedExactly(t *testing.T) {
	t.Parallel()
	const float = "1000000000000000128.0"
	for declared, same := range map[string]bool{"1000000000000000100": false, "1000000000000000128": true} {
		t.Run(declared, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [codex]\n" +
					oneMCP("dependencies", "{name: s, registry: false, transport: stdio, command: run, startup_timeout_ms: "+declared+"}"),
				"proj/.codex/config.toml": "[mcp_servers.s]\ncommand = \"run\"\nargs = []\nstartup_timeout_ms = " + float + "\n\n[mcp_servers.s.env]\n",
			})
			before := b.read(t, ".codex/config.toml")
			if out := b.run(t, "install"); strings.Contains(out, mcpKeptLine("codex", "s")) == same {
				t.Errorf("same %v:\n%s", same, out)
			}
			if got := b.read(t, ".codex/config.toml"); !same && got != before {
				t.Errorf("a server of the user's was changed:\n%s", got)
			}
		})
	}
}

func TestInstall_TheSecondRunLeavesTheFloatsOfEveryTool(t *testing.T) {
	t.Parallel()
	const floats = "[0.1, 1.0, 1.0e+300, 1000000000000000128.0]"
	b := newStaleBox(t, map[string]string{"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude, codex, copilot, antigravity, opencode]\ndependencies:\n  mcp:\n" +
		"    - {name: l, registry: false, transport: stdio, command: run, timeout: 1.5, startup_timeout_ms: 1000000000000000128.0, tools: {t: {n: " + floats + "}}}\n" +
		"    - {name: r, registry: false, transport: http, url: \"https://a.example/mcp\", oauth: {n: " + floats + "}}\n"})
	b.run(t, "install")
	first := map[string]string{}
	for target, f := range mcpUserFiles {
		first[target] = b.read(t, f.path)
	}
	wantOutput(t, "the second install", b.run(t, "install"), []string{"already configured", "No changes"}, []string{"(configured)", "(updated)"})
	b.run(t, "update")
	for target, f := range mcpUserFiles {
		if got := b.read(t, f.path); got != first[target] {
			t.Errorf("%s:\n%s\nwant\n%s", f.path, got, first[target])
		}
	}
}

func TestMCPUserServer_NumbersOfAnotherServerStay(t *testing.T) {
	t.Parallel()
	const number = "9007199254740993"
	for target, f := range mcpUserFiles {
		if target == "codex" {
			continue
		}
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml":   "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n" + mcpDeclare("new"),
				"proj/" + f.path: fmt.Sprintf(`{"n": %s, "%s": {"mine": {"command": "c", "timeout": %s, "deep": [{"n": %s}]}}}`, number, f.top, number, number),
			})
			for _, args := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}, {"uninstall", "new"}} {
				b.run(t, args...)
				if got := b.read(t, f.path); strings.Count(got, number) != 3 {
					t.Errorf("%v changed a number of the user's:\n%s", args, got)
				}
			}
		})
	}
}
