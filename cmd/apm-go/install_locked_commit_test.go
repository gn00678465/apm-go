package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type lockedCommitCase struct {
	name, deps, key, deployed string
	tag                       bool
	update                    string
}

var lockedCommitCases = []lockedCommitCase{
	{name: "branch", deps: "    - acme/remote#main\n", key: "acme/remote", deployed: "r.md"},
	{name: "no ref", deps: "    - acme/remote\n", key: "acme/remote", deployed: "r.md"},
	{name: "tag", deps: "    - acme/remote#v1.0.0\n", key: "acme/remote", deployed: "r.md", tag: true},
	{name: "semver range", deps: "    - git: acme/remote\n      ref: ^1.0.0\n", key: "acme/remote", deployed: "r.md", tag: true},
	{name: "alias", deps: "    - git: acme/remote\n      ref: main\n      alias: al\n", key: "acme/remote", deployed: "r.md"},
	{name: "subdirectory", deps: "    - acme/remote/sub/two#main\n", key: "acme/remote/sub/two", deployed: "two.md"},
	{name: "subdirectory with no ref", deps: "    - acme/remote/sub/two\n", key: "acme/remote/sub/two", deployed: "two.md"},
	{name: "file", deps: "    - acme/remote/x/rv.agent.md#main\n", key: "acme/remote/x/rv.agent.md", deployed: "rv.md"},
	{name: "file with no ref", deps: "    - acme/remote/x/rv.agent.md\n", key: "acme/remote/x/rv.agent.md", deployed: "rv.md"},
	{name: "transitive", deps: "    - acme/top#main\n", key: "acme/remote", deployed: "r.md", update: "acme/top"},
	{name: "registry proxy", deps: "    - art.corp/artifactory/github/acme/remote#main\n", key: "acme/remote", deployed: "r.md"},
}

func lockedCommitFiles(version string) map[string]string {
	agent := func(name string) string {
		return "---\nname: " + name + "\ndescription: d\n---\n" + version + "\n"
	}
	return map[string]string{
		"apm.yml":                          "name: remote\nversion: 1.0.0\n",
		".apm/agents/r.agent.md":           agent("r"),
		"sub/two/apm.yml":                  "name: two\nversion: 1.0.0\n",
		"sub/two/.apm/agents/two.agent.md": agent("two"),
		"x/rv.agent.md":                    agent("rv"),
	}
}

type lockedCommitProject struct {
	*dryRunProject
	c      lockedCommitCase
	remote string
	first  string
	lock   string
}

func newLockedCommitProject(t *testing.T, c lockedCommitCase) *lockedCommitProject {
	t.Helper()
	p := &lockedCommitProject{c: c, dryRunProject: newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + c.deps,
	})}
	p.remote = filepath.Join(p.dir, "acme", "remote")
	p.first = subdirGitRepo(t, p.remote, lockedCommitFiles("v1"))
	gitCmd(t, p.remote, "branch", "-M", "main")
	gitCmd(t, p.remote, "tag", "v1.0.0")
	top := filepath.Join(p.dir, "acme", "top")
	subdirGitRepo(t, top, map[string]string{"apm.yml": "name: top\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/remote#main\n"})
	gitCmd(t, top, "branch", "-M", "main")
	p.install()
	if got := p.locked(c.key); got != p.first {
		t.Fatalf("first install locked %s, want %s", got, p.first)
	}
	p.lock = p.file("apm.lock.yaml")
	return p
}

func (p *lockedCommitProject) moveRemote(version string) string {
	p.t.Helper()
	for rel, content := range lockedCommitFiles(version) {
		writeTestFile(p.t, filepath.Join(p.remote, filepath.FromSlash(rel)), content)
	}
	gitCmd(p.t, p.remote, "add", "-A")
	gitCmd(p.t, p.remote, "commit", "-m", version)
	if p.c.tag {
		gitCmd(p.t, p.remote, "tag", "-f", "v1.0.0")
	}
	return gitCmd(p.t, p.remote, "rev-parse", "HEAD")
}

func (p *lockedCommitProject) dropFirstCommit() {
	p.t.Helper()
	gitCmd(p.t, p.remote, "checkout", "--orphan", "other")
	gitCmd(p.t, p.remote, "commit", "-m", "rewritten")
	gitCmd(p.t, p.remote, "branch", "-M", "other", "main")
	gitCmd(p.t, p.remote, "tag", "-f", "v1.0.0")
	gitCmd(p.t, p.remote, "reflog", "expire", "--expire=now", "--all")
	gitCmd(p.t, p.remote, "gc", "--prune=now")
}

func (p *lockedCommitProject) freshClone() {
	p.t.Helper()
	for _, dir := range []string{"apm_modules", ".claude"} {
		if err := os.RemoveAll(filepath.Join(p.dir, dir)); err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *lockedCommitProject) holdsVersion(what, version string) {
	p.t.Helper()
	if got := p.file(".claude/agents/" + p.c.deployed); !strings.HasSuffix(got, "\n"+version+"\n") {
		p.t.Errorf("%s: deployed %q, want %s", what, got, version)
	}
}

func (p *lockedCommitProject) keepsTheLock(what string, args ...string) string {
	p.t.Helper()
	res := p.run(args...)
	if res.code != 0 {
		p.t.Fatalf("%s: %v exit = %d\n%s", what, args, res.code, res.text())
	}
	if got := p.file("apm.lock.yaml"); got != p.lock {
		p.t.Errorf("%s: %v changed the lock:\n%s\nwant:\n%s", what, args, got, p.lock)
	}
	p.holdsVersion(what, "v1")
	return res.text()
}

func TestInstall_TakesTheLockedCommit(t *testing.T) {
	t.Parallel()
	for _, c := range lockedCommitCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := newLockedCommitProject(t, c)
			second := p.moveRemote("v2")

			p.keepsTheLock("in place", "install")
			p.freshClone()
			out := p.keepsTheLock("fresh clone", "install")
			if !strings.Contains(out, " > Resolving ") || !strings.Contains(out, "@"+p.first[:8]) || strings.Contains(out, "(cached)") && c.name != "transitive" {
				t.Errorf("fresh clone printed:\n%s\nwant a Resolving line and the locked commit %s", out, p.first[:8])
			}
			out = p.keepsTheLock("fresh clone, again", "install")
			if strings.Contains(out, " > Resolving ") || !strings.Contains(out, "@"+p.first[:8]+" (cached)") {
				t.Errorf("second install printed:\n%s\nwant no Resolving line and the locked commit %s (cached)", out, p.first[:8])
			}
			p.keepsTheLock("frozen after install", "install", "--frozen")
			p.freshClone()
			p.keepsTheLock("fresh clone, frozen", "install", "--frozen")
			restore := p.hideRemote("acme/remote")
			out = p.keepsTheLock("install after frozen", "install")
			restore()
			if strings.Contains(out, " > Resolving ") {
				t.Errorf("install after frozen fetched a package again:\n%s", out)
			}

			p.freshClone()
			p.update()
			if got := p.locked(c.key); got != second {
				t.Errorf("update locked %s, want %s", got, second)
			}
			p.holdsVersion("update", "v2")
			moved := p.file("apm.lock.yaml")
			p.write(map[string]string{"apm.lock.yaml": p.lock})
			p.keepsTheLock("the lock of another branch", "install")
			p.write(map[string]string{"apm.lock.yaml": moved})
			if res := p.run("install"); res.code != 0 || p.file("apm.lock.yaml") != moved {
				t.Errorf("install over a pulled lock: exit = %d\n%s\nlock:\n%s\nwant:\n%s", res.code, res.text(), p.file("apm.lock.yaml"), moved)
			}
			p.holdsVersion("a pulled lock", "v2")
		})
	}
}

func TestInstall_LockedCommitIsGone(t *testing.T) {
	t.Parallel()
	for _, c := range lockedCommitCases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := newLockedCommitProject(t, c)
			p.moveRemote("v2")
			p.dropFirstCommit()
			p.freshClone()
			before := p.file("apm.yml")
			name := c.update
			if name == "" {
				name = c.key
			}
			want := "has commit " + p.first + ", which apm.lock.yaml records for " + c.key
			hint := "run 'apm-go update " + name + "' to take a commit the remote has"

			res := p.run("install")
			if res.code != 1 || !strings.Contains(res.stdout, want) || !strings.Contains(res.stdout, hint) || strings.Count(res.stdout, "\n x ") != 1 {
				t.Errorf("install: exit = %d\n%s\nwant exit 1 and one error line with %q and %q", res.code, res.text(), want, hint)
			}
			if p.file("apm.lock.yaml") != p.lock || p.file("apm.yml") != before {
				t.Errorf("install changed the lock or apm.yml:\n%s", p.file("apm.lock.yaml"))
			}
			assertColdAbsent(t, p.dir, ".claude")

			p.update(name)
			p.holdsVersion("update", "v2")
			if got := p.locked(c.key); got == p.first {
				t.Errorf("update %s kept the commit that is gone", name)
			}
		})
	}
}

func TestInstall_DeclaredCommitIsGone(t *testing.T) {
	t.Parallel()
	p := newLockedCommitProject(t, lockedCommitCases[0])
	p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "#main", "#"+p.first, 1)})
	p.install()
	p.lock = p.file("apm.lock.yaml")
	p.moveRemote("v2")
	p.keepsTheLock("the remote moved", "install")
	p.dropFirstCommit()
	p.freshClone()
	res := p.run("install")
	if res.code != 1 || !strings.Contains(res.stdout, "Could not resolve commit '"+p.first+"' in repository acme/remote") || strings.Contains(res.stdout, "apm-go update") {
		t.Errorf("exit = %d\n%s\nwant exit 1, the commit, and no hint to run update, which cannot change the ref", res.code, res.text())
	}
	if p.file("apm.lock.yaml") != p.lock {
		t.Error("install changed the lock")
	}
}

func TestInstall_ChangedRefLeavesTheLockedCommit(t *testing.T) {
	t.Parallel()
	p := newLockedCommitProject(t, lockedCommitCases[0])
	gitCmd(t, p.remote, "branch", "dev")
	second := p.moveRemote("v2")
	gitCmd(t, p.remote, "branch", "-f", "dev", second)
	p.write(map[string]string{"apm.yml": strings.Replace(p.file("apm.yml"), "#main", "#dev", 1)})
	p.freshClone()
	p.install()
	if got := p.locked("acme/remote"); got != second {
		t.Errorf("install with another ref locked %s, want %s", got, second)
	}
}

func TestUpdatePackage_LeavesTheOthersAtTheLockedCommit(t *testing.T) {
	t.Parallel()
	for _, c := range lockedCommitCases {
		if c.name == "transitive" {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			p := newLockedCommitProjectWithOther(t, c)
			p.moveRemote("v2")
			other := filepath.Join(p.dir, "acme", "other")
			otherSecond := commitChange(t, other, "docs/a.md", "changed\n")
			for _, dir := range []string{"kept", "gone"} {
				if dir == "gone" {
					p.freshClone()
				}
				p.dryRunLists("acme/other", "acme/remote")
			}
			p.update("acme/other")
			if got := p.locked("acme/other"); got != otherSecond {
				t.Errorf("update acme/other locked it at %s, want %s", got, otherSecond)
			}
			if got := p.locked(c.key); got != p.first {
				t.Errorf("update acme/other moved %s to %s", c.key, got)
			}
			restore := p.hideRemote("acme/remote")
			p.install()
			restore()
			if got := p.locked(c.key); got != p.first {
				t.Errorf("install after update acme/other moved %s to %s", c.key, got)
			}
			p.holdsVersion("install after update acme/other", "v1")
		})
	}
}

func newLockedCommitProjectWithOther(t *testing.T, c lockedCommitCase) *lockedCommitProject {
	t.Helper()
	p := newLockedCommitProject(t, c)
	subdirGitRepo(t, filepath.Join(p.dir, "acme", "other"), map[string]string{"apm.yml": "name: other\nversion: 1.0.0\n"})
	p.write(map[string]string{"apm.yml": p.file("apm.yml") + "    - acme/other\n"})
	p.install()
	p.lock = p.file("apm.lock.yaml")
	return p
}

func (p *lockedCommitProject) dryRunLists(changed, kept string) {
	p.t.Helper()
	res := p.run("update", "--dry-run", changed)
	if res.code != 0 || !strings.Contains(res.stdout, changed+" (") || strings.Contains(res.stdout, kept) {
		p.t.Errorf("update --dry-run %s: exit = %d\n%s\nwant a row for %s and none for %s", changed, res.code, res.text(), changed, kept)
	}
}

func TestInstall_SemverDiamondKeepsTheLockedTag(t *testing.T) {
	t.Parallel()
	p := newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - acme/remote#^1.0.0\n    - acme/top#main\n",
	})
	remote := filepath.Join(p.dir, "acme", "remote")
	first := subdirGitRepo(t, remote, lockedCommitFiles("v1"))
	gitCmd(t, remote, "tag", "v1.0.0")
	top := filepath.Join(p.dir, "acme", "top")
	subdirGitRepo(t, top, map[string]string{"apm.yml": "name: top\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/remote#~1.0.0\n"})
	gitCmd(t, top, "branch", "-M", "main")
	p.install()
	lock := p.file("apm.lock.yaml")
	second := commitChange(t, remote, "docs/a.md", "v2\n")
	gitCmd(t, remote, "tag", "v1.0.1")
	p.install()
	if got := p.file("apm.lock.yaml"); got != lock {
		t.Errorf("install moved acme/remote from %s to %s", first, p.locked("acme/remote"))
	}
	p.update()
	if got := p.locked("acme/remote"); got != second {
		t.Errorf("update locked %s, want %s", got, second)
	}
}

func TestInstall_UnchangedManifestKeepsTheLockProperty(t *testing.T) {
	t.Parallel()
	for seed := range 12 {
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			rng := rand.New(rand.NewSource(int64(seed)))
			p := newLockedCommitProject(t, lockedCommitCases[seed%len(lockedCommitCases)])
			var history []string
			for step := range 3 {
				for i := range 1 + rng.Intn(3) {
					var did string
					switch rng.Intn(6) {
					case 0:
						did = "remote moves"
						p.moveRemote(fmt.Sprintf("v%d.%d", 2+step, i))
					case 1:
						did = "remote gets a newer tag"
						p.moveRemote(fmt.Sprintf("t%d.%d", step, i))
						gitCmd(t, p.remote, "tag", "-f", fmt.Sprintf("v1.%d.0", step+1))
					case 2:
						did = "fresh clone"
						p.freshClone()
					case 3:
						did = "frozen"
						p.run("install", "--frozen")
					case 4:
						did = "apm_modules is edited"
						_ = filepath.WalkDir(filepath.Join(p.dir, "apm_modules"), func(path string, d os.DirEntry, err error) error {
							if err == nil && d.Name() == "apm.yml" {
								writeTestFile(t, path, "name: edited\nversion: 9.0.0\n")
							}
							return nil
						})
					case 5:
						did = "a deployed file is gone"
						_ = os.Remove(filepath.Join(p.dir, ".claude", "agents", p.c.deployed))
					}
					history = append(history, did)
				}
				p.keepsTheLock(strings.Join(history, ", "), "install")
			}
		})
	}
}
