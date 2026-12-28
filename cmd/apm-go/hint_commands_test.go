package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type hintRun struct {
	name    string
	files   map[string]string
	before  [][]string
	breaks  string
	config  [2]string
	prints  []string
	hint    string
	between [][]string
	edits   map[string]string
	command []string
	want    string
	shows   string
	known   *knownIssue
}

const (
	hintManifest    = "name: proj\nversion: 1.0.0\ntargets: [claude]\n"
	hintMarketplace = `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"tool","source":"./tool","description":"A security tool","version":"1.0.0"}]}` + "\n"
)

func hintRuns() []hintRun {
	agent := summaryAgentFile("a", "a")
	shop := map[string]string{"shop/marketplace.json": hintMarketplace, "shop/tool/apm.yml": "name: tool\nversion: 1.0.0\n", "shop/tool/.apm/agents/a.agent.md": agent, "apm.yml": hintManifest}
	addShop := [][]string{{"marketplace", "add", "./shop"}}
	skill := map[string]string{"demo/SKILL.md": "---\nname: demo\ndescription: Demo\n---\nDemo.\n"}
	installed := [][]string{{"global", "install", "./demo", "--target", "claude"}}
	legacyConfig := "name: shop\ndescription: Shop\nversion: 1.0.0\nowner:\n  name: o\n  url: https://example.com\npackages:\n  - name: tool\n    source: ./tool\n    version: 1.0.0\n"
	return []hintRun{
		{name: "init suggests install", prints: []string{"init", "-y"}, hint: "apm-go install <owner>/<repo>", command: []string{"install", "o/pkg", "--target", "claude"}, want: "exit 0"},
		{name: "init suggests plugin init", prints: []string{"init", "-y"}, hint: "apm-go plugin init", command: []string{"plugin", "init", "demo", "-y"}, want: "exit 0"},
		{name: "init suggests marketplace init", prints: []string{"init", "-y"}, hint: "apm-go marketplace init", command: []string{"marketplace", "init"}, want: "exit 0"},
		{name: "plugin init suggests install --dev", prints: []string{"plugin", "init", "-y"}, hint: "apm-go install --dev <owner>/<repo>", command: []string{"install", "--dev", "o/pkg", "--target", "claude"}, want: "exit 0"},
		{name: "plugin init suggests the Claude plugin format", prints: []string{"plugin", "init", "-y"}, hint: "apm-go pack --format claude-plugin", command: []string{"pack", "--format", "claude-plugin"}, want: "exit 0"},
		{name: "pack --help shows a marketplace pack", files: shop, prints: []string{"pack", "--help"}, hint: "apm-go pack --offline --dry-run", command: []string{"pack", "--offline", "--dry-run"}, want: "exit 0"},
		{name: "pack --help shows an archive", files: shop, prints: []string{"pack", "--help"}, hint: "apm-go pack --archive --offline", command: []string{"pack", "--archive", "--offline"}, want: "exit 0"},
		{name: "a missing marketplace source", prints: []string{"marketplace", "add", "./missing"}, hint: "apm-go marketplace add", edits: map[string]string{"missing/marketplace.json": hintMarketplace}, command: []string{"marketplace", "add", "./missing"}, want: "exit 0", shows: "registered"},
		{name: "a missing source of a project marketplace", files: map[string]string{"apm.yml": hintManifest}, prints: []string{"marketplace", "add", "~/missing", "--scope", "project"}, hint: "apm-go marketplace add --scope project", edits: map[string]string{"../home/missing/marketplace.json": hintMarketplace}, command: []string{"marketplace", "add", "~/missing", "--scope", "project"}, want: "exit 0", shows: "added to apm.yml"},
		{name: "an unregistered marketplace suggests list", prints: []string{"marketplace", "update", "nope"}, hint: "apm-go marketplace list", command: []string{"marketplace", "list"}, want: "exit 0"},
		{name: "an unregistered marketplace suggests add", files: shop, prints: []string{"marketplace", "update", "nope"}, hint: "apm-go marketplace add OWNER/REPO", command: []string{"marketplace", "add", "./shop"}, want: "exit 0"},
		{name: "marketplace list suggests browse", files: shop, before: addShop, prints: []string{"marketplace", "list"}, hint: "apm-go marketplace browse <name>", command: []string{"marketplace", "browse", "shop"}, want: "exit 0", shows: "tool"},
		{name: "marketplace browse suggests install", files: shop, before: addShop, prints: []string{"marketplace", "browse", "shop"}, hint: "apm-go install <plugin-name>@shop", command: []string{"install", "tool@shop"}, want: "exit 0"},
		{name: "search shows its form", files: shop, before: addShop, prints: []string{"search", "security"}, hint: "apm-go search security@skills", command: []string{"search", "security@shop"}, want: "exit 0", shows: "tool"},
		{name: "install without apm.yml suggests init", prints: []string{"install"}, hint: "apm-go init", command: []string{"init", "-y"}, want: "exit 0"},
		{name: "an unknown experimental feature", prints: []string{"experimental", "enable", "nope"}, hint: "apm-go experimental list", command: []string{"experimental", "list"}, want: "exit 0", shows: "registries"},
		{name: "an experimental feature that is off", files: map[string]string{"apm.yml": hintManifest + "registries:\n  corp:\n    url: https://registry.invalid\n  default: corp\ndependencies:\n  apm:\n    - id: o/x\n      version: 1.0.0\n      registry: corp\n"}, prints: []string{"install"}, hint: "apm-go experimental enable registries", command: []string{"experimental", "enable", "registries"}, want: "exit 0", shows: "Enabled"},
		{name: "a file of the user's in the way", files: map[string]string{"apm.yml": hintManifest, ".apm/agents/a.agent.md": agent, ".claude/agents/a.md": "mine\n"}, prints: []string{"install"}, hint: "apm-go install --force", command: []string{"install", "--force"}, want: "exit 0", shows: "agents integrated"},
		{name: "a lock out of sync", files: map[string]string{"apm.yml": hintManifest + "dependencies:\n  apm:\n    - o/pkg\n", "apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\n"}, prints: []string{"install", "--frozen"}, hint: "apm-go install", command: []string{"install"}, want: "exit 0"},
		{name: "a directory that holds packages", files: map[string]string{"apm.yml": hintManifest, "box/one/apm.yml": "name: one\nversion: 1.0.0\n", "box/one/.apm/agents/a.agent.md": agent}, prints: []string{"install", "./box", "--verbose"}, hint: "apm-go install ", command: []string{"install", "./box/one"}, want: "exit 0"},
		{name: "a legacy marketplace.yml", files: map[string]string{"apm.yml": hintManifest, "marketplace.yml": legacyConfig}, prints: []string{"marketplace", "check", "--offline"}, hint: "apm-go marketplace migrate", command: []string{"marketplace", "migrate"}, want: "exit 0"},
		{name: "no marketplace config", files: map[string]string{"apm.yml": hintManifest}, prints: []string{"marketplace", "check"}, hint: "apm-go marketplace init", command: []string{"marketplace", "init"}, want: "exit 0"},
		{name: "a marketplace reference to an unknown package", files: map[string]string{"apm.yml": hintManifest}, prints: []string{"uninstall", "x@nope"}, hint: "apm-go deps list", command: []string{"deps", "list"}, want: "exit 0"},
		{name: "marketplace init suggests pack", files: map[string]string{"apm.yml": hintManifest}, prints: []string{"marketplace", "init"}, hint: "apm-go pack", edits: map[string]string{"apm.yml": hintManifest + "description: Shop\nmarketplace:\n  owner:\n    name: o\n  packages:\n    - name: tool\n      source: ./tool\n      version: 1.0.0\n", "tool/apm.yml": "name: tool\nversion: 1.0.0\n"}, command: []string{"pack"}, want: "exit 0", shows: "marketplace.json"},
		{name: "an AGENTS.md that is out of date", files: map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [codex]\ndependencies:\n  apm:\n    - ./rules\n", "rules/apm.yml": "name: rules\nversion: 1.0.0\n", "rules/.apm/instructions/r.instructions.md": "# Rule\n", "AGENTS.md": "# AGENTS.md\n<!-- Generated by APM CLI from .apm/ primitives -->\n"}, prints: []string{"install"}, hint: "apm-go compile", command: []string{"compile"}, want: "exit 0", shows: "Compiled 1 instruction(s)"},
		{name: "an unknown global skill", prints: []string{"uninstall", "-g", "nope"}, hint: "apm-go global list", command: []string{"global", "list"}, want: "exit 0"},
		{name: "a dry run of update -g", files: skill, before: installed, prints: []string{"update", "-g", "--dry-run"}, hint: "apm-go global upgrade --check --all", command: []string{"global", "upgrade", "--check", "--all"}, want: "exit 0"},
		{name: "install -g", files: skill, prints: []string{"install", "-g", "./demo", "--target", "claude"}, hint: "apm-go global install ./demo", command: []string{"global", "install", "./demo", "--target", "claude"}, want: "exit 0"},
		{name: "update -g", files: skill, before: installed, prints: []string{"update", "-g"}, hint: "apm-go global upgrade --all", command: []string{"global", "upgrade", "--all"}, want: "exit 0"},
		{name: "stored content the user changed", files: skill, before: installed, breaks: "home/.apm/global/objects/demo/*/SKILL.md", prints: []string{"global", "doctor"}, hint: "apm-go global upgrade demo", command: []string{"global", "upgrade", "demo"}, want: "exit 0", shows: "stored "},
		{name: "stored content of a skill that now follows its directory", files: skill, before: installed, breaks: "home/.apm/global/objects/demo/*/SKILL.md", config: [2]string{"type: local-copy", "type: local-link"}, prints: []string{"global", "doctor"}, hint: "apm-go global enable demo --target claude", command: []string{"global", "enable", "demo", "--target", "claude"}, want: "exit 0", shows: "Enabled demo for claude"},
		{name: "uninstall -g", files: skill, before: installed, prints: []string{"uninstall", "-g", "demo"}, hint: "apm-go global uninstall demo", between: installed, command: []string{"global", "uninstall", "demo"}, want: "exit 0"},
	}
}

func TestDocs_HintedCommandsWork(t *testing.T) {
	t.Parallel()
	runs := hintRuns()
	for _, r := range runs {
		t.Run(r.name, func(t *testing.T) {
			t.Parallel()
			base := t.TempDir()
			project, home := filepath.Join(base, "proj"), filepath.Join(base, "home")
			if err := os.MkdirAll(home, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := writeAll(project, map[string]string{"o/pkg/apm.yml": "name: pkg\nversion: 1.0.0\n", "o/pkg/.apm/agents/p.agent.md": summaryAgentFile("p", "p")}, nil); err != nil {
				t.Fatal(err)
			}
			for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "init"}} {
				if _, err := fixtureGit(filepath.Join(project, "o", "pkg"), args...); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeAll(project, r.files, nil); err != nil {
				t.Fatal(err)
			}
			setUp := func(steps [][]string) {
				for _, args := range steps {
					if res := mustRunChild(t, project, home, nil, args...); res.code != 0 {
						t.Fatalf("apm-go %s: exit %d\n%s", strings.Join(args, " "), res.code, res.text())
					}
				}
			}
			setUp(r.before)
			if r.breaks != "" {
				hits, err := filepath.Glob(filepath.Join(base, filepath.FromSlash(r.breaks)))
				if err != nil || len(hits) != 1 {
					t.Fatalf("%s matches %q, %v; want one file", r.breaks, hits, err)
				}
				if err := os.WriteFile(hits[0], []byte("changed\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if r.config[0] != "" {
				p := filepath.Join(home, ".apm", "global", "config.yaml")
				data, err := os.ReadFile(p)
				if err != nil || strings.Count(string(data), r.config[0]) != 1 {
					t.Fatalf("%s does not hold %q once, %v:\n%s", p, r.config[0], err, data)
				}
				if err := os.WriteFile(p, []byte(strings.Replace(string(data), r.config[0], r.config[1], 1)), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			hinting := mustRunChild(t, project, home, nil, r.prints...)
			if !strings.Contains(hinting.text(), r.hint) {
				if r.known != nil {
					t.Fatalf("%s looks fixed: apm-go %s no longer suggests %q; remove this case", r.known, strings.Join(r.prints, " "), r.hint)
				}
				t.Fatalf("apm-go %s no longer suggests %q; update this case\n%s", strings.Join(r.prints, " "), r.hint, hinting.text())
			}
			setUp(r.between)
			if err := writeAll(project, r.edits, nil); err != nil {
				t.Fatal(err)
			}
			res := mustRunChild(t, project, home, nil, r.command...)
			got := fmt.Sprintf("exit %d", res.code)
			if res.code != 0 {
				got += "\n" + res.text()
			}
			checkKnown(t, "DOC-2b: apm-go "+strings.Join(r.command, " "), got, r.want, r.known)
			if r.known == nil && !strings.Contains(res.text(), r.shows) {
				t.Errorf("DOC-2b: apm-go %s does not show %q", strings.Join(r.command, " "), r.shows)
			}
			if t.Failed() {
				t.Logf("hint from:\n%s\noutput:\n%s", hinting.text(), res.text())
			}
		})
	}
}
