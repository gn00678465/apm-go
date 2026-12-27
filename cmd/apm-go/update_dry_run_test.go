package main

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const dryRunUpToDate = " i Already up to date\n"

func dryRunPlan(rows ...string) string {
	return "Update plan for apm.yml\n" + strings.Join(rows, "\n") + "\n"
}

type dryRunProject struct {
	t              *testing.T
	dir, home, tmp string
	env            []string
}

func newDryRunProject(t *testing.T, files map[string]string) *dryRunProject {
	t.Helper()
	root := t.TempDir()
	p := &dryRunProject{t: t, dir: filepath.Join(root, "proj"), home: filepath.Join(root, "home"), tmp: filepath.Join(root, "tmp")}
	for _, dir := range []string{p.dir, p.home, p.tmp} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.env = []string{"TMP=" + p.tmp, "TEMP=" + p.tmp, "TMPDIR=" + p.tmp}
	p.write(files)
	return p
}

func (p *dryRunProject) write(files map[string]string) {
	p.t.Helper()
	for rel, content := range files {
		writeTestFile(p.t, filepath.Join(p.dir, filepath.FromSlash(rel)), content)
	}
}

func (p *dryRunProject) run(args ...string) childResult {
	p.t.Helper()
	res, err := runChild(p.dir, p.home, p.env, args...)
	if err != nil {
		p.t.Fatal(err)
	}
	return res
}

func (p *dryRunProject) install() {
	p.t.Helper()
	if res := p.run("install"); res.code != 0 {
		p.t.Fatalf("install exit = %d\n%s", res.code, res.text())
	}
}

func (p *dryRunProject) state() map[string]string {
	p.t.Helper()
	state := treeOf(p.t, p.dir)
	maps.Copy(state, treeOf(p.t, p.home))
	return state
}

func (p *dryRunProject) sameState(what string, before map[string]string) {
	p.t.Helper()
	after := p.state()
	for path, entry := range before {
		if after[path] != entry {
			p.t.Errorf("%s changed %s:\n  before %q\n  after  %q", what, path, entry, after[path])
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			p.t.Errorf("%s made %s", what, path)
		}
	}
}

func (p *dryRunProject) dryRun(wantCode int, want string, args ...string) {
	p.t.Helper()
	before := p.state()
	res := p.run(append([]string{"update", "--dry-run"}, args...)...)
	if res.code != wantCode || res.stdout != want || res.stderr != "" {
		p.t.Errorf("update --dry-run %v: exit = %d, want %d\nstdout:\n%s\nwant:\n%s\nstderr:\n%s", args, res.code, wantCode, res.stdout, want, res.stderr)
	}
	p.sameState("update --dry-run", before)
	left, err := os.ReadDir(p.tmp)
	if err != nil {
		p.t.Fatal(err)
	}
	for _, entry := range left {
		p.t.Errorf("update --dry-run left %s in the temporary directory", entry.Name())
	}
}

func (p *dryRunProject) updateChangesNothing(args ...string) {
	p.t.Helper()
	before := contentsOf(p.state())
	if res := p.run(append([]string{"update"}, args...)...); res.code != 0 {
		p.t.Fatalf("update exit = %d\n%s", res.code, res.text())
	}
	after := contentsOf(p.state())
	if !maps.Equal(before, after) {
		for path := range after {
			if before[path] != after[path] {
				p.t.Errorf("update changed %s:\n  before %q\n  after  %q", path, before[path], after[path])
			}
		}
		for path := range before {
			if _, ok := after[path]; !ok {
				p.t.Errorf("update removed %s", path)
			}
		}
	}
}

func (p *dryRunProject) agreesWithUpdate() {
	p.t.Helper()
	res := p.run("update", "--dry-run")
	if res.code != 0 || res.stderr != "" {
		p.t.Fatalf("update --dry-run exit = %d\n%s", res.code, res.text())
	}
	if res.stdout == dryRunUpToDate {
		p.updateChangesNothing()
		return
	}
	before := contentsOf(p.state())
	if real := p.run("update"); real.code != 0 {
		p.t.Fatalf("update exit = %d\n%s", real.code, real.text())
	}
	if maps.Equal(before, contentsOf(p.state())) {
		p.t.Errorf("update changed nothing, but update --dry-run printed:\n%s", res.stdout)
	}
}

func contentsOf(state map[string]string) map[string]string {
	out := map[string]string{}
	for path, entry := range state {
		if strings.Contains(path, string(filepath.Separator)+".git"+string(filepath.Separator)) {
			continue
		}
		mode, rest, _ := strings.Cut(entry, " ")
		if mode[0] == 'd' {
			out[path] = mode
			continue
		}
		if i := strings.Index(rest, " +"); i >= 0 {
			rest = rest[i+1:]
			_, rest, _ = strings.Cut(rest, " ")
			_, rest, _ = strings.Cut(rest, " ")
		}
		out[path] = mode + " " + rest
	}
	return out
}

func dryRunLocalFiles() map[string]string {
	return map[string]string{
		"apm.yml":                                 "name: proj\nversion: 1.0.0\ntargets: [claude, copilot, opencode, codex, antigravity]\ndependencies:\n  apm:\n    - ./dep\n  mcp:\n    - name: local\n      registry: false\n      transport: stdio\n      command: node\n      args: [server.js]\n",
		".apm/agents/own.agent.md":                "---\nname: own\ndescription: d\n---\nown\n",
		"dep/apm.yml":                             "name: dep\nversion: 1.0.0\n",
		"dep/docs/guide.md":                       "guide\n",
		"dep/.apm/context/style.context.md":       "---\ndescription: d\n---\nstyle\n",
		"dep/.apm/agents/a.agent.md":              "---\nname: a\ndescription: d\n---\nSee [guide](../../docs/guide.md) and [style](style.context.md).\n",
		"dep/.apm/prompts/p.prompt.md":            "---\ndescription: d\n---\nSee [guide](../../docs/guide.md).\n",
		"dep/.apm/instructions/i.instructions.md": "---\napplyTo: '**'\n---\nSee [guide](../../docs/guide.md).\n",
		"dep/.apm/skills/s/SKILL.md":              "---\nname: s\ndescription: d\n---\nSee [guide](../../../docs/guide.md) and [notes](notes.md).\n",
		"dep/.apm/skills/s/notes.md":              "notes\n",
	}
}

func TestUpdateDryRun_LocalPackage(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, dryRunLocalFiles())
	p.install()
	agent, err := os.ReadFile(filepath.Join(p.dir, ".claude", "agents", "a.md"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "[guide](../../apm_modules/_local/dep/docs/guide.md)"; !strings.Contains(string(agent), want) {
		t.Fatalf("agent = %q, want the rewritten link %s", agent, want)
	}
	for _, f := range []string{".mcp.json", "opencode.json"} {
		if _, err := os.Stat(filepath.Join(p.dir, f)); err != nil {
			t.Fatal(err)
		}
	}

	p.dryRun(0, dryRunUpToDate)
	p.updateChangesNothing()

	p.write(map[string]string{"dep/.apm/skills/s/notes.md": "changed\n"})
	p.dryRun(0, dryRunPlan(" ~ ./dep (local files changed)"))
	p.install()
	p.dryRun(0, dryRunUpToDate)

	p.write(map[string]string{"dep/README.md": "not deployed\n"})
	p.dryRun(0, dryRunPlan(" ~ ./dep (local files changed)"))
	p.install()
	p.dryRun(0, dryRunUpToDate)
	p.updateChangesNothing()
}

func TestUpdateDryRun_ProjectContent(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, dryRunLocalFiles())
	p.install()
	p.write(map[string]string{".apm/agents/own.agent.md": "---\nname: own\ndescription: d\n---\nchanged\n"})
	p.dryRun(0, dryRunPlan(" ~ <project root> (local files changed)"))
	p.write(map[string]string{"dep/docs/guide.md": "changed\n"})
	p.dryRun(0, dryRunPlan(" ~ ./dep (local files changed)", " ~ <project root> (local files changed)"))
}

func TestUpdateDryRun_NewAndRemovedPackages(t *testing.T) {
	t.Parallel()
	files := dryRunLocalFiles()
	files["other/apm.yml"] = "name: other\nversion: 1.0.0\n"
	files["other/.apm/agents/o.agent.md"] = "---\nname: o\ndescription: d\n---\no\n"
	p := newDryRunProject(t, files)
	p.install()
	p.write(map[string]string{"apm.yml": strings.Replace(files["apm.yml"], "- ./dep", "- ./other", 1)})
	p.dryRun(0, dryRunPlan(" + ./other (new)", " - ./dep (no longer in apm.yml)"))
}

func TestUpdateDryRun_OnlyTheLockWouldChange(t *testing.T) {
	t.Parallel()
	files := dryRunLocalFiles()
	p := newDryRunProject(t, files)
	p.install()
	p.write(map[string]string{"apm.yml": strings.Replace(files["apm.yml"], "args: [server.js]", "args: [other.js]", 1)})
	p.dryRun(0, dryRunPlan(" ~ apm.lock.yaml (would be updated)"))
}

func TestUpdateDryRun_DeployedFileGone(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, dryRunLocalFiles())
	p.install()
	if err := os.Remove(filepath.Join(p.dir, ".claude", "agents", "own.md")); err != nil {
		t.Fatal(err)
	}
	p.dryRun(0, dryRunPlan(" ~ .claude/agents/own.md (would be rewritten)"))
}

func TestUpdateDryRun_RegistryFailure(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	files := dryRunLocalFiles()
	p := newDryRunProject(t, files)
	p.install()
	p.write(map[string]string{"apm.yml": files["apm.yml"] + "    - io.example/demo\n"})
	p.env = append(p.env, "MCP_REGISTRY_URL="+srv.URL, "MCP_REGISTRY_ALLOW_HTTP=1")
	reason := " x Could not reach MCP registry at " + srv.URL + " while validating server 'io.example/demo'. Check MCP_REGISTRY_URL.\n"
	p.dryRun(1, reason)
	real := p.run("update")
	if real.code != 1 || !strings.HasSuffix(real.stdout, reason) {
		t.Errorf("update: exit = %d\n%s\nwant exit 1 and the line %q", real.code, real.stdout, reason)
	}
}

func gitDryRunProject(t *testing.T, deps string) (p *dryRunProject, remote string, first string) {
	t.Helper()
	p = newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + deps,
	})
	remote = filepath.Join(p.dir, "acme", "remote")
	first = subdirGitRepo(t, remote, map[string]string{
		"apm.yml":                "name: remote\nversion: 1.0.0\n",
		"docs/guide.md":          "guide\n",
		".apm/agents/r.agent.md": "---\nname: r\ndescription: d\n---\n[guide](../../docs/guide.md)\n",
	})
	gitCmd(t, remote, "branch", "-M", "main")
	return p, remote, first
}

func commitChange(t *testing.T, repo, rel, content string) string {
	t.Helper()
	writeTestFile(t, filepath.Join(repo, filepath.FromSlash(rel)), content)
	gitCmd(t, repo, "add", "--", rel)
	gitCmd(t, repo, "commit", "-m", "change")
	return gitCmd(t, repo, "rev-parse", "HEAD")
}

func TestUpdateDryRun_GitBranch(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name, entry, shown string
	}{
		{"branch", "    - acme/remote#main\n", "acme/remote#main"},
		{"no ref", "    - acme/remote\n", "acme/remote"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			p, remote, first := gitDryRunProject(t, tt.entry)
			p.install()
			p.dryRun(0, dryRunUpToDate)
			p.updateChangesNothing()
			second := commitChange(t, remote, "docs/guide.md", "changed\n")
			p.dryRun(0, dryRunPlan(" ~ "+tt.shown+" ("+first[:8]+" -> "+second[:8]+")"))
			if res := p.run("update"); res.code != 0 {
				t.Fatalf("update exit = %d\n%s", res.code, res.text())
			}
			if got := subdirLockEntry(t, p.dir, "acme/remote").ResolvedCommit; got != second {
				t.Errorf("update locked %s, want %s, the commit the dry run named", got, second)
			}
			p.dryRun(0, dryRunUpToDate)
		})
	}
}

func TestUpdateDryRun_ScopedPackage(t *testing.T) {
	t.Parallel()
	p, remote, first := gitDryRunProject(t, "    - acme/remote#main\n    - ./dep\n")
	p.write(map[string]string{
		"dep/apm.yml":                "name: dep\nversion: 1.0.0\n",
		"dep/.apm/agents/a.agent.md": "---\nname: a\ndescription: d\n---\na\n",
	})
	p.install()
	p.write(map[string]string{"dep/.apm/agents/a.agent.md": "---\nname: a\ndescription: d\n---\nchanged\n"})
	p.dryRun(0, dryRunPlan(" ~ apm_modules/_local/dep (would be rewritten)"), "acme/remote")
	if res := p.run("update", "acme/remote"); res.code != 0 {
		t.Fatalf("update acme/remote exit = %d\n%s", res.code, res.text())
	}
	p.dryRun(0, dryRunUpToDate, "acme/remote")
	p.updateChangesNothing("acme/remote")
	p.dryRun(0, dryRunPlan(" ~ ./dep (local files changed)"))
	second := commitChange(t, remote, "docs/guide.md", "changed\n")
	row := " ~ acme/remote#main (" + first[:8] + " -> " + second[:8] + ")"
	p.dryRun(0, dryRunPlan(row), "acme/remote")
	p.dryRun(0, dryRunPlan(row, " ~ ./dep (local files changed)"))
}

func TestUpdateDryRun_EditedCheckout(t *testing.T) {
	t.Parallel()
	p, _, _ := gitDryRunProject(t, "    - acme/remote\n")
	p.install()
	p.write(map[string]string{"apm_modules/acme/remote/docs/guide.md": "edited\n"})
	p.dryRun(0, dryRunPlan(" ~ apm_modules/acme/remote (would be rewritten)"))
}

func TestUpdateDryRun_LinkedPaths(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, dryRunLocalFiles())
	p.install()
	outside := filepath.Join(p.home, "mine")
	writeTestFile(t, filepath.Join(outside, "SKILL.md"), "mine\n")
	skill := filepath.Join(p.dir, ".claude", "skills", "s")
	if err := os.RemoveAll(skill); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, skill); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	p.dryRun(0, dryRunPlan(" ~ .claude/skills/s (would be rewritten)"))

	agent := filepath.Join(p.dir, ".claude", "agents", "a.md")
	if err := os.Remove(agent); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(p.home, "mine.md")
	writeTestFile(t, mine, "mine\n")
	if err := os.Symlink(mine, agent); err != nil {
		t.Fatal(err)
	}
	if res := p.run("update"); res.code != 0 {
		t.Fatalf("update exit = %d\n%s", res.code, res.text())
	}
	p.dryRun(0, dryRunUpToDate)
	p.updateChangesNothing()
}

func TestUpdateDryRun_LinkedRuleFailsAsUpdateDoes(t *testing.T) {
	t.Parallel()
	files := dryRunLocalFiles()
	files["dep/.apm/instructions/r.instructions.md"] = "---\napplyTo: \"**\"\n---\nrule\n"
	p := newDryRunProject(t, files)
	p.install()
	mine := filepath.Join(p.home, "mine.md")
	writeTestFile(t, mine, "mine\n")
	rule := filepath.Join(p.dir, ".claude", "rules", "r.md")
	if err := os.Remove(rule); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, rule); err != nil {
		t.Skipf("no symlink: %v", err)
	}
	before := p.state()
	dry := p.run("update", "--dry-run")
	p.sameState("a refused update --dry-run", before)
	real := p.run("update")
	if real.code != 1 || dry.code != real.code {
		t.Errorf("exit = %d for the dry run and %d for update, want 1 for both\n%s\n%s", dry.code, real.code, dry.text(), real.text())
	}
	const reason = "which is outside the allowed base directory"
	if !strings.Contains(dry.text(), reason) || !strings.Contains(real.text(), reason) {
		t.Errorf("both should say %q\ndry run:\n%s\nupdate:\n%s", reason, dry.text(), real.text())
	}
	if !maps.Equal(contentsOf(before), contentsOf(p.state())) {
		t.Error("a refused update changed a file")
	}
}

func TestUpdateDryRun_NoTarget(t *testing.T) {
	t.Parallel()
	files := dryRunLocalFiles()
	files["apm.yml"] = "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - ./dep\n"
	warning := " ! no deployment target detected; 'apm-go update' will stop here until a target is set (add targets: to apm.yml, or create a harness marker such as .claude/)\n"
	p := newDryRunProject(t, files)
	p.dryRun(0, dryRunPlan(" + ./dep (new)")+warning)
	if res := p.run("update"); res.code != 2 {
		t.Errorf("update exit = %d, want 2\n%s", res.code, res.text())
	}

	installed := newDryRunProject(t, map[string]string{"apm.yml": strings.Replace(files["apm.yml"], "version: 1.0.0\n", "version: 1.0.0\ntargets: [copilot]\n", 1)})
	delete(files, "apm.yml")
	installed.write(files)
	installed.install()
	installed.write(map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n    - ./dep\n"})
	if err := os.RemoveAll(filepath.Join(installed.dir, ".github")); err != nil {
		t.Fatal(err)
	}
	installed.dryRun(0, warning)
}

func TestUpdateDryRun_AgreesWithUpdateOnOldLocks(t *testing.T) {
	t.Parallel()
	fx := loadOldLockFixture(t)
	base := t.TempDir()
	remotes := filepath.Join(base, "remotes")
	fx.makeRemotes(t, remotes)
	for _, producer := range oldLockProducers {
		for _, kind := range []string{"in place", "no apm_modules", "clean clone"} {
			t.Run(producer+"/"+kind, func(t *testing.T) {
				t.Parallel()
				p := newDryRunProject(t, nil)
				if err := fx.prepare(p.dir, remotes, producer, kind); err != nil {
					t.Fatal(err)
				}
				before := p.state()
				dry := p.run("update", "--dry-run")
				if dry.code != 0 || dry.stderr != "" {
					t.Fatalf("update --dry-run exit = %d\n%s", dry.code, dry.text())
				}
				p.sameState("update --dry-run", before)
				if dry.stdout != dryRunUpToDate {
					changesNothing := contentsOf(before)
					if res := p.run("update"); res.code != 0 {
						t.Fatalf("update exit = %d\n%s", res.code, res.text())
					}
					if maps.Equal(contentsOf(p.state()), changesNothing) {
						t.Errorf("update changed nothing after the dry run printed\n%s", dry.stdout)
					}
					p.dryRun(0, dryRunUpToDate)
				}
				p.updateChangesNothing()
			})
		}
	}
}

func TestUpdateDryRun_FailureNamesThePathsUpdateNames(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		files map[string]string
		says  func(p *dryRunProject) string
	}{
		{"MCP config that is not valid", map[string]string{".codex/config.toml": brokenCodexConfig},
			func(*dryRunProject) string {
				return "existing " + filepath.Join(".codex", "config.toml") + " is not valid"
			}},
		{"plugin component that is not there", map[string]string{"dep/plugin.json": "{\"name\": \"dep\", \"agents\": [\"./nope\"]}\n"},
			func(p *dryRunProject) string {
				return "in plugin root '" + filepath.Join(p.dir, "apm_modules", "_local", "dep") + "'"
			}},
		{"package with an apm.yml that is not valid", map[string]string{"dep/apm.yml": "name: [\n"},
			func(*dryRunProject) string { return "read apm.yml of local package ./dep: " }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p := newDryRunProject(t, map[string]string{
				"apm.yml":     staleMCPManifest("claude, codex", "foo-mcp") + "  apm:\n  - ./dep\n",
				"dep/apm.yml": "name: dep\nversion: 1.0.0\n",
			})
			p.install()
			p.write(map[string]string{"apm.yml": staleMCPManifest("claude, codex", "new-mcp") + "  apm:\n  - ./dep\n"})
			p.write(tc.files)
			reason := func(args ...string) string {
				res := p.run(args...)
				if res.code != 1 {
					t.Fatalf("%v: exit %d, want 1\n%s", args, res.code, res.text())
				}
				lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
				return strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(lines[len(lines)-1]), "x "), "update --dry-run: ")
			}
			dry := reason("update", "--dry-run")
			real := strings.TrimPrefix(reason("update"), "update: ")
			if dry != real || !strings.Contains(real, tc.says(p)) {
				t.Errorf("update --dry-run: %s\nupdate:           %s\nwant both with %s", dry, real, tc.says(p))
			}
		})
	}
}
