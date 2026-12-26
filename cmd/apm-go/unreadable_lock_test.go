package main

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"
)

const readableLock = "lockfile_version: '1'\ndependencies: []\n"

func unreadableLocks() map[string]struct {
	spoil  func(b packBox)
	reason string
} {
	return map[string]struct {
		spoil  func(b packBox)
		reason string
	}{
		"not YAML":    {func(b packBox) { b.write("apm.lock.yaml", "a: [b\n") }, "yaml"},
		"an anchor":   {func(b packBox) { b.write("apm.lock.yaml", "a: &x 1\nb: *x\n") }, "anchor"},
		"no version":  {func(b packBox) { b.write("apm.lock.yaml", "dependencies: []\n") }, "lockfile_version"},
		"a directory": {func(b packBox) { b.write("apm.lock.yaml/inside", "x") }, "apm.lock.yaml"},
	}
}

func warningsAboutTheLock(out string) []string {
	var lines []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, " ! ") && strings.Contains(line, "apm.lock.yaml") {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestCommandsThatGoOnWithoutTheLockSaySo(t *testing.T) {
	t.Parallel()
	for name, lock := range unreadableLocks() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newPackBox(t, map[string]string{
				"apm.yml":                             "name: demo\nversion: 1.0.0\ntargets: [codex]\ndependencies:\n  apm:\n    - ./lib/one\n",
				"lib/one/apm.yml":                     "name: one\nversion: 1.0.0\n",
				"lib/one/.apm/agents/a.agent.md":      "---\nname: a\ndescription: d\n---\na\n",
				".apm/instructions/a.instructions.md": "A\n",
			})
			b.succeeds("install")
			commands := [][]string{{"deps", "list"}, {"deps", "list", "--all"}, {"deps", "tree"}, {"compile"}}
			for _, args := range commands {
				if got := warningsAboutTheLock(b.succeeds(args...).text()); len(got) > 0 {
					t.Errorf("%v warns about a readable lock: %q", args, got)
				}
			}
			b.remove("apm.lock.yaml")
			for _, args := range commands {
				if got := warningsAboutTheLock(b.succeeds(args...).text()); len(got) > 0 {
					t.Errorf("%v warns with no lock: %q", args, got)
				}
			}

			lock.spoil(b)
			for _, args := range commands {
				got := warningsAboutTheLock(b.succeeds(args...).stdout)
				if len(got) != 1 || !strings.Contains(got[0], lock.reason) || !strings.Contains(got[0], "incomplete") {
					t.Errorf("%v: lock warnings %q, want one that says the result is incomplete and names %q", args, got, lock.reason)
				}
			}

			before := b.tree()
			for _, args := range [][]string{{"pack"}, {"pack", "--json"}, {"install"}, {"install", "--frozen"}, {"update"}, {"uninstall", "./lib/one"}, {"audit"}} {
				res := b.run(args...)
				if res.code != 1 || !strings.Contains(res.text(), "apm.lock.yaml") || !strings.Contains(res.text(), lock.reason) {
					t.Errorf("%v: exit %d, want 1 and the reason %q\n%s", args, res.code, lock.reason, res.text())
				}
			}
			if !maps.Equal(b.tree(), before) {
				t.Error("a command that stops at the lock changed the project")
			}
		})
	}
}

func TestCompileWithNothingToCompileNamesTheUnreadableLock(t *testing.T) {
	t.Parallel()
	b := newPackBox(t, map[string]string{"apm.yml": "name: demo\nversion: 1.0.0\ntargets: [codex]\n", "apm.lock.yaml": "a: [b\n"})
	res := b.run("compile")
	if got := warningsAboutTheLock(res.stdout); res.code != 1 || len(got) != 1 {
		t.Errorf("exit %d and lock warnings %q, want 1 and one\n%s", res.code, got, res.text())
	}
	b.write(".apm/instructions/a.instructions.md", "A\n")
	if res = b.run("compile", "--target", "nope"); res.code != 2 || res.stdout != "" {
		t.Errorf("a usage error: exit %d and stdout %q, want 2 and nothing", res.code, res.stdout)
	}
}

func TestDepsListAndTreeNameTheUnreadableLockOfTheUserScope(t *testing.T) {
	t.Parallel()
	b := newPackBox(t, map[string]string{"apm.yml": bundleOnlyManifest, "apm.lock.yaml": readableLock})
	b.write("../home/.apm/apm.lock.yaml", "a: [b\n")
	for _, args := range [][]string{{"deps", "list", "-g"}, {"deps", "list", "--all"}, {"deps", "tree", "-g"}} {
		got := warningsAboutTheLock(b.succeeds(args...).stdout)
		if len(got) != 1 || !strings.Contains(got[0], filepath.Join(".apm", "apm.lock.yaml")) {
			t.Errorf("%v: lock warnings %q, want one that names the lock below ~/.apm", args, got)
		}
	}
	if got := warningsAboutTheLock(b.succeeds("deps", "list").stdout); len(got) > 0 {
		t.Errorf("deps list warns about the lock of the user scope: %q", got)
	}
}

func TestStaleAgentsMDCheckSaysNothingAboutTheLock(t *testing.T) {
	t.Parallel()
	b := newPackBox(t, map[string]string{
		"apm.yml":                             "name: demo\nversion: 1.0.0\ntargets: [codex]\n",
		".apm/instructions/a.instructions.md": "A\n",
		"src/apm.yml":                         "name: src\nversion: 1.0.0\n",
		"src/.apm/agents/a.agent.md":          "---\nname: a\ndescription: d\n---\na\n",
	})
	b.succeeds("compile")
	b.write(".apm/instructions/a.instructions.md", "B\n")
	for _, args := range [][]string{{"install", "./src"}, {"update"}, {"uninstall", "./src"}} {
		res := b.succeeds(args...)
		if strings.Count(res.stdout, "AGENTS.md is out of date") != 1 || len(warningsAboutTheLock(res.stdout)) > 0 {
			t.Errorf("%v: want the out-of-date line once and none about the lock:\n%s", args, res.text())
		}
	}
}
