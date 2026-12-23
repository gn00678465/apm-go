package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const brokenCodexConfig = "[mcp_servers\n"

func staleServerProject(t *testing.T) *dryRunProject {
	t.Helper()
	p := newDryRunProject(t, map[string]string{
		"apm.yml":                         staleMCPManifest("claude, codex", "foo-mcp") + "  apm:\n  - ./dep\n",
		"dep/apm.yml":                     "name: dep\nversion: 1.0.0\n",
		"dep/.apm/agents/one.agent.md":    "---\nname: one\ndescription: d\n---\nfirst\n",
		"dep/.apm/agents/gone.agent.md":   "---\nname: gone\ndescription: d\n---\ngone\n",
		"extra/apm.yml":                   "name: extra\nversion: 1.0.0\n",
		"extra/.apm/agents/more.agent.md": "---\nname: more\ndescription: d\n---\nmore\n",
	})
	p.install()
	if err := os.Remove(filepath.Join(p.dir, "dep", ".apm", "agents", "gone.agent.md")); err != nil {
		t.Fatal(err)
	}
	p.write(map[string]string{
		"apm.yml":                      staleMCPManifest("claude, codex", "new-mcp") + "  apm:\n  - ./dep\n",
		"dep/.apm/agents/one.agent.md": "---\nname: one\ndescription: d\n---\nsecond\n",
		"dep/.apm/agents/two.agent.md": "---\nname: two\ndescription: d\n---\ntwo\n",
	})
	return p
}

func (p *dryRunProject) file(rel string) string {
	p.t.Helper()
	data, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(rel)))
	if err != nil && !os.IsNotExist(err) {
		p.t.Fatal(err)
	}
	return string(data)
}

func (p *dryRunProject) lockRecordsTheAgentsOnDisk() {
	p.t.Helper()
	lock := p.file("apm.lock.yaml")
	for _, name := range []string{"one", "two", "gone", "more"} {
		rel := ".claude/agents/" + name + ".md"
		if onDisk := p.file(rel) != ""; onDisk != strings.Contains(lock, rel+": sha256:") {
			p.t.Errorf("%s on disk: %v, but the lock says otherwise:\n%s", rel, onDisk, lock)
		}
	}
}

func TestStaleMCPCleanupFailure_LockRecordsWhatWasDeployed(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"install", []string{"install"}},
		{"install a package", []string{"install", "./extra"}},
		{"update", []string{"update"}},
		{"update a package", []string{"update", "_local/dep"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clean := staleServerProject(t)
			config := clean.file(".codex/config.toml")
			if res := clean.run(tc.args...); res.code != 0 {
				t.Fatalf("exit %d\n%s", res.code, res.text())
			}

			p := staleServerProject(t)
			p.write(map[string]string{".codex/config.toml": brokenCodexConfig})
			ymlBefore := p.file("apm.yml")
			res := p.run(tc.args...)
			if res.code != 1 || strings.Count(res.stdout, " x ") != 1 || !strings.Contains(res.stdout, " x MCP cleanup failed for Codex CLI config: ") {
				t.Fatalf("exit %d, want 1 and one MCP cleanup error line\n%s", res.code, res.text())
			}
			if strings.Contains(res.stdout, "Updated apm.yml") || p.file("apm.yml") != ymlBefore {
				t.Errorf("apm.yml was changed or reported as changed:\n%s", res.stdout)
			}
			p.lockRecordsTheAgentsOnDisk()
			if lock := p.file("apm.lock.yaml"); !strings.Contains(lock, "mcp_servers:\n- foo-mcp\n") || strings.Contains(lock, "new-mcp") {
				t.Errorf("the lock is to keep the MCP record it had:\n%s", lock)
			}

			p.write(map[string]string{".codex/config.toml": config})
			if res := p.run(tc.args...); res.code != 0 {
				t.Fatalf("rerun: exit %d\n%s", res.code, res.text())
			}
			for _, rel := range []string{"apm.yml", "apm.lock.yaml", ".mcp.json", ".codex/config.toml"} {
				if got, want := p.file(rel), clean.file(rel); got != want {
					t.Errorf("%s after the rerun:\n%s\nwant, as an install that did not fail leaves it:\n%s", rel, got, want)
				}
			}
			if got, want := treeOf(t, filepath.Join(p.dir, ".claude")), treeOf(t, filepath.Join(clean.dir, ".claude")); len(got) != len(want) {
				t.Errorf(".claude after the rerun has %v, want %v", got, want)
			}
		})
	}
}

func TestStaleMCPCleanupFailure_CreatedManifestIsRemovedAndTheFilesStayRecorded(t *testing.T) {
	p := staleServerProject(t)
	if err := os.Remove(filepath.Join(p.dir, "apm.yml")); err != nil {
		t.Fatal(err)
	}
	p.write(map[string]string{".codex/config.toml": brokenCodexConfig})
	res := p.run("install", "./extra", "--target", "claude")
	if res.code != 1 || p.file("apm.yml") != "" {
		t.Fatalf("exit %d, want 1 and no apm.yml left\n%s", res.code, res.text())
	}
	p.lockRecordsTheAgentsOnDisk()
}

func linkCodexConfig(t *testing.T, p *dryRunProject) {
	t.Helper()
	config := filepath.Join(p.dir, ".codex", "config.toml")
	mine := filepath.Join(p.home, "mine.toml")
	if err := os.Rename(config, mine); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, config); err != nil {
		t.Skipf("symlinks are not available: %v", err)
	}
}

func TestUpdateDryRun_StaleMCPCleanupFailure(t *testing.T) {
	for _, tc := range []struct {
		name, says string
		breakIt    func(t *testing.T, p *dryRunProject)
	}{
		{"invalid file", " x MCP cleanup failed for Codex CLI config: ", func(t *testing.T, p *dryRunProject) {
			p.write(map[string]string{".codex/config.toml": brokenCodexConfig})
		}},
		{"symlink", " x Refusing to clean symlinked MCP config: Codex CLI config (", linkCodexConfig},
		{"invalid file, and a symlink after it", " x MCP cleanup failed for .mcp.json: ", func(t *testing.T, p *dryRunProject) {
			p.write(map[string]string{".mcp.json": "{ broken"})
			linkCodexConfig(t, p)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := staleServerProject(t)
			tc.breakIt(t, p)
			before := p.state()
			dry := p.run("update", "--dry-run")
			p.sameState("update --dry-run", before)
			real := p.run("update")
			last := func(s string) string {
				lines := strings.Split(strings.TrimSpace(s), "\n")
				return " " + strings.ReplaceAll(strings.TrimSpace(lines[len(lines)-1]), "existing "+p.dir+string(filepath.Separator), "existing ")
			}
			if dry.code != 1 || real.code != 1 || last(dry.stdout) != last(real.stdout) || !strings.HasPrefix(last(real.stdout), tc.says) {
				t.Errorf("update --dry-run: exit %d\n%s\nupdate: exit %d\n%s", dry.code, dry.text(), real.code, real.text())
			}
			if !strings.Contains(dry.stdout, "./dep (local files changed)") || maps.Equal(contentsOf(before), contentsOf(p.state())) {
				t.Errorf("the plan is to name what update changes before it fails:\n%s", dry.stdout)
			}
		})
	}
}

func TestInstallLocalBundle_UnreadableLockStopsBeforeTheDeploy(t *testing.T) {
	p := newDryRunProject(t, map[string]string{
		"apm.yml":                       "name: b\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm: []\n",
		"apm.lock.yaml":                 "lockfile_version: '1'\ndependencies: [\n",
		"bundle/plugin.json":            "{\"name\": \"b\"}\n",
		"bundle/skills/hello/SKILL.md":  "---\nname: hello\ndescription: d\n---\nhi\n",
		"bundle/agents/helper.agent.md": "---\nname: helper\ndescription: d\n---\nhi\n",
		".claude/settings.local.json":   "{}\n",
	})
	before := p.state()
	if res := p.run("install", "./bundle", "--target", "claude"); res.code != 1 {
		t.Fatalf("exit %d, want 1\n%s", res.code, res.text())
	}
	p.sameState("install of a bundle", before)
}

func TestInstallAndUpdate_FailureBetweenAnyTwoWritesIsFinishedByTheSameCommand(t *testing.T) {
	setup := func(t *testing.T, args []string) {
		uninstallOrderProject(t)
		if args[0] == "install" && len(args) == 2 {
			writeTestFile(t, "extra/apm.yml", "name: extra\nversion: 1.0.0\n")
			writeTestFile(t, "extra/.apm/agents/more.agent.md", summaryAgentFile("more", "from extra"))
			return
		}
		writeTestFile(t, "dep/.apm/agents/added.agent.md", summaryAgentFile("added", "from dep"))
		if err := os.Remove("dep/.apm/agents/helper.agent.md"); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		args  []string
		steps []string
	}{
		{[]string{"install"}, []string{"apm.lock.yaml"}},
		{[]string{"install", "./extra"}, []string{"apm.lock.yaml", "apm.yml"}},
		{[]string{"update"}, []string{"apm.lock.yaml"}},
	} {
		setup(t, tc.args)
		seen, heal := failProjectWriteAt(t, "")
		mustRunCLI(t, tc.args...)
		heal()
		if !slices.Equal(*seen, tc.steps) {
			t.Fatalf("%v writes %v, want %v", tc.args, *seen, tc.steps)
		}
		want := uninstallOrderResult(t)
		for _, step := range tc.steps {
			t.Run(strings.Join(tc.args, " ")+" stops at "+step, func(t *testing.T) {
				setup(t, tc.args)
				_, heal := failProjectWriteAt(t, step)
				stdout, _, code := runCompileCLI(t, tc.args...)
				if code != 1 || !strings.Contains(stdout, "injected failure") || strings.Contains(stdout, " + Updated apm.yml") || strings.Contains(stdout, " + Installed") {
					t.Fatalf("exit %d, want 1 and no line that says the run is done\n%s", code, stdout)
				}
				heal()
				mustRunCLI(t, tc.args...)
				if got := uninstallOrderResult(t); !mapsEqual(got, want) {
					t.Errorf("after the rerun:\n%v\nwant:\n%v", got, want)
				}
			})
		}
	}
}

func TestInstallFrozen_WritesNoProjectFile(t *testing.T) {
	uninstallOrderProject(t)
	want := treeSnapshot(t, ".")
	if err := os.Remove(".claude/agents/helper.md"); err != nil {
		t.Fatal(err)
	}
	seen, _ := failProjectWriteAt(t, "")
	mustRunCLI(t, "install", "--frozen")
	if len(*seen) != 0 {
		t.Errorf("a frozen install wrote %v", *seen)
	}
	if got := treeSnapshot(t, "."); !mapsEqual(got, want) {
		t.Errorf("after the frozen install:\n%v\nwant:\n%v", got, want)
	}
}
