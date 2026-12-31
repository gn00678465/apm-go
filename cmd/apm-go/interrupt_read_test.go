package main

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
)

type interruptedRead struct {
	name  string
	setup func(p *dryRunProject)
	args  []string
	reads []string
}

const (
	mcpServer    = "  mcp:\n    - name: added\n      registry: false\n      transport: stdio\n      command: run\n"
	ownMCPConfig = `{"mcpServers":{"mine":{"command":"own"}}}`
)

func withMCPServer(p *dryRunProject) {
	p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n" + mcpServer, ".mcp.json": ownMCPConfig})
}

func withBundle(files map[string]string) func(p *dryRunProject) {
	return func(p *dryRunProject) {
		p.write(map[string]string{"apm.yml": interruptHead, ".mcp.json": ownMCPConfig, "b/plugin.json": `{"name":"b","version":"1.0.0"}`,
			"b/.mcp.json": `{"mcpServers":{"added":{"transport":"stdio","command":"run"}}}`})
		p.write(files)
	}
}

func withBundleArchive(p *dryRunProject) {
	withBundle(nil)(p)
	out, err := os.Create(filepath.Join(p.dir, "b.zip"))
	if err != nil {
		p.t.Fatal(err)
	}
	defer out.Close()
	w := zip.NewWriter(out)
	for _, name := range []string{"plugin.json", ".mcp.json"} {
		f, err := w.Create("b/" + name)
		if err != nil {
			p.t.Fatal(err)
		}
		if _, err := f.Write([]byte(p.file("b/" + name))); err != nil {
			p.t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		p.t.Fatal(err)
	}
}

func withInstructions(p *dryRunProject) {
	p.write(map[string]string{"apm.yml": interruptHead, ".apm/instructions/a.instructions.md": "one\n", ".apm/instructions/b.instructions.md": "two\n"})
}

func withGlobalSkillOn(targets string) func(p *dryRunProject) {
	return func(p *dryRunProject) {
		withGlobalSkill(p)
		p.must("global", "install", "./sk", "--target", targets)
	}
}

func withoutSkillLinks(p *dryRunProject) {
	withGlobalSkillOn("claude")(p)
	if err := os.RemoveAll(filepath.Join(p.home, ".claude", "skills")); err != nil {
		p.t.Fatal(err)
	}
}

func withoutClaudeFiles(p *dryRunProject) {
	withInstalled(p)
	if err := os.RemoveAll(filepath.Join(p.dir, ".claude")); err != nil {
		p.t.Fatal(err)
	}
}

const interruptStdio = "      registry: false\n      transport: stdio\n      command: run\n"

func withHooksAndServers(p *dryRunProject) {
	interruptPackage(p, "lib/a", "a")
	p.write(map[string]string{
		"apm.yml":                  interruptHead + "dependencies:\n  apm:\n    - ./lib/a\n  mcp:\n    - name: s\n" + interruptStdio,
		"lib/a/.apm/hooks/h.json":  hookSourceText("Stop", "echo a"),
		".apm/hooks/own.json":      hookSourceText("Stop", "echo own"),
		".apm/agents/own.agent.md": "---\nname: own\ndescription: d\n---\nbody\n",
	})
	p.must("install")
}

func withoutDeployedHooksAndServers(p *dryRunProject) {
	withHooksAndServers(p)
	for _, gone := range []string{".claude", ".codex", ".mcp.json"} {
		if err := os.RemoveAll(filepath.Join(p.dir, gone)); err != nil {
			p.t.Fatal(err)
		}
	}
}

func trialWrites() map[string]func(p *dryRunProject) {
	return map[string]func(p *dryRunProject){
		"a changed hook": func(p *dryRunProject) {
			withHooksAndServers(p)
			p.write(map[string]string{".apm/hooks/own.json": hookSourceText("Stop", "echo changed")})
		},
		"a file that is gone": func(p *dryRunProject) {
			withHooksAndServers(p)
			if err := os.Remove(filepath.Join(p.dir, ".apm", "agents", "own.agent.md")); err != nil {
				p.t.Fatal(err)
			}
		},
		"an MCP server that is gone": func(p *dryRunProject) {
			withHooksAndServers(p)
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "- name: s\n", "- name: other\n", 1)})
		},
	}
}

func installedWithoutLock(p *dryRunProject) {
	withInstalled(p)
	if err := os.Remove(filepath.Join(p.dir, "apm.lock.yaml")); err != nil {
		p.t.Fatal(err)
	}
}

func TestUninstallDryRunWithoutLockNeverBeginsToWrite(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, nil)
	installedWithoutLock(p)
	args := []string{"uninstall", "./lib/a", "--dry-run"}
	want := p.run(args...)
	if want.code != 0 || !strings.Contains(want.stdout, ".claude/agents/a.md") {
		t.Fatal(want.text())
	}
	for how := range interruptions {
		if code, text := p.interruptedAt(finishLimit, "write", how, args...); code != 0 || text != want.text() {
			t.Errorf("exit %d, want uninterrupted preview: %s", code, text)
		}
	}
}

func interruptedTrials() (reads []interruptedRead) {
	for name, setup := range trialWrites() {
		reads = append(reads, interruptedRead{"update --dry-run with " + name, setup, []string{"update", "--dry-run"}, []string{"proj/apm_modules/_local/a/apm.yml"}})
	}
	return reads
}

func TestUpdateDryRun_NeverBeginsToWrite(t *testing.T) {
	t.Parallel()
	for name, setup := range trialWrites() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, nil)
			setup(p)
			want := p.run("update", "--dry-run")
			if want.code != 0 || !strings.Contains(want.stdout, "Update plan") {
				t.Fatalf("exit = %d, want 0 and a plan\n%s", want.code, want.text())
			}
			for how := range interruptions {
				if code, text := p.interruptedAt(finishLimit, "write", how, "update", "--dry-run"); code != 0 || text != want.text() {
					t.Errorf("exit = %d, want 0 and the plan, because nothing is written in the project:\n%s", code, text)
				}
			}
		})
	}
}

func interruptedReads() []interruptedRead {
	args := func(a ...string) []string { return a }
	const global = "home/.apm/global/"
	marketplaceRead := args("proj/lib/a/apm.yml")
	if runtime.GOOS == "windows" {
		marketplaceRead = args("proj/.claude-plugin/plugin.json", "proj/.claude-plugin/marketplace.json")
	}
	return []interruptedRead{
		{"compile", withInstructions, args("compile"), args("proj/.apm/instructions/b.instructions.md")},
		{"compile over its own output", func(p *dryRunProject) {
			withInstructions(p)
			p.must("compile")
			p.write(map[string]string{".apm/instructions/b.instructions.md": "changed\n"})
		}, args("compile"), args("proj/.apm/instructions/b.instructions.md")},
		{"compile with nothing to change", func(p *dryRunProject) {
			withInstructions(p)
			p.must("compile")
		}, args("compile"), args("proj/.apm/instructions/b.instructions.md")},
		{"pack", withPack, args("pack"), args("proj/.apm/agents/own.agent.md")},
		{"pack over its own output", func(p *dryRunProject) {
			withPack(p)
			p.must("pack")
		}, args("pack"), args("proj/.apm/agents/own.agent.md")},
		{"pack --archive", withPack, args("pack", "--archive"), args("proj/.apm/agents/own.agent.md")},
		{"pack of a marketplace alone", func(p *dryRunProject) {
			withPack(p)
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "dependencies:\n  apm: []\n", "", 1)})
			p.must("pack")
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "      version: 1.0.0", "      version: 1.1.0", 1)})
		}, args("pack"), marketplaceRead},
		{"pack of a plugin manifest alone", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead + "description: d\nlicense: MIT\n", ".mcp.json": ownMCPConfig})
		}, args("pack"), args("proj/.mcp.json")},
		{"install of MCP servers alone", withMCPServer, args("install"), args("proj/.mcp.json")},
		{"install of a package that was there", withInstalled, args("install"),
			args("proj/lib/a/.apm/instructions/a.instructions.md", "proj/apm.yml", "proj/.claude/rules/a.md")},
		{"update of MCP servers alone", withMCPServer, args("update"), args("proj/.mcp.json")},
		{"install --mcp of a server that apm.yml has", withMCPServer, args("install", "--mcp", "added", "--", "run"), args("proj/.mcp.json")},
		{"frozen install", withoutClaudeFiles, args("install", "--frozen"), args(
			"proj/apm_modules/_local/a/.apm/instructions/a.instructions.md", "proj/apm.yml", "proj/apm_modules/_local/a/.apm/instructions/a.instructions.md")},
		{"frozen install of hooks and MCP servers", withoutDeployedHooksAndServers, args("install", "--frozen"), args(
			"proj/.apm/agents/own.agent.md", "proj/apm.yml", "proj/.apm/agents/own.agent.md")},
		{"install of a bundle", withBundle(map[string]string{"b/agents/a.md": "agent\n"}), args("install", "./b", "--target", "claude"), args("proj/b/.mcp.json")},
		{"install of a bundle that has MCP servers alone", withBundle(nil), args("install", "./b", "--target", "claude"), args("proj/.mcp.json")},
		{"install of a bundle archive", withBundleArchive, args("install", "./b.zip", "--target", "claude"), args("proj/.mcp.json")},
		{"uninstall", withInstalled, args("uninstall", "./lib/a"), args("proj/.agents/skills/a/SKILL.md")},
		{"uninstall of hooks", withHooksAndServers, args("uninstall", "./lib/a"), args("proj/.apm/agents/own.agent.md", "proj/.agents/skills/a/SKILL.md")},
		{"marketplace add", func(p *dryRunProject) {
			withLocalMarketplace(p)
			p.must("marketplace", "add", "./mk", "--name", "other")
		}, args("marketplace", "add", "./mk", "--name", "mk"), args("home/.apm/marketplaces.json")},
		{"marketplace add to the project", withHomeMarketplace, args("marketplace", "add", "~/mk", "--scope", "project"), args("proj/apm.yml", "home/mk/marketplace.json", "proj/apm.yml")},
		{"marketplace remove", func(p *dryRunProject) {
			withLocalMarketplace(p)
			p.must("marketplace", "add", "./mk", "--name", "mk")
		}, args("marketplace", "remove", "mk", "-y"), args("home/.apm/marketplaces.json")},
		{"experimental enable", func(p *dryRunProject) { p.inHome(".apm/config.json", `{"experimental":{}}`) }, args("experimental", "enable", "registries"), args("home/.apm/config.json")},
		{"experimental disable", func(p *dryRunProject) { p.inHome(".apm/config.json", `{"experimental":{"registries":true}}`) }, args("experimental", "disable", "registries"), args("home/.apm/config.json")},
		{"marketplace init", func(p *dryRunProject) { p.write(map[string]string{"apm.yml": interruptHead}) }, args("marketplace", "init"), args("proj/apm.yml")},
		{"marketplace migrate", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead, "marketplace.yml": "name: mk\nowner:\n  name: o\npackages:\n  - name: a\n    source: ./lib/a\n    version: 1.0.0\n"})
		}, args("marketplace", "migrate", "-y"), args("proj/apm.yml")},
		{"marketplace package set", withPack, args("marketplace", "package", "set", "a", "--version", "1.1.0"), args("proj/apm.yml")},
		{"global install", withGlobalSkillOn("codex"), args("global", "install", "./sk", "--target", "claude"), args(global + "state.json")},
		{"global install of the first skill", withGlobalSkill, args("global", "install", "./sk", "--target", "claude"), args("proj/sk/ref/a.md")},
		{"global upgrade", func(p *dryRunProject) {
			withGlobalSkillOn("claude,codex")(p)
			p.write(map[string]string{"sk/ref/a.md": "changed\n"})
		}, args("global", "upgrade", "sk"), args("proj/sk/ref/a.md")},
		{"global enable", withGlobalSkillOn("claude"), args("global", "enable", "sk", "--target", "codex"), args(global + "state.json")},
		{"global disable", withGlobalSkillOn("claude,codex"), args("global", "disable", "sk", "--target", "codex"), args(global + "state.json")},
		{"global uninstall", withGlobalSkillOn("claude,codex"), args("global", "uninstall", "sk"), args(global + "state.json")},
		{"global doctor --fix", withoutSkillLinks, args("global", "doctor", "--fix"), args(global + "state.json")},
	}
}

func withLinkedAndCopiedSkills(p *dryRunProject) {
	p.write(map[string]string{"aa/SKILL.md": "---\nname: aa\ndescription: d\n---\nx\n", "zz/SKILL.md": "---\nname: zz\ndescription: d\n---\nx\n", "zz/ref/a.md": "a\n"})
	p.must("global", "install", "./aa", "--link", "--target", "claude")
	p.must("global", "install", "./zz", "--target", "claude")
}

func interruptedUpgrades() []interruptedRead {
	args := func(a ...string) []string { return a }
	last := args("proj/zz/ref/a.md")
	return []interruptedRead{
		{"global upgrade --all after a linked skill", withLinkedAndCopiedSkills, args("global", "upgrade", "--all"), last},
		{"global upgrade of named skills after a linked one", withLinkedAndCopiedSkills, args("global", "upgrade", "aa", "zz"), last},
		{"global upgrade --all --check after a linked skill", withLinkedAndCopiedSkills, args("global", "upgrade", "--all", "--check"), last},
		{"update -g after a linked skill", withLinkedAndCopiedSkills, args("update", "-g"), last},
	}
}

func withBundleSources(p *dryRunProject) {
	p.write(map[string]string{"apm.yml": "name: p\nversion: 1.0.0\ndescription: d\nlicense: MIT\ndependencies:\n  apm: []\n", ".apm/agents/own.agent.md": "---\nname: own\ndescription: d\n---\nbody\n"})
}

func withSkillGroup(p *dryRunProject) {
	withGlobalSkillOn("claude")(p)
	p.write(map[string]string{"s2/SKILL.md": "---\nname: s2\ndescription: d\n---\nx\n"})
	p.must("global", "install", "./s2", "--target", "claude")
	p.must("global", "group", "create", "g", "sk")
	p.must("global", "group", "create", "e")
	p.must("global", "enable", "--group", "g", "--target", "codex")
}

func withLegacyMarketplace(p *dryRunProject) {
	interruptPackage(p, "lib/a", "a")
	p.write(map[string]string{"apm.yml": interruptHead, "marketplace.yml": "name: mk\nowner:\n  name: o\npackages:\n  - name: a\n    source: ./lib/a\n    version: 1.0.0\n"})
}

func withRegisteredMarketplace(p *dryRunProject) {
	withLocalMarketplace(p)
	p.must("marketplace", "add", "./mk", "--name", "mk")
}

func interruptedLooks() []interruptedRead {
	args := func(a ...string) []string { return a }
	const global, catalog = "home/.apm/global/", "proj/mk/.claude-plugin/marketplace.json"
	twoOutputs := args("proj/.claude-plugin/marketplace.json", "proj/.agents/plugins/marketplace.json", "proj/.claude-plugin/marketplace.json")
	if runtime.GOOS == "windows" {
		twoOutputs = append(twoOutputs, "proj/.agents/plugins/marketplace.json", "proj/.claude-plugin/marketplace.json")
	}
	withFlag := func(p *dryRunProject) { p.inHome(".apm/config.json", `{"experimental":{"registries":true}}`) }
	return []interruptedRead{
		{"validate", func(p *dryRunProject) { p.write(map[string]string{"apm.yml": "name: p\nversion: one\n"}) }, args("validate", "apm.yml"), args("proj/apm.yml")},
		{"normalize", withInstalled, args("normalize", "apm.yml"), args("proj/apm.yml")},
		{"deps list", withInstalled, args("deps", "list"), args("proj/apm_modules/_local/a/apm.yml")},
		{"deps list --all", withInstalled, args("deps", "list", "--all"), args("proj/apm_modules/_local/a/apm.yml")},
		{"deps list of a broken lock", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"apm.lock.yaml": "a: [\n"})
		}, args("deps", "list"), args("proj/apm.lock.yaml")},
		{"deps list of a broken package", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"apm_modules/_local/a/apm.yml": "a: [\n"})
		}, args("deps", "list"), args("proj/apm_modules/_local/a/apm.yml")},
		{"deps tree", withInstalled, args("deps", "tree"), args("proj/apm.lock.yaml")},
		{"audit", withInstalled, args("audit"), args("proj/.claude/rules/a.md")},
		{"audit of a changed file", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{".claude/rules/a.md": "changed\n"})
		}, args("audit"), args("proj/.claude/rules/a.md")},
		{"audit from its lock", withInstalled, args("audit"), args("proj/apm.lock.yaml")},
		{"audit --content", withInstalled, args("audit", "--content"), args("proj/.claude/rules/a.md")},
		{"experimental list", withFlag, args("experimental", "list"), args("home/.apm/config.json")},
		{"compile without instructions", func(p *dryRunProject) { p.write(map[string]string{"apm.yml": interruptHead}) }, args("compile"), args("proj/apm.yml")},
		{"install of nothing with a lock", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n", "apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\n"})
		}, args("install"), args("proj/apm.lock.yaml")},
		{"install of a package that apm.yml has", withInstalled, args("install", "./lib/a"), args("proj/apm.yml")},
		{"install without a target", func(p *dryRunProject) {
			interruptPackage(p, "lib/a", "a")
			p.write(map[string]string{"apm.yml": "name: p\nversion: 1.0.0\ndependencies:\n  apm:\n    - ./lib/a\n", "apm.lock.yaml": "lockfile_version: '1'\ndependencies: []\n"})
		}, args("install"), args("proj/apm.lock.yaml")},
		{"install of a bundle without a lock", withBundle(nil), args("install", "./b", "--target", "claude"), args("proj/b/plugin.json")},
		{"install of a bundle without a target", func(p *dryRunProject) {
			withBundle(nil)(p)
			p.write(map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n"})
		}, args("install", "./b"), args("proj/apm.yml")},
		{"install of a changed bundle", func(p *dryRunProject) {
			withBundleSources(p)
			p.must("pack")
			p.write(map[string]string{"build/p-1.0.0/agents/own.agent.md": "changed\n"})
		}, args("install", "./build/p-1.0.0", "--target", "claude"), args("proj/build/p-1.0.0/agents/own.agent.md")},
		{"install of nothing", func(p *dryRunProject) { p.write(map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n"}) }, args("install"), args("proj/apm.yml")},
		{"plugin validate", func(p *dryRunProject) { p.write(map[string]string{"plugin.json": `{"name":"b","version":"1.0.0"}`}) }, args("plugin", "validate"), args("proj/plugin.json")},
		{"marketplace list", withRegisteredMarketplace, args("marketplace", "list"), args("home/.apm/marketplaces.json")},
		{"marketplace add of what the project has", func(p *dryRunProject) {
			withHomeMarketplace(p)
			p.must("marketplace", "add", "~/mk", "--scope", "project")
		}, args("marketplace", "add", "~/mk", "--scope", "project"), args("proj/apm.yml", "home/mk/marketplace.json", "proj/apm.yml")},
		{"marketplace browse", withRegisteredMarketplace, args("marketplace", "browse", "mk"), args(catalog)},
		{"marketplace update of one", withRegisteredMarketplace, args("marketplace", "update", "mk"), args(catalog)},
		{"marketplace update of all", withRegisteredMarketplace, args("marketplace", "update"), args(catalog)},
		{"marketplace update from its registry", withRegisteredMarketplace, args("marketplace", "update"), args("home/.apm/marketplaces.json")},
		{"marketplace validate", withRegisteredMarketplace, args("marketplace", "validate", "mk"), args(catalog)},
		{"marketplace audit", withRegisteredMarketplace, args("marketplace", "audit", "mk", "--verbose"), args("proj/mk/pk/apm.yml")},
		{"marketplace audit of the catalog", withRegisteredMarketplace, args("marketplace", "audit", "mk", "--verbose"), args(catalog)},
		{"search", withRegisteredMarketplace, args("search", "pk@mk"), args(catalog)},
		{"marketplace check", withPack, args("marketplace", "check", "--verbose"), args("proj/apm.yml")},
		{"marketplace package add", withPack, args("marketplace", "package", "add", "./lib/b", "--name", "b", "--version", "1.0.0"), args("proj/apm.yml")},
		{"marketplace package remove", withPack, args("marketplace", "package", "remove", "a", "-y"), args("proj/apm.yml")},
		{"marketplace check of a marketplace.yml", withLegacyMarketplace, args("marketplace", "check"), args("proj/marketplace.yml")},
		{"marketplace outdated of a marketplace.yml", withLegacyMarketplace, args("marketplace", "outdated"), args("proj/marketplace.yml")},
		{"marketplace package update of a marketplace.yml", withLegacyMarketplace, args("marketplace", "package", "update"), args("proj/marketplace.yml")},
		{"pack --dry-run of a marketplace.yml", func(p *dryRunProject) {
			withLegacyMarketplace(p)
			p.must("pack")
		}, args("pack", "--dry-run"), args("proj/.claude-plugin/marketplace.json")},
		{"marketplace outdated", withPack, args("marketplace", "outdated"), args("proj/apm.yml")},
		{"marketplace package update", withPack, args("marketplace", "package", "update", "a"), args("proj/apm.yml")},
		{"marketplace migrate --dry-run", withLegacyMarketplace, args("marketplace", "migrate", "--dry-run"), args("proj/marketplace.yml")},
		{"doctor", func(p *dryRunProject) {
			withPack(p)
			p.env = append(p.env, "PATH="+p.tmp)
		}, args("doctor"), args("proj/apm.yml")},
		{"pack --dry-run", withPack, args("pack", "--dry-run"), args("proj/lib/a/apm.yml")},
		{"pack --dry-run of a plugin manifest", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead, ".mcp.json": `{"mcpServers":{"mine":{"command":"own","env":{"API_TOKEN":"secret-value"}}}}`})
		}, args("pack", "--dry-run"), args("proj/.mcp.json")},
		{"pack without a license", func(p *dryRunProject) { p.write(map[string]string{"apm.yml": interruptHead}) }, args("pack"), args("proj/apm.yml")},
		{"pack of a bundle without a plugin.json", withBundleSources, args("pack"), args("proj/.apm/agents/own.agent.md")},
		{"pack of a bundle with a broken plugin.json", func(p *dryRunProject) {
			withBundleSources(p)
			p.write(map[string]string{"plugin.json": "{"})
		}, args("pack"), args("proj/plugin.json")},
		{"pack of a bundle with hidden characters", func(p *dryRunProject) {
			withBundleSources(p)
			p.write(map[string]string{".apm/agents/own.agent.md": "---\nname: own\ndescription: d\n---\nbo\u200bdy\n"})
		}, args("pack"), args("proj/.apm/agents/own.agent.md")},
		{"install with no ref to record", func(p *dryRunProject) {
			p.write(map[string]string{"apm.yml": interruptHead + "dependencies:\n  apm: []\n"})
			p.must("install")
			p.inHome(".apm/cache/marketplace/version-pins.json", "{}")
		}, args("install"), args("home/.apm/cache/marketplace/version-pins.json")},
		{"pack of a bundle with a secret", func(p *dryRunProject) {
			withBundleSources(p)
			p.write(map[string]string{".mcp.json": `{"mcpServers":{"mine":{"command":"own","env":{"API_TOKEN":"secret-value"}}}}`})
		}, args("pack"), args("proj/.mcp.json")},
		{"pack --dry-run over a file of the user", func(p *dryRunProject) {
			withPack(p)
			p.write(map[string]string{".claude-plugin/marketplace.json": "{"})
		}, args("pack", "--dry-run"), args("proj/.claude-plugin/marketplace.json")},
		{"pack --check-clean without a marketplace", func(p *dryRunProject) {
			withBundleSources(p)
			p.write(map[string]string{".mcp.json": ownMCPConfig})
		}, args("pack", "--check-clean"), args("proj/.mcp.json", "proj/apm.yml")},
		{"pack --check-versions of the packages", withPack, args("pack", "--dry-run", "--check-versions"), args("proj/lib/a/apm.yml", "proj/apm.yml", "proj/lib/a/apm.yml")},
		{"pack --check-clean of the outputs", func(p *dryRunProject) {
			withPack(p)
			p.must("pack")
		}, args("pack", "--check-clean"), args("proj/.claude-plugin/marketplace.json", "proj/apm.yml", "proj/.claude-plugin/marketplace.json")},
		{"pack --dry-run of two outputs", func(p *dryRunProject) {
			withPack(p)
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "  packages:\n", "  outputs: [claude, codex]\n  packages:\n    - name: b\n      source: ./lib/a\n      version: 1.0.0\n      category: c\n", 1) + "      category: c\n"})
			p.must("pack")
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "    - name: b\n      source: ./lib/a\n      version: 1.0.0\n      category: c\n", "", 1)})
		}, args("pack", "--dry-run"), twoOutputs},
		{"pack --json", withPack, args("pack", "--json"), args("proj/.apm/agents/own.agent.md")},
		{"pack --check-clean", func(p *dryRunProject) {
			withPack(p)
			p.must("pack")
		}, args("pack", "--check-clean", "--check-versions"), args("proj/.claude-plugin/marketplace.json")},
		{"update of a package that changed", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"lib/a/.apm/instructions/a.instructions.md": "changed\n"})
		}, args("update"), args("proj/lib/a/.apm/instructions/a.instructions.md")},
		{"update --dry-run", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"lib/a/.apm/instructions/a.instructions.md": "changed\n"})
		}, args("update", "--dry-run"), args("proj/lib/a/.apm/instructions/a.instructions.md")},
		{"update --dry-run without a target", func(p *dryRunProject) {
			withInstalled(p)
			p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "targets: [claude, codex]\n", "", 1), "lib/a/.apm/instructions/a.instructions.md": "changed\n"})
			for _, dir := range []string{".claude", ".codex", ".agents"} {
				if err := os.RemoveAll(filepath.Join(p.dir, dir)); err != nil {
					p.t.Fatal(err)
				}
			}
		}, args("update", "--dry-run"), args("proj/lib/a/.apm/instructions/a.instructions.md")},
		{"update --dry-run that compares the files", withInstalled, args("update", "--dry-run"), args("proj/apm_modules/_local/a/apm.yml")},
		{"update --dry-run of MCP servers alone", withMCPServer, args("update", "--dry-run"), args("proj/.mcp.json")},
		{"uninstall without lock", installedWithoutLock, args("uninstall", "./lib/a"), args("proj/apm_modules/_local/a/.apm/agents/a.agent.md")},
		{"uninstall --dry-run without lock", installedWithoutLock, args("uninstall", "./lib/a", "--dry-run"), args("proj/apm_modules/_local/a/.apm/agents/a.agent.md")},
		{"uninstall --dry-run", withInstalled, args("uninstall", "./lib/a", "--dry-run"), args("proj/apm.lock.yaml")},
		{"global install of a package with notes", func(p *dryRunProject) {
			withGlobalSkillOn("codex")(p)
			p.write(map[string]string{"sk/.apm/agents/x.agent.md": "---\nname: x\ndescription: d\n---\nx\n"})
		}, args("global", "install", "./sk", "--target", "claude"), args(global + "state.json")},
		{"update -g of a named skill", withGlobalSkillOn("claude"), args("update", "-g", "sk"), args(global + "state.json")},
		{"uninstall -g", withGlobalSkillOn("claude"), args("uninstall", "-g", "sk"), args(global + "state.json")},
		{"global list", withGlobalSkillOn("claude"), args("global", "list"), args(global + "state.json")},
		{"global list --json", withGlobalSkillOn("claude"), args("global", "list", "--json"), args(global + "state.json")},
		{"global group list", withGlobalSkillOn("claude"), args("global", "group", "list"), args(global + "config.yaml")},
		{"global group list --json", withSkillGroup, args("global", "group", "list", "--json"), args(global + "config.yaml")},
		{"global group add", withSkillGroup, args("global", "group", "add", "g", "s2"), args(global + "config.yaml")},
		{"global group remove", withSkillGroup, args("global", "group", "remove", "g", "sk"), args(global + "config.yaml")},
		{"global group delete", withSkillGroup, args("global", "group", "delete", "e"), args(global + "config.yaml")},
		{"global enable --group", withSkillGroup, args("global", "enable", "--group", "g", "--target", "claude"), args(global + "config.yaml")},
		{"global disable --group", withSkillGroup, args("global", "disable", "--group", "g", "--target", "codex"), args(global + "config.yaml")},
		{"global group create", withGlobalSkillOn("claude"), args("global", "group", "create", "g", "sk"), args(global + "config.yaml")},
		{"global rollback", func(p *dryRunProject) {
			withGlobalSkillOn("claude")(p)
			p.write(map[string]string{"sk/ref/a.md": "changed\n"})
			p.must("global", "upgrade", "sk")
		}, args("global", "rollback", "sk"), args(global + "state.json")},
		{"global gc", withGlobalSkillOn("claude"), args("global", "gc"), args(global + "state.json")},
		{"global doctor", withGlobalSkillOn("claude"), args("global", "doctor"), args(global + "state.json")},
		{"global doctor --json", withGlobalSkillOn("claude"), args("global", "doctor", "--json"), args(global + "state.json")},
	}
}

func TestInterrupt_WhileACommandReads(t *testing.T) {
	t.Parallel()
	if !watchesOpens {
		t.Skip("this system does not tell when a file is opened")
	}
	for _, tc := range slices.Concat(interruptedReads(), interruptedUpgrades(), interruptedLooks(), interruptedTrials()) {
		for how := range interruptions {
			t.Run(tc.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				if tc.name == "plugin validate" && runtime.GOOS != "windows" {
					t.Skip("plugin validate opens its manifest with O_NONBLOCK, so a lease does not hold it")
				}
				whole := newDryRunProject(t, nil)
				tc.setup(whole)
				res := whole.run(tc.args...)
				if res.text() == "" {
					t.Fatalf("exit = %d, and it printed nothing", res.code)
				}
				p := newDryRunProject(t, nil)
				tc.setup(p)
				before := p.result()

				var reads []string
				for _, rel := range tc.reads {
					reads = append(reads, filepath.Join(filepath.Dir(p.dir), filepath.FromSlash(rel)))
				}
				p.env = append(p.env, childInterruptEnv+"_FILES="+strings.Join(reads, string(filepath.ListSeparator)))
				code, text := p.interruptedAt(stopLimit, "read", how, tc.args...)
				if code != 130 {
					t.Errorf("exit = %d, want 130\n%s", code, text)
				}
				sameResult(t, "a command that was interrupted while it read", withoutLock(p.result()), withoutLock(before))
				p.noTemporaryFiles("a command that was interrupted while it read")
				if _, late, found := strings.Cut(text, interruptedHere); !found || late != "" {
					t.Errorf("a command that was interrupted while it read printed this after the interrupt, want nothing:\n%s\nthe whole output:\n%s", late, text)
				}
			})
		}
	}
}

func TestInterrupt_BeforeTheCommandRuns(t *testing.T) {
	t.Parallel()
	for how := range interruptions {
		for _, args := range [][]string{{"--help"}, {"--version"}, {"completion", "bash"}, {"plugin", "validate"}, {"install"}, {"no-such-command"}, {"marketplace", "add", "./mk"}, {"init", "-y"}, {"plugin", "init", "-y"}} {
			t.Run(strings.Join(args, " ")+"/"+how, func(t *testing.T) {
				t.Parallel()
				p := newDryRunProject(t, nil)
				if code, text := p.interruptedAt(stopLimit, "start", how, args...); code != 130 || text != "" {
					t.Errorf("exit = %d, want 130 and no output:\n%s", code, text)
				}
			})
		}
	}
}

var temporaryName = regexp.MustCompile(`\.tmp$|^\.apm-|^stage-|^staging$`)

func mustWatchOpens(path string) *openWatch {
	watch, err := watchOpens(path)
	if err != nil {
		panic(fmt.Errorf("watch %s: %w", path, err))
	}
	return watch
}

func placesIn(roots ...string) map[string]fs.FileInfo {
	places := map[string]fs.FileInfo{}
	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if temporaryName.MatchString(entry.Name()) {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if info, err := entry.Info(); err == nil {
				places[path] = info
			}
			return nil
		})
	}
	return places
}

func stamp(info fs.FileInfo) string {
	if info.IsDir() {
		return info.Mode().String()
	}
	return fmt.Sprintf("%s-%d-%d", info.Mode(), info.Size(), info.ModTime().UnixNano())
}

func samePlaces(a, b map[string]fs.FileInfo) bool {
	if len(a) != len(b) {
		return false
	}
	for path, was := range a {
		if now := b[path]; now == nil || stamp(was) != stamp(now) {
			return false
		}
	}
	return true
}

func reportReadsBeforeAChange(report string) {
	project, err := os.Getwd()
	if err != nil {
		panic(err)
	}
	roots := []string{project, os.Getenv("HOME")}
	before := placesIn(roots...)
	watches := map[string]*openWatch{}
	for path, info := range before {
		if info.Mode().IsRegular() {
			if watch, err := watchOpens(path); err == nil {
				watches[path] = watch
			}
		}
	}
	log, err := os.Create(report)
	if err != nil {
		panic(err)
	}
	if _, err := log.WriteString("watching\n"); err != nil {
		panic(err)
	}
	go func() {
		for {
			for path, watch := range watches {
				if !watch.opened() {
					continue
				}
				if samePlaces(before, placesIn(roots...)) {
					if _, err := log.WriteString(stamp(before[path]) + " " + path + "\n"); err != nil {
						panic(err)
					}
				}
				watch.release()
				delete(watches, path)
			}
		}
	}()
}

func TestBeginWrite_NothingIsReadBeforeTheFirstChange(t *testing.T) {
	t.Parallel()
	if !watchesOpens {
		t.Skip("this system does not tell when a file is opened")
	}
	cases := interruptedWrites()
	for _, read := range interruptedReads() {
		cases = append(cases, interruptedWrite{name: "reads of " + read.name, setup: read.setup, args: read.args})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, nil)
			tc.setup(p)
			report := filepath.Join(t.TempDir(), "reads")
			env := p.env
			p.env = append(env[:len(env):len(env)], childWatchEnv+"="+report)
			res := p.run(tc.args...)
			p.env = env
			if res.code != 0 {
				t.Fatalf("exit = %d\n%s", res.code, res.text())
			}
			after := placesIn(p.dir, p.home)
			text, err := os.ReadFile(report)
			if err != nil {
				if tc.name == "reads of compile with nothing to change" {
					return
				}
				t.Fatalf("the command did not begin to write: %v\n%s", err, res.text())
			}
			for line := range strings.Lines(strings.TrimPrefix(string(text), "watching\n")) {
				was, path, _ := strings.Cut(strings.TrimSpace(line), " ")
				if now := after[path]; now != nil && stamp(now) == was {
					t.Errorf("it read %s after it began to write and before it changed anything", path)
				}
			}
		})
	}
}

func TestMarketplaceInit_StoppedMakesNoManifest(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer gitops.UseContext(ctx)()
	cancel()
	cmd := marketplaceInitCmd()
	cmd.SetArgs([]string{})
	if err := cmd.Execute(); !errors.Is(err, gitops.ErrInterrupted) {
		t.Errorf("an interrupted marketplace init = %v, want ErrInterrupted", err)
	}
	if left, err := os.ReadDir("."); err != nil || len(left) > 0 {
		t.Errorf("an interrupted marketplace init left %v (%v)", left, err)
	}
}
