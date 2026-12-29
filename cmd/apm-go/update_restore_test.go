package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testAgentFile(name, body string) string {
	return "---\nname: " + name + "\ndescription: d\n---\n" + body + "\n"
}

func testSkillFile(name, body string) string {
	return "---\nname: " + name + "\ndescription: d\n---\n" + body + "\n"
}

type restoreProject struct {
	*dryRunProject
	manifest string
	first    map[string]string
}

func newRestoreProject(t *testing.T) *restoreProject {
	t.Helper()
	reg := newTestRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"apm.yml": "name: demo\nversion: 1.0.0\n", ".apm/agents/reg.agent.md": testAgentFile("reg", "reg")})
	reg.publish(t, "2.0.0", map[string]string{"apm.yml": "name: demo\nversion: 2.0.0\n", ".apm/agents/reg.agent.md": testAgentFile("reg", "next")})
	p := &restoreProject{dryRunProject: newDryRunProject(t, nil), first: map[string]string{}}
	p.manifest = "name: proj\nversion: 1.0.0\ntargets: [claude]\nregistries:\n  local:\n    url: " + reg.URL + "\n    insecure: true\n  default: local\n" +
		"dependencies:\n  apm:\n    - acme/remote#main\n    - acme/other\n    - acme/mono/skills/x#main\n    - acme/mono/prompts/p.prompt.md#main\n" +
		"    - ./dep\n    - id: acme/demo\n      version: 1.0.0\n"
	p.write(map[string]string{
		"apm.yml":                    p.manifest,
		"dep/apm.yml":                "name: dep\nversion: 1.0.0\n",
		"dep/README.md":              "first\n",
		"dep/.apm/agents/l.agent.md": testAgentFile("l", "local"),
	})
	for repo, files := range map[string]map[string]string{
		"acme/remote": {"apm.yml": "name: remote\nversion: 1.0.0\n", ".apm/agents/r.agent.md": testAgentFile("r", "first")},
		"acme/other":  {"apm.yml": "name: other\nversion: 1.0.0\n", ".apm/agents/o.agent.md": testAgentFile("o", "first")},
		"acme/mono":   {"skills/x/SKILL.md": testSkillFile("x", "first"), "prompts/p.prompt.md": "first\n"},
		"acme/new":    {"apm.yml": "name: new\nversion: 1.0.0\n", ".apm/agents/n.agent.md": testAgentFile("n", "new")},
	} {
		dir := filepath.Join(p.dir, filepath.FromSlash(repo))
		p.first[repo] = subdirGitRepo(t, dir, files)
		gitCmd(t, dir, "branch", "-M", "main")
	}
	if res := p.run("experimental", "enable", "registries"); res.code != 0 {
		t.Fatalf("experimental enable: exit %d\n%s", res.code, res.text())
	}
	p.install()
	return p
}

func (p *restoreProject) moveSources() {
	p.t.Helper()
	commitChange(p.t, filepath.Join(p.dir, "acme", "remote"), ".apm/agents/r.agent.md", testAgentFile("r", "second"))
	commitChange(p.t, filepath.Join(p.dir, "acme", "other"), ".apm/agents/o.agent.md", testAgentFile("o", "second"))
	commitChange(p.t, filepath.Join(p.dir, "acme", "mono"), "skills/x/SKILL.md", testSkillFile("x", "second"))
	commitChange(p.t, filepath.Join(p.dir, "acme", "mono"), "prompts/p.prompt.md", "second\n")
	p.write(map[string]string{
		"dep/README.md":               "second\n",
		"apm_modules/acme/demo/NOTE":  "mine\n",
		"apm_modules/_local/dep/NOTE": "mine\n",
	})
}

func withoutGitIndex(state map[string]string) map[string]string {
	for path := range state {
		if filepath.Base(path) == "index" && filepath.Base(filepath.Dir(path)) == ".git" {
			delete(state, path)
		}
	}
	return state
}

func (p *restoreProject) modules() map[string]string {
	p.t.Helper()
	return withoutGitIndex(treeOf(p.t, filepath.Join(p.dir, "apm_modules")))
}

func (p *restoreProject) head(module string) string {
	p.t.Helper()
	return gitCmd(p.t, filepath.Join(p.dir, "apm_modules", filepath.FromSlash(module)), "rev-parse", "HEAD")
}

func TestUpdate_FailureBeforeTheLockRestoresTheModules(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, deps, says string
		files            map[string]string
		code             int
		args             []string
	}{
		{name: "a later package cannot be fetched", deps: "    - acme/new\n    - acme/gone#main\n", says: "acme/gone"},
		{name: "a later package cannot be fetched, one package named", deps: "    - acme/new\n    - acme/gone#main\n", says: "acme/gone", args: []string{"acme/remote"}},
		{name: "a package is refused in the resolve", deps: "    - acme/new\n    - ./refused\n", says: "resolves to a local filesystem path",
			files: map[string]string{"refused/apm.yml": "name: refused\nversion: 1.0.0\ndependencies:\n  apm:\n    - ./dep\n"}},
		{name: "an http package is refused after the resolve", deps: "    - acme/new\n    - ./insecure\n", says: "--allow-insecure-host",
			files: map[string]string{"insecure/apm.yml": "name: insecure\nversion: 1.0.0\ndependencies:\n  apm:\n    - git: http://insecure.example/a/b\n      allow_insecure: true\n"}},
		{name: "a check before the deploy fails", deps: "    - acme/new\n    - ./plug\n", says: "declares missing 'agents' component path",
			files: map[string]string{"plug/plugin.json": "{\"name\": \"plug\", \"agents\": [\"./nope\"]}\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newRestoreProject(t)
			p.moveSources()
			p.write(tc.files)
			p.write(map[string]string{"apm.yml": p.manifest + tc.deps})
			before := withoutGitIndex(p.state())
			res := p.run(append([]string{"update"}, tc.args...)...)
			if res.code != 1 || !strings.Contains(res.text(), tc.says) || strings.Contains(res.text(), "could not re") {
				t.Fatalf("exit %d, want 1 and a line with %q\n%s", res.code, tc.says, res.text())
			}
			after := withoutGitIndex(p.state())
			sameTree(t, "the failed update", after, before)

			lock := p.file("apm.lock.yaml")
			p.write(map[string]string{"apm.yml": p.manifest})
			p.install()
			if got := p.file("apm.lock.yaml"); got != lock {
				t.Errorf("the install after the failed update changed the lock:\n%s\nwant:\n%s", got, lock)
			}
			if got := p.head("acme/remote"); got != p.first["acme/remote"] {
				t.Errorf("the checkout of acme/remote is at %s, want the locked %s", got, p.first["acme/remote"])
			}
		})
	}
}

func TestUpdate_NoTargetRestoresTheModules(t *testing.T) {
	t.Parallel()
	p := newRestoreProject(t)
	p.moveSources()
	if err := os.RemoveAll(filepath.Join(p.dir, ".claude")); err != nil {
		t.Fatal(err)
	}
	p.write(map[string]string{"apm.yml": strings.Replace(p.manifest, "targets: [claude]\n", "", 1)})
	before := withoutGitIndex(p.state())
	if res := p.run("update"); res.code != 2 {
		t.Fatalf("exit %d, want 2\n%s", res.code, res.text())
	}
	sameTree(t, "the update with no target", withoutGitIndex(p.state()), before)
}

func TestUpdate_FailureInAProjectWithNoModulesLeavesNone(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, map[string]string{
		"apm.yml":     "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n    - acme/one\n    - acme/gone\n",
		"dep/apm.yml": "name: dep\nversion: 1.0.0\n",
	})
	subdirGitRepo(t, filepath.Join(p.dir, "acme", "one"), map[string]string{"apm.yml": "name: one\nversion: 1.0.0\n"})
	before := p.state()
	if res := p.run("update"); res.code != 1 {
		t.Fatalf("exit %d, want 1\n%s", res.code, res.text())
	}
	p.sameState("the failed update", before)
}

func TestUpdate_FailureAfterTheLockKeepsTheNewModules(t *testing.T) {
	t.Parallel()
	p := newRestoreProject(t)
	server := "  mcp:\n    - name: old-mcp\n      registry: false\n      transport: stdio\n      command: node\n"
	p.manifest = strings.Replace(p.manifest, "targets: [claude]", "targets: [claude, codex]", 1)
	p.write(map[string]string{"apm.yml": p.manifest + server})
	p.install()
	p.moveSources()
	p.write(map[string]string{
		"apm.yml":            p.manifest + "    - ./late\n",
		"late/apm.yml":       "name: late\nversion: 1.0.0\n",
		".codex/config.toml": brokenCodexConfig,
	})
	res := p.run("update")
	if res.code != 1 || !strings.Contains(res.stdout, " x MCP cleanup failed for Codex CLI config: ") {
		t.Fatalf("exit %d, want 1 and the MCP cleanup error\n%s", res.code, res.text())
	}
	if got := p.head("acme/remote"); got != p.locked("acme/remote") || got == p.first["acme/remote"] {
		t.Errorf("the checkout of acme/remote is at %s and the lock records %s, want both at the new commit", got, p.locked("acme/remote"))
	}
	if p.file("apm_modules/_local/late/apm.yml") == "" || !strings.Contains(p.file("apm.lock.yaml"), "repo_url: _local/late") {
		t.Errorf("the lock and apm_modules are both to have the package ./late:\n%s", p.file("apm.lock.yaml"))
	}
	for path := range p.modules() {
		if strings.Contains(path, "-backup-") {
			t.Errorf("the update left %s", path)
		}
	}
	lock := p.file("apm.lock.yaml")
	p.write(map[string]string{".codex/config.toml": ""})
	if res := p.run("install", "--frozen"); res.code != 1 || !strings.Contains(res.stdout, `frozen install: MCP server "old-mcp" missing from `) {
		t.Errorf("install --frozen while old-mcp is still locked: exit %d\n%s", res.code, res.text())
	}
	if got := p.file("apm.lock.yaml"); got != lock {
		t.Errorf("install --frozen changed the lock:\n%s", got)
	}
	if res := p.run("update"); res.code != 0 {
		t.Fatalf("update after fixing .codex/config.toml: exit %d\n%s", res.code, res.text())
	}
	if got := p.head("acme/remote"); got != p.locked("acme/remote") || got == p.first["acme/remote"] {
		t.Errorf("after rerun, acme/remote is at %s and the lock records %s, want both at the new commit", got, p.locked("acme/remote"))
	}
	if p.file("apm_modules/_local/late/apm.yml") == "" || !strings.Contains(p.file("apm.lock.yaml"), "repo_url: _local/late") {
		t.Errorf("after rerun, the lock and apm_modules are both to have ./late:\n%s", p.file("apm.lock.yaml"))
	}
	lock = p.file("apm.lock.yaml")
	if res := p.run("install", "--frozen"); res.code != 0 {
		t.Errorf("install --frozen after the rerun update: exit %d\n%s", res.code, res.text())
	}
	if got := p.file("apm.lock.yaml"); got != lock {
		t.Errorf("install --frozen changed the lock:\n%s", got)
	}
}

func TestUpdate_LockWriteFailureRestoresTheModules(t *testing.T) {
	useLocalGitRemotes(t)
	p, remote, first := gitDryRunProject(t, "    - acme/remote#main\n    - acme/ver#~1.0.0\n")
	ver := filepath.Join(p.dir, "acme", "ver")
	verFirst := subdirGitRepo(t, ver, map[string]string{"apm.yml": "name: ver\nversion: 1.0.0\n"})
	gitCmd(t, ver, "tag", "v1.0.0")
	setTestHome(t, p.home)
	t.Chdir(p.dir)
	update := func() error {
		var err error
		captureUninstallStdout(t, func() {
			err = runUpdate(&installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}, false, false, "", false)
		})
		return err
	}
	if err := update(); err != nil {
		t.Fatal(err)
	}
	commitChange(t, remote, ".apm/agents/r.agent.md", testAgentFile("r", "second"))
	commitChange(t, ver, "apm.yml", "name: ver\nversion: 1.0.1\n")
	gitCmd(t, ver, "tag", "v1.0.1")
	lock := p.file("apm.lock.yaml")
	modules := withoutGitIndex(treeOf(t, filepath.Join(p.dir, "apm_modules")))

	_, heal := failProjectWriteAt(t, "apm.lock.yaml")
	if err := update(); err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("update: %v, want the injected failure", err)
	}
	sameTree(t, "the update that could not write the lock", withoutGitIndex(treeOf(t, filepath.Join(p.dir, "apm_modules"))), modules)
	heal()
	if got := p.file("apm.lock.yaml"); got != lock {
		t.Fatalf("the lock changed:\n%s", got)
	}
	var err error
	captureUninstallStdout(t, func() {
		err = runInstall(&installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}, false, false, "", nil, nil)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.file("apm.lock.yaml"); got != lock {
		t.Errorf("the install after the failed update changed the lock:\n%s\nwant:\n%s", got, lock)
	}
	if r, v := p.locked("acme/remote"), p.locked("acme/ver"); r != first || v != verFirst {
		t.Errorf("locked %s and %s, want %s and %s", r, v, first, verFirst)
	}
	if err := update(); err != nil {
		t.Fatal(err)
	}
	if got := p.locked("acme/ver"); got == verFirst {
		t.Error("the update after the failed one did not take v1.0.1")
	}
}
