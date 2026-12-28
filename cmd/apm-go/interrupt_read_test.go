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

func withoutClaudeFiles(p *dryRunProject) {
	withInstalled(p)
	if err := os.RemoveAll(filepath.Join(p.dir, ".claude")); err != nil {
		p.t.Fatal(err)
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
		{"install of a bundle", withBundle(map[string]string{"b/agents/a.md": "agent\n"}), args("install", "./b", "--target", "claude"), args("proj/b/.mcp.json")},
		{"install of a bundle that has MCP servers alone", withBundle(nil), args("install", "./b", "--target", "claude"), args("proj/.mcp.json")},
		{"install of a bundle archive", withBundleArchive, args("install", "./b.zip", "--target", "claude"), args("proj/.mcp.json")},
		{"uninstall", withInstalled, args("uninstall", "./lib/a"), args("proj/.agents/skills/a/SKILL.md")},
		{"marketplace add", func(p *dryRunProject) {
			withLocalMarketplace(p)
			p.must("marketplace", "add", "./mk", "--name", "other")
		}, args("marketplace", "add", "./mk", "--name", "mk"), args("home/.apm/marketplaces.json")},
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
		{"global doctor --fix", func(p *dryRunProject) {
			withGlobalSkillOn("claude")(p)
			if err := os.RemoveAll(filepath.Join(p.home, ".claude", "skills")); err != nil {
				p.t.Fatal(err)
			}
		}, args("global", "doctor", "--fix"), args(global + "state.json")},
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

func TestInterrupt_WhileACommandReads(t *testing.T) {
	t.Parallel()
	if !watchesOpens {
		t.Skip("this system does not tell when a file is opened")
	}
	for _, tc := range slices.Concat(interruptedReads(), interruptedUpgrades()) {
		for how := range interruptions {
			t.Run(tc.name+"/"+how, func(t *testing.T) {
				t.Parallel()
				whole := newDryRunProject(t, nil)
				tc.setup(whole)
				res := whole.run(tc.args...)
				if res.code != 0 || res.text() == "" {
					t.Fatalf("exit = %d, want 0 and a result\n%s", res.code, res.text())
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
