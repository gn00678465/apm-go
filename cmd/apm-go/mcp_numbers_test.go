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
