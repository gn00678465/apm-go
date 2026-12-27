package main

import (
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
)

var bundlePrimitiveSources = map[string]string{
	"agents/rev.agent.md":     "---\nname: rev\ndescription: d\ntools: [Read]\n---\nreview\n",
	"agents/plain.md":         "---\nname: plain\ndescription: p\n---\nplain\n",
	"prompts/ask.prompt.md":   "---\ndescription: q\ninput: [topic]\nmode: agent\n---\nAbout ${input:topic}\n",
	"prompts/later.prompt.md": "---\ndescription: w\ninterval: daily\n---\nlater\n",
}

func (b staleBox) primitivesBelow(t *testing.T, roots ...string) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, f := range b.files(t) {
		for _, root := range roots {
			if strings.HasPrefix(f, root+"/") && !strings.HasSuffix(f, "/") {
				if info, err := os.Stat(b.path(f)); err == nil && !info.IsDir() {
					got[f] = b.read(t, f)
				}
			}
		}
	}
	return got
}

func TestBundlePrimitives_SameFilesAsANormalInstall(t *testing.T) {
	t.Parallel()
	const rev, plain = "---\nname: rev\ndescription: d\ntools: [Read]\n---\nreview\n", "---\nname: plain\ndescription: p\n---\nplain\n"
	command := "---\nargument-hint: <topic>\narguments:\n- topic\ndescription: q\n---\n\nAbout $topic"
	dropped := func(target string) string {
		return " ! [mk] " + target + " command ask: frontmatter keys not supported for " + strings.ToLower(target) + " commands and were dropped: mode. Supported keys: allowed-tools, argument-hint, description, input, model.\n"
	}
	const mapped = " i Mapped input -> command arguments in ask.md: [topic]\n"
	workflow := func(target string) string {
		return ` ! skipped bundle file commands/later.md for target "` + target + `": it is a Copilot App workflow, which no target takes` + "\n"
	}
	noCommands := func(target string) string {
		return ` ! target "` + target + `" takes no commands; skipped bundle file commands/ask.md` + "\n" + ` ! target "` + target + `" takes no commands; skipped bundle file commands/later.md` + "\n"
	}
	tests := map[string]struct {
		root, says string
		want       map[string]string
		differs    bool
	}{
		"claude": {root: ".claude", says: workflow("claude") + dropped("Claude") + mapped,
			want: map[string]string{".claude/agents/rev.md": rev, ".claude/agents/plain.md": plain, ".claude/commands/ask.md": command}},
		"opencode": {root: ".opencode", says: workflow("opencode") + " ! [mk] OpenCode agent 'mk/rev.agent.md' has tools as list; ",
			want: map[string]string{".opencode/agents/rev.md": rev, ".opencode/agents/plain.md": plain, ".opencode/commands/ask.md": command}},
		"copilot": {root: ".github", says: workflow("copilot"),
			want: map[string]string{".github/agents/rev.agent.md": rev, ".github/agents/plain.agent.md": plain, ".github/prompts/ask.prompt.md": bundlePrimitiveSources["prompts/ask.prompt.md"]}},
		"codex": {root: ".codex", says: noCommands("codex"),
			want: map[string]string{
				".codex/agents/rev.toml":   "name = \"rev\"\ndescription = \"d\"\ndeveloper_instructions = \"review\"\n",
				".codex/agents/plain.toml": "name = \"plain\"\ndescription = \"p\"\ndeveloper_instructions = \"plain\"\n",
			}},
		"antigravity": {root: ".agents", says: noCommands("antigravity"), differs: true,
			want: map[string]string{".agents/agents/rev/agent.md": rev, ".agents/agents/plain/agent.md": plain}},
		"agent-skills": {root: ".agents", want: map[string]string{},
			says: ` ! target "agent-skills" takes no agents; skipped bundle file agents/plain.md` + "\n" + ` ! target "agent-skills" takes no agents; skipped bundle file agents/rev.agent.md` + "\n" + noCommands("agent-skills")},
	}
	for target, tt := range tests {
		t.Run(target, func(t *testing.T) {
			t.Parallel()
			manifest := "name: p\nversion: 1.0.0\ntargets: [" + target + "]\n"
			b := newBundleBox(t, manifest, nil)
			bundle := b.repack(t, "mk", bundlePrimitiveSources)
			out := b.run(t, "install", bundle)
			if !strings.Contains(out, tt.says) {
				t.Errorf("output:\n%s\nwant in it:\n%s", out, tt.says)
			}
			if got := b.primitivesBelow(t, tt.root); !maps.Equal(got, tt.want) {
				t.Errorf("files %q\nwant  %q", got, tt.want)
			}
			if len(tt.want) > 0 {
				b.checkRecorded(t, "install of the bundle", slices.Collect(maps.Keys(tt.want)))
				b.run(t, "install", "--frozen")
				b.run(t, "audit")
				if again := b.run(t, "install", bundle); strings.Contains(again, "Cleaned") || strings.Contains(again, "keeping") {
					t.Errorf("a second install:\n%s", again)
				}
			}
			if !tt.differs {
				p := newBundleBox(t, manifest, nil)
				p.repack(t, "mk", bundlePrimitiveSources)
				p.run(t, "install", "../mk")
				if got := p.primitivesBelow(t, tt.root); !maps.Equal(got, tt.want) {
					t.Errorf("an install of the package gives %q\nthe bundle's %q", got, tt.want)
				}
			}
		})
	}
}

func TestBundlePrimitives_FilesOfAnEarlierInstallGo(t *testing.T) {
	t.Parallel()
	const command = "---\ndescription: q\n---\nDO\n"
	source := bundlePrimitiveSources["agents/rev.agent.md"]
	old := map[string]map[string]string{
		"claude":      {".claude/agents/rev.agent.md": source, ".claude/commands/do.md": command},
		"codex":       {".codex/agents/rev.agent.md": source, ".codex/commands/do.md": command},
		"copilot":     {".github/agents/rev.agent.md": source, ".github/commands/do.md": command},
		"opencode":    {".opencode/agents/rev.agent.md": source, ".opencode/commands/do.md": command},
		"antigravity": {".agents/agents/rev.agent.md": source, ".agents/commands/do.md": command},
	}
	retired := map[string][]string{
		"claude": {".claude/agents/rev.agent.md"}, "codex": {".codex/agents/rev.agent.md", ".codex/commands/do.md"},
		"copilot": {".github/commands/do.md"}, "opencode": {".opencode/agents/rev.agent.md"},
		"antigravity": {".agents/agents/rev.agent.md", ".agents/commands/do.md"},
	}
	for target, files := range old {
		for _, rows := range []bool{false, true} {
			t.Run(target+map[bool]string{false: "/v0.4.4 lock", true: "/lock with the bundle's rows"}[rows], func(t *testing.T) {
				t.Parallel()
				lock := &lockfile.Lockfile{Version: "1", LocalDeployedHashes: map[string]string{}}
				there := map[string]string{}
				for f, content := range files {
					there["proj/"+f] = content
					lock.LocalDeployedFiles = append(lock.LocalDeployedFiles, f)
					lock.LocalDeployedHashes[f] = lockfile.HashBytes([]byte(content))
					if rows {
						lock.RecordBundleFile(f, lock.LocalDeployedHashes[f])
					}
				}
				data, err := lockfile.WriteLockfile(lock, nil)
				if err != nil {
					t.Fatal(err)
				}
				there["proj/apm.lock.yaml"] = string(data)
				b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: ["+target+"]\n", there)
				bundle := b.repack(t, "next", map[string]string{"agents/rev.agent.md": source, "prompts/do.prompt.md": command})
				out := b.run(t, "install", bundle)
				if strings.Contains(out, "keeping") {
					t.Errorf("output:\n%s", out)
				}
				for _, f := range retired[target] {
					if _, err := os.Lstat(b.path(f)); !os.IsNotExist(err) {
						t.Errorf("%s: %v", f, err)
					}
					if !strings.Contains(out, f) {
						t.Errorf("%s is not named in:\n%s", f, out)
					}
				}
				installed := b.lock(t).LocalDeployedFiles
				for _, f := range installed {
					if slices.Contains(retired[target], f) {
						t.Errorf("the lock still records %s", f)
					}
				}
				if got := slices.Sorted(maps.Keys(b.primitivesBelow(t, ".claude", ".codex", ".github", ".opencode", ".agents"))); !slices.Equal(got, installed) {
					t.Errorf("on disk %q, recorded %q", got, installed)
				}
				b.run(t, "install", "--frozen")
			})
		}
	}
}

func TestBundlePrimitives_EditedFileOfAnEarlierInstallStays(t *testing.T) {
	t.Parallel()
	const oldAgent, agent = ".claude/agents/rev.agent.md", ".claude/agents/rev.md"
	source := bundlePrimitiveSources["agents/rev.agent.md"]
	hash := lockfile.HashBytes([]byte(source))
	tests := map[string]struct {
		files map[string]string
		says  string
	}{
		"the old file edited":            {map[string]string{oldAgent: "EDITED\n", agent: source}, `keeping "` + oldAgent + `"`},
		"the user's file at the new one": {map[string]string{oldAgent: source, agent: "MINE\n"}, keptLine(agent)},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{"proj/apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\nlocal_deployed_files:\n- " + oldAgent + "\nlocal_deployed_file_hashes:\n  " + oldAgent + ": " + hash + "\n"}
			for f, content := range tt.files {
				if f == agent && content == source {
					continue
				}
				files["proj/"+f] = content
			}
			b := newBundleBox(t, "name: p\nversion: 1.0.0\ntargets: [claude]\n", files)
			out := b.run(t, "install", b.repack(t, "next", map[string]string{"agents/rev.agent.md": source}))
			if !strings.Contains(out, tt.says) {
				t.Errorf("output:\n%s\nwant %s", out, tt.says)
			}
			if got := b.primitivesBelow(t, ".claude"); !maps.Equal(got, tt.files) {
				t.Errorf("files %q, want %q", got, tt.files)
			}
			if got := b.lock(t).LocalDeployedHashes[oldAgent]; got != hash {
				t.Errorf("the record of %s is %q", oldAgent, got)
			}
		})
	}
}
