package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/deploy"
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

func (p *dryRunProject) lockRecordsTheServersOnDisk() {
	p.t.Helper()
	lock := p.file("apm.lock.yaml")
	for _, want := range []string{
		"mcp_servers:\n- foo-mcp\n- new-mcp\n",
		"  foo-mcp:\n    name: foo-mcp\n",
		"  new-mcp:\n    name: new-mcp\n",
		"mcp_target_servers:\n  claude:\n  - foo-mcp\n  - new-mcp\n  codex:\n  - foo-mcp\n",
	} {
		if !strings.Contains(lock, want) {
			p.t.Errorf("the lock does not have\n%s\n%s", want, lock)
		}
	}
	if config := p.file(".mcp.json"); !strings.Contains(config, `"new-mcp"`) {
		p.t.Errorf(".mcp.json has no new-mcp:\n%s", config)
	}
	if strings.Contains(lock, "  codex:\n  - foo-mcp\n  - new-mcp\n") {
		p.t.Errorf("the lock records new-mcp for codex, whose file was not written:\n%s", lock)
	}
}

func TestStaleMCPCleanupFailure_LockRecordsWhatWasDeployed(t *testing.T) {
	t.Parallel()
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
			p.lockRecordsTheServersOnDisk()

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
	t.Parallel()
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
	t.Parallel()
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
				return " " + strings.TrimSpace(lines[len(lines)-1])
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
		{[]string{"install"}, []string{"new apm_modules/_local/dep", "new apm_modules/_local/other", "apm.lock.yaml"}},
		{[]string{"install", "./extra"}, []string{"new apm_modules/_local/dep", "new apm_modules/_local/other", "new apm_modules/_local/extra", "apm.lock.yaml", "apm.yml"}},
		{[]string{"update"}, []string{"new apm_modules/_local/dep", "new apm_modules/_local/other", "apm.lock.yaml"}},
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

type unreadableConfigTarget struct {
	deploy.TargetAdapter
	deploy.MCPTarget
}

func (a unreadableConfigTarget) WriteMCP(prims []deploy.Primitive, root string) ([]string, []string, []string, error) {
	_, written, diags, err := a.MCPTarget.WriteMCP(prims, root)
	return []string{"gone.json"}, written, diags, err
}

func TestInstall_ServerWrittenBeforeTheFailureIsRecorded(t *testing.T) {
	summaryProject(t, map[string]string{"apm.yml": staleMCPManifest("claude, codex", "foo-mcp")})
	claude := deploy.Adapters["claude"]
	deploy.Adapters["claude"] = unreadableConfigTarget{claude, claude.(deploy.MCPTarget)}
	t.Cleanup(func() { deploy.Adapters["claude"] = claude })
	stdout, _, code := runCompileCLI(t, "install")
	if code != 1 || !strings.Contains(stdout, "hash mcp file gone.json") {
		t.Fatalf("exit %d, want 1\n%s", code, stdout)
	}
	if lock := readTestFile(t, "apm.lock.yaml"); !strings.Contains(lock, "mcp_target_servers:\n  claude:\n  - foo-mcp\n  codex:\n  - foo-mcp\n") {
		t.Errorf("both config files have the server, and the lock is to record it for both:\n%s", lock)
	}
}

func TestInstallLocalBundle_LockThatCannotBeWrittenIsAnError(t *testing.T) {
	summaryProject(t, map[string]string{
		"apm.yml":                      "name: b\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm: []\n",
		"bundle/plugin.json":           "{\"name\": \"b\"}\n",
		"bundle/skills/hello/SKILL.md": "---\nname: hello\ndescription: d\n---\nhi\n",
	})
	_, heal := failProjectWriteAt(t, "apm.lock.yaml")
	out, _, code := runCompileCLI(t, "install", "./bundle", "--target", "claude")
	if code != 1 || !strings.Contains(out, "injected failure") || strings.Contains(out, "from local bundle") {
		t.Errorf("install with a lock that cannot be written: exit %d\n%s", code, out)
	}
	heal()
	if out := mustRunCLI(t, "install", "./bundle", "--target", "claude", "--force"); !strings.Contains(out, " + Installed 1 file(s) from local bundle ./bundle\n") {
		t.Errorf("install does not say what it installed:\n%s", out)
	}
}

func TestInstall_RegistryFailureKeepsStaleServers(t *testing.T) {
	summaryProject(t, map[string]string{"apm.yml": staleMCPManifest("claude", "foo-mcp", "bar-mcp")})
	mustRunCLI(t, "install")
	before := readTestFile(t, ".mcp.json")
	writeTestFile(t, "apm.yml", staleMCPManifest("claude", "foo-mcp", "new-mcp")+"    - name: io.example/demo\n      registry: http://127.0.0.1:1\n")
	out, _, code := runCompileCLI(t, "install")
	if code != 1 || !strings.Contains(out, "Insecure MCP registry URL") {
		t.Fatalf("exit %d, want the registry refused\n%s", code, out)
	}
	if got := readTestFile(t, ".mcp.json"); got != before || strings.Contains(out, "stale MCP") {
		t.Errorf("the install changed .mcp.json to\n%s\noutput:\n%s", got, out)
	}
}

type unreadableInProject struct {
	unreadableConfigTarget
	project string
}

func (a unreadableInProject) WriteMCP(prims []deploy.Primitive, root string) ([]string, []string, []string, error) {
	if abs, err := filepath.Abs(root); err != nil || abs != a.project {
		return a.MCPTarget.WriteMCP(prims, root)
	}
	return a.unreadableConfigTarget.WriteMCP(prims, root)
}

func TestInstallFrozen_FailureOnlyInTheProjectIsAnError(t *testing.T) {
	uninstallOrderProject(t)
	if err := os.Remove(".claude/agents/helper.md"); err != nil {
		t.Fatal(err)
	}
	project, err := filepath.Abs(".")
	if err != nil {
		t.Fatal(err)
	}
	claude := deploy.Adapters["claude"]
	deploy.Adapters["claude"] = unreadableInProject{unreadableConfigTarget{claude, claude.(deploy.MCPTarget)}, project}
	t.Cleanup(func() { deploy.Adapters["claude"] = claude })
	out, _, code := runCompileCLI(t, "install", "--frozen")
	if code != 1 || !strings.Contains(out, "frozen install: deploy: ") || !strings.Contains(out, "gone.json") {
		t.Errorf("exit %d, want 1\n%s", code, out)
	}
	if !pathExists(".claude/agents/helper.md") {
		t.Error("the install stopped before the deploy in the project")
	}
}
