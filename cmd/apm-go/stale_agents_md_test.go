package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const staleAgentsMDLine = " ! AGENTS.md is out of date; run 'apm-go compile' to update it\n"

type staleBox struct{ root string }

func newStaleBox(t *testing.T, files map[string]string) staleBox {
	t.Helper()
	b := staleBox{t.TempDir()}
	if err := os.MkdirAll(filepath.Join(b.root, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	b.write(t, files)
	return b
}

func compiledStaleBox(t *testing.T) staleBox {
	t.Helper()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":      "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - ../dep\n    - ../other\n",
		"proj/.claude/keep": "",
		"proj/.apm/instructions/a.instructions.md": "LOCAL-V1\n",
		"dep/apm.yml": "name: dep\nversion: 1.0.0\n",
		"dep/.apm/instructions/d.instructions.md": "DEP-V1\n",
		"other/apm.yml":                "name: other\nversion: 1.0.0\n",
		"other/.apm/agents/o.agent.md": summaryAgentFile("o", "o"),
	})
	b.run(t, "install")
	b.run(t, "compile")
	return b
}

func (b staleBox) write(t *testing.T, files map[string]string) {
	t.Helper()
	if err := writeAll(b.root, files, nil); err != nil {
		t.Fatal(err)
	}
}

func (b staleBox) path(rel string) string { return filepath.Join(b.root, "proj", rel) }

func (b staleBox) agentsMD(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(b.path("AGENTS.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (b staleBox) run(t *testing.T, args ...string) string {
	t.Helper()
	res := mustRunChild(t, filepath.Join(b.root, "proj"), filepath.Join(b.root, "home"), nil, args...)
	if res.code != 0 || res.stderr != "" {
		t.Fatalf("apm-go %v: exit %d, stderr %q\n%s", args, res.code, res.stderr, res.stdout)
	}
	return issue50Duration.ReplaceAllString(res.stdout, " in <DUR>.\n")
}

func TestStaleAgentsMD_InstallUpdateUninstall(t *testing.T) {
	t.Parallel()
	const uninstalled = " + Uninstall complete: Removed 1 package(s) from apm.yml, Removed 1 package(s) from apm_modules/\n"
	depV2 := map[string]string{"dep/.apm/instructions/d.instructions.md": "DEP-V2\n"}
	docs := map[string]string{"proj/docs/x.instructions.md": "DOCS\n"}
	tests := []struct {
		name  string
		edit  map[string]string
		args  []string
		stale bool
		shows string
	}{
		{"install, nothing changed", nil, []string{"install"}, false, "\n\n + Installed 2 APM dependencies in <DUR>.\n"},
		{"install, own rule changed", map[string]string{"proj/.apm/instructions/a.instructions.md": "LOCAL-V2\n"}, []string{"install"}, true, "\n" + staleAgentsMDLine + " + Installed 3 APM dependencies in <DUR>.\n"},
		{"install, dependency's rule changed", depV2, []string{"install"}, true, "\n" + staleAgentsMDLine + " + Installed 2 APM dependencies in <DUR>.\n"},
		{"install, stale before it", docs, []string{"install"}, true, "\n" + staleAgentsMDLine + " + Installed 2 APM dependencies in <DUR>.\n"},
		{"update, nothing changed", nil, []string{"update"}, false, " i Already up to date\n"},
		{"update, dependency's rule changed", depV2, []string{"update"}, true, staleAgentsMDLine + "\n + Installed 2 dependencies\n"},
		{"update, stale before it", docs, []string{"update"}, true, staleAgentsMDLine + " i Already up to date\n"},
		{"update --dry-run", depV2, []string{"update", "--dry-run"}, false, ""},
		{"install --frozen", docs, []string{"install", "--frozen"}, false, ""},
		{"uninstall of the package with the rule", nil, []string{"uninstall", "../dep"}, true, "(removed 1 package(s))\n" + staleAgentsMDLine + uninstalled},
		{"uninstall of another package", nil, []string{"uninstall", "../other"}, false, "(removed 1 package(s))\n" + uninstalled},
		{"uninstall --dry-run", nil, []string{"uninstall", "../dep", "--dry-run"}, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			b := compiledStaleBox(t)
			b.write(t, tt.edit)
			before := b.agentsMD(t)

			got := b.run(t, tt.args...)

			if n := strings.Count(got, staleAgentsMDLine); (n == 1) != tt.stale || n > 1 {
				t.Errorf("the line is printed %d time(s), want stale %v:\n%s", n, tt.stale, got)
			}
			if !strings.Contains(got, tt.shows) {
				t.Errorf("output:\n%s\nwant in it:\n%s", got, tt.shows)
			}
			if after := b.agentsMD(t); after != before {
				t.Errorf("AGENTS.md changed to\n%s", after)
			}
			if !tt.stale {
				return
			}
			b.run(t, "compile")
			if again := b.run(t, "install"); strings.Contains(again, staleAgentsMDLine) {
				t.Errorf("after compile the line is still printed:\n%s", again)
			}
		})
	}
}

func TestStaleAgentsMD_NothingToCompare(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(t *testing.T, b staleBox){
		"none": func(t *testing.T, b staleBox) { mustRemove(t, b.path("AGENTS.md")) },
		"the user's own": func(t *testing.T, b staleBox) {
			b.write(t, map[string]string{"proj/AGENTS.md": "# Mine\n"})
		},
		"checked out with CRLF": func(t *testing.T, b staleBox) {
			b.write(t, map[string]string{"proj/AGENTS.md": strings.ReplaceAll(b.agentsMD(t), "\n", "\r\n")})
		},
		"a directory": func(t *testing.T, b staleBox) {
			mustRemove(t, b.path("AGENTS.md"))
			b.write(t, map[string]string{"proj/AGENTS.md/x": ""})
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := compiledStaleBox(t)
			prepare(t, b)
			for _, args := range [][]string{{"install"}, {"update"}, {"uninstall", "../other"}} {
				if got := b.run(t, args...); strings.Contains(got, "AGENTS.md") {
					t.Errorf("%v:\n%s", args, got)
				}
			}
		})
	}
}

func TestStaleAgentsMD_NoAdviceCompileCannotFollow(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml":                "name: proj\nversion: 1.0.0\ntargets: [claude]\n",
		"proj/AGENTS.md":              "# AGENTS.md\n<!-- Generated by APM CLI from distributed .apm/ primitives -->\n",
		"proj/.apm/agents/a.agent.md": summaryAgentFile("a", "a"),
	})

	if got := b.run(t, "install"); strings.Contains(got, "AGENTS.md") {
		t.Errorf("install names a compile that ends with exit 1:\n%s", got)
	}
}

func TestStaleAgentsMD_NoTargetCompileTakes(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		manifest string
		install  []string
		warns    bool
	}{
		"targets compile writes nothing for": {"targets: [agent-skills]\n", []string{"install"}, false},
		"--target agent-skills alone":        {"", []string{"install", "--target", "agent-skills"}, false},
		"--target codex alone":               {"", []string{"install", "--target", "codex"}, true},
		"one of the targets":                 {"targets: [agent-skills, codex]\n", []string{"install"}, true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			b := newStaleBox(t, map[string]string{
				"proj/apm.yml":   "name: proj\nversion: 1.0.0\n" + tt.manifest,
				"proj/AGENTS.md": "# AGENTS.md\n<!-- Generated by APM CLI from distributed .apm/ primitives -->\n",
				"proj/.apm/instructions/a.instructions.md": "A\n",
				"proj/.apm/skills/s/SKILL.md":              "---\nname: s\ndescription: d\n---\nS\n",
				"proj/.apm/agents/a.agent.md":              summaryAgentFile("a", "a"),
			})
			out := b.run(t, tt.install...)
			if got := strings.Contains(out, staleAgentsMDLine); got != tt.warns {
				t.Errorf("warns %v, want %v:\n%s", got, tt.warns, out)
			}
			res := mustRunChild(t, filepath.Join(b.root, "proj"), filepath.Join(b.root, "home"), nil, "compile")
			if (res.code == 0) != tt.warns {
				t.Errorf("compile: exit %d\n%s%s", res.code, res.stdout, res.stderr)
			}
		})
	}
}
