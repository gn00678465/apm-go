package main

import (
	"maps"
	"strings"
	"testing"
)

const bom = "\ufeff"

var bomSources = map[string]string{
	"instructions/all.instructions.md":  bom + "ALL\n",
	"instructions/ts.instructions.md":   bom + "---\napplyTo: \"**/*.ts\"\n---\nTS\n",
	"instructions/crlf.instructions.md": strings.ReplaceAll(bom+"---\napplyTo: \"**/*.go\"\n---\nGO\n", "\n", "\r\n"),
	"prompts/ask.prompt.md":             bom + "---\ndescription: q\n---\nASK\n",
	"prompts/later.prompt.md":           bom + "---\ninterval: daily\n---\nLATER\n",
	"agents/rev.agent.md":               bom + "---\nname: reviewer\ndescription: d\ntools: [Read]\n---\nREVIEW\n",
	"agents/bare.agent.md":              bom + "BARE\n",
}

func TestBOM_FrontmatterIsRead(t *testing.T) {
	t.Parallel()
	const (
		rev, bare = bom + "---\nname: reviewer\ndescription: d\ntools: [Read]\n---\nREVIEW\n", bom + "BARE\n"
		ask       = "---\ndescription: q\n---\n\nASK"
		listTools = " ! [kit] OpenCode agent 'kit/rev.agent.md' has tools as list; "
		noBlock   = " ! [kit] Antigravity agent 'kit/bare.agent.md' has no frontmatter; "
	)
	claudeRule := func(glob, body string) string { return "---\npaths:\n  - \"" + glob + "\"\n---\n\n" + body }
	agyRule := func(glob, body string) string {
		return "---\ntrigger: glob\nglobs: \"" + glob + "\"\n---\n\n" + body
	}
	tests := map[string]struct {
		root, says string
		want       map[string]string
	}{
		"claude": {root: ".claude", want: map[string]string{
			".claude/rules/all.md": bom + "ALL\n", ".claude/rules/ts.md": claudeRule("**/*.ts", "TS\n"), ".claude/rules/crlf.md": claudeRule("**/*.go", "GO\n"),
			".claude/commands/ask.md": ask, ".claude/agents/rev.md": rev, ".claude/agents/bare.md": bare,
		}},
		"antigravity": {root: ".agents", says: noBlock, want: map[string]string{
			".agents/plugins/kit/plugin.json":         "{\"name\": \"kit\"}\n",
			".agents/plugins/kit/rules/all.md":        bom + "ALL\n",
			".agents/plugins/kit/rules/ts.md":         agyRule("**/*.ts", "TS\n"),
			".agents/plugins/kit/rules/crlf.md":       agyRule("**/*.go", "GO\n"),
			".agents/plugins/kit/agents/rev/agent.md": rev, ".agents/plugins/kit/agents/bare/agent.md": bare,
		}},
		"codex": {root: ".codex", want: map[string]string{
			".codex/agents/rev.toml":  "name = \"reviewer\"\ndescription = \"d\"\ndeveloper_instructions = \"REVIEW\"\n",
			".codex/agents/bare.toml": "name = \"bare\"\ndescription = \"\"\ndeveloper_instructions = \"\\ufeffBARE\"\n",
		}},
		"opencode": {root: ".opencode", says: listTools, want: map[string]string{
			".opencode/commands/ask.md": ask, ".opencode/agents/rev.md": rev, ".opencode/agents/bare.md": bare,
		}},
		"copilot": {root: ".github", want: map[string]string{
			".github/instructions/all.instructions.md": bom + "ALL\n", ".github/instructions/ts.instructions.md": bomSources["instructions/ts.instructions.md"],
			".github/instructions/crlf.instructions.md": strings.ReplaceAll(bomSources["instructions/crlf.instructions.md"], "\r", ""),
			".github/prompts/ask.prompt.md":             bomSources["prompts/ask.prompt.md"], ".github/agents/rev.agent.md": rev, ".github/agents/bare.agent.md": bare,
		}},
	}
	const agents = "\n## Global Instructions\n\n" + bom + "ALL\n\n## Files matching `**/*.go`\n\nGO\n\n## Files matching `**/*.ts`\n\nTS\n"
	for target, tt := range tests {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{
				"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [" + target + "]\ndependencies:\n  apm: [../kit]\n",
				"kit/apm.yml":  "name: kit\nversion: 1.0.0\n",
			}
			for f, content := range bomSources {
				files["kit/.apm/"+f] = content
			}
			b := newStaleBox(t, files)
			out := b.run(t, "install")
			if got := b.primitivesBelow(t, tt.root); !maps.Equal(got, tt.want) {
				t.Errorf("files %q\nwant  %q", got, tt.want)
			}
			if !strings.Contains(out, tt.says) {
				t.Errorf("output:\n%s\nwant in it: %s", out, tt.says)
			}
			b.run(t, "install", "--frozen")
			b.run(t, "compile")
			if got := b.read(t, "AGENTS.md"); !strings.HasSuffix(got, agents) {
				t.Errorf("AGENTS.md %q\nwant it to end with %q", got, agents)
			}
		})
	}
}

func TestBOM_SkillNameAndGlobalInstall(t *testing.T) {
	t.Parallel()
	b := newStaleBox(t, map[string]string{
		"proj/apm.yml": "name: p\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm: [../kit]\n",
		"kit/SKILL.md": bom + "---\nname: named\ndescription: d\n---\nROOT\n",
	})
	b.run(t, "install")
	if lock := b.read(t, "apm.lock.yaml"); !strings.Contains(lock, "\n  name: named\n") {
		t.Errorf("lock:\n%s", lock)
	}
	if out := b.run(t, "global", "install", "../kit", "--target", "claude"); !strings.Contains(out, " + Installed kit ") {
		t.Errorf("global install:\n%s", out)
	}
}
