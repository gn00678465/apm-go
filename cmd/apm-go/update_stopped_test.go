package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func (p *restoreProject) scratch() []string {
	p.t.Helper()
	found, err := filepath.Glob(filepath.Join(p.dir, "apm_modules", ".apm-*"))
	if err != nil {
		p.t.Fatal(err)
	}
	return found
}

func (p *restoreProject) deps(args ...string) string {
	p.t.Helper()
	res := p.run(append([]string{"deps"}, args...)...)
	if res.code != 0 {
		p.t.Fatalf("deps %v: exit %d\n%s", args, res.code, res.text())
	}
	return res.stdout
}

func (p *restoreProject) stopUpdate(at string) {
	p.t.Helper()
	manifest := p.file("apm.yml")
	if at == "fetch" {
		p.write(map[string]string{"apm.yml": manifest + "    - acme/stop\n"})
	}
	res, err := runChild(p.dir, p.home, append([]string{childStopEnv + "=" + at}, p.env...), "update")
	if err != nil {
		p.t.Fatal(err)
	}
	p.write(map[string]string{"apm.yml": manifest})
	if res.code != 9 || len(p.scratch()) != 1 {
		p.t.Fatalf("the update was to stop before the lock and leave one backup: exit %d, %q\n%s", res.code, p.scratch(), res.text())
	}
}

func (p *restoreProject) entry(dir string) string {
	p.t.Helper()
	found, err := filepath.Glob(filepath.Join(p.scratch()[0], "*", "replaced"))
	if err != nil {
		p.t.Fatal(err)
	}
	for _, path := range found {
		if readTestFile(p.t, path) == dir+"\n" {
			return filepath.Dir(path)
		}
	}
	p.t.Fatalf("the backup has no %s: %q", dir, found)
	return ""
}

func (p *restoreProject) succeeds(args ...string) string {
	p.t.Helper()
	res := p.run(args...)
	if res.code != 0 {
		p.t.Fatalf("%v: exit %d\n%s", args, res.code, res.text())
	}
	return res.stdout
}

func (p *restoreProject) move(from, to string) {
	p.t.Helper()
	if err := os.Rename(from, to); err != nil {
		p.t.Fatal(err)
	}
}

func (p *restoreProject) remove(path string) {
	p.t.Helper()
	if err := os.RemoveAll(path); err != nil {
		p.t.Fatal(err)
	}
}

func newStoppedProject(t *testing.T) (p *restoreProject, list, tree string) {
	t.Helper()
	p = newRestoreProject(t)
	list, tree = p.deps("list"), p.deps("tree")
	commitChange(t, filepath.Join(p.dir, "acme", "remote"), ".apm/agents/r.agent.md", testAgentFile("r", "second"))
	commitChange(t, filepath.Join(p.dir, "acme", "other"), ".apm/agents/o.agent.md", testAgentFile("o", "second"))
	commitChange(t, filepath.Join(p.dir, "acme", "mono"), "skills/x/SKILL.md", testSkillFile("x", "second"))
	return p, list, tree
}

func TestStoppedUpdate_OldLock(t *testing.T) {
	t.Parallel()
	remote := filepath.FromSlash("apm_modules/acme/remote")
	for _, tc := range []struct {
		name, at string
		again    func(p *restoreProject)
	}{
		{name: "stopped while it fetched", at: "fetch"},
		{name: "stopped after the deploy", at: "apm.lock.yaml"},
		{name: "stopped again after the new directory was removed", at: "fetch", again: func(p *restoreProject) {
			p.remove(filepath.Join(p.dir, remote))
		}},
		{name: "stopped again after the directory was put back", at: "fetch", again: func(p *restoreProject) {
			p.remove(filepath.Join(p.dir, remote))
			p.move(filepath.Join(p.entry("acme/remote"), "content"), filepath.Join(p.dir, remote))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			p, list, tree := newStoppedProject(t)
			lock := p.file("apm.lock.yaml")
			agents := treeOf(t, filepath.Join(p.dir, ".claude"))
			p.stopUpdate(tc.at)
			if p.file("apm.lock.yaml") != lock {
				t.Fatal("the stopped update wrote the lock")
			}
			if tc.again != nil {
				tc.again(p)
			} else {
				if got := p.deps("tree"); got != tree {
					t.Errorf("deps tree:\n%s\nwant:\n%s", got, tree)
				}
				if got := p.deps("list"); got != list {
					t.Errorf("deps list:\n%s\nwant:\n%s", got, list)
				}
			}
			out := p.succeeds("install")
			if got := p.file("apm.lock.yaml"); got != lock {
				t.Errorf("the install after the stopped update changed the lock:\n%s\nwant:\n%s", got, lock)
			}
			for path := range agents {
				if rel, err := filepath.Rel(p.dir, path); err == nil && strings.HasSuffix(rel, ".md") && strings.Contains(p.file(filepath.ToSlash(rel)), "second") {
					t.Errorf("%s has the content of the stopped update", rel)
				}
			}
			for _, repo := range []string{"acme/remote", "acme/other"} {
				if got := p.head(repo); got != p.first[repo] {
					t.Errorf("%s is at %s, want the locked %s", repo, got, p.first[repo])
				}
			}
			if got := readTestFile(t, filepath.Join(p.dir, "apm_modules", "acme", "mono", "skills", "x", "SKILL.md")); got != testSkillFile("x", "first") {
				t.Errorf("the subdirectory package has %q", got)
			}
			if !strings.Contains(out, " i Restored apm_modules/acme/other, which a stopped update had replaced\n") {
				t.Errorf("install does not say what it restored:\n%s", out)
			}
			if left := p.scratch(); len(left) > 0 {
				t.Errorf("install left %q", left)
			}
		})
	}
}

func TestStoppedUpdate_UpdateFinishesIt(t *testing.T) {
	t.Parallel()
	p, _, _ := newStoppedProject(t)
	p.stopUpdate("fetch")
	p.succeeds("update")
	if got := p.head("acme/remote"); got == p.first["acme/remote"] || got != p.locked("acme/remote") {
		t.Errorf("acme/remote is at %s, locked at %s, want both at the new commit", got, p.locked("acme/remote"))
	}
	if left := p.scratch(); len(left) > 0 {
		t.Errorf("update left %q", left)
	}
}

func TestStoppedUpdate_FrozenInstallLeavesTheBackup(t *testing.T) {
	t.Parallel()
	for at, code := range map[string]int{"fetch": 0, "apm.lock.yaml": 1} {
		t.Run("stopped at "+at, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			p.stopUpdate(at)
			lock, deployed := p.file("apm.lock.yaml"), treeOf(t, filepath.Join(p.dir, ".claude"))
			backup := withoutGitIndex(treeOf(t, p.scratch()[0]))
			if res := p.run("install", "--frozen"); res.code != code {
				t.Fatalf("install --frozen: exit %d, want %d\n%s", res.code, code, res.text())
			}
			if got := p.file("apm.lock.yaml"); got != lock {
				t.Errorf("install --frozen changed the lock:\n%s", got)
			}
			sameTree(t, "install --frozen", treeOf(t, filepath.Join(p.dir, ".claude")), deployed)
			sameTree(t, "install --frozen", withoutGitIndex(treeOf(t, p.scratch()[0])), backup)
			p.succeeds("install")
			if got := p.file("apm.lock.yaml"); got != lock {
				t.Errorf("the install after it changed the lock:\n%s\nwant:\n%s", got, lock)
			}
			p.succeeds("install", "--frozen")
		})
	}
}

func TestStoppedUpdate_NewLock(t *testing.T) {
	t.Parallel()
	for _, command := range [][]string{{"install"}, {"update"}, {"install", "--frozen"}} {
		t.Run(strings.Join(command, " "), func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			p.stopUpdate("fetch")
			store := p.scratch()[0]
			kept := filepath.Join(filepath.Dir(p.dir), "kept-"+filepath.Base(store))
			if err := os.CopyFS(kept, os.DirFS(store)); err != nil {
				t.Fatal(err)
			}
			p.succeeds("update")
			lock, list := p.file("apm.lock.yaml"), p.deps("list")
			p.move(kept, store)
			if got := p.deps("list"); got != list {
				t.Errorf("deps list:\n%s\nwant:\n%s", got, list)
			}
			out := p.succeeds(command...)
			if strings.Contains(out, "Restored") || p.file("apm.lock.yaml") != lock || p.head("acme/remote") != p.locked("acme/remote") {
				t.Errorf("%v changed what the lock records:\n%s\n%s", command, out, p.file("apm.lock.yaml"))
			}
			if left := len(p.scratch()); (left == 0) == (len(command) == 2) {
				t.Errorf("%v left %d backups", command, left)
			}
		})
	}
}

func TestStoppedUpdate_IncompleteBackup(t *testing.T) {
	t.Parallel()
	for name, damage := range map[string]func(p *restoreProject){
		"checkout with no HEAD": func(p *restoreProject) {
			p.remove(filepath.Join(p.entry("acme/remote"), "content", ".git", "HEAD"))
			p.remove(filepath.Join(p.entry("acme/mono/skills/x"), "content", "SKILL.md"))
		},
		"name cut short": func(p *restoreProject) {
			for _, dir := range []string{"acme/remote", "acme/mono/skills/x"} {
				if err := os.WriteFile(filepath.Join(p.entry(dir), "replaced"), []byte("acme"), 0o644); err != nil {
					p.t.Fatal(err)
				}
			}
			entries, err := os.ReadDir(p.scratch()[0])
			if err != nil {
				p.t.Fatal(err)
			}
			p.write(map[string]string{"apm_modules/" + filepath.Base(p.scratch()[0]) + "/" + strconv.Itoa(len(entries)) + "/created": "acme"})
		},
	} {
		for _, command := range []string{"install", "update"} {
			t.Run(name+", "+command, func(t *testing.T) {
				t.Parallel()
				p, list, _ := newStoppedProject(t)
				p.stopUpdate("fetch")
				damage(p)
				p.write(map[string]string{"apm_modules/acme/keep/notes.txt": "mine"})
				if got := p.deps("list"); got != list {
					t.Errorf("deps list:\n%s\nwant:\n%s", got, list)
				}
				out := p.succeeds(command)
				if got := p.file("apm_modules/acme/keep/notes.txt"); got != "mine" {
					t.Errorf("%s changed a directory no update made: %q", command, got)
				}
				if strings.Contains(out, "Restored apm_modules/acme/remote") || strings.Contains(out, "Restored apm_modules/acme/mono") {
					t.Errorf("%s restored an incomplete backup:\n%s", command, out)
				}
				if got := p.head("acme/remote"); got != p.locked("acme/remote") {
					t.Errorf("acme/remote is at %s, locked at %s", got, p.locked("acme/remote"))
				}
				if left := p.scratch(); len(left) > 0 {
					t.Errorf("%s left %q", command, left)
				}
			})
		}
	}
}

func TestStoppedUpdate_FirstUpdateLeavesNothing(t *testing.T) {
	t.Parallel()
	p := newRestoreProject(t)
	p.remove(filepath.Join(p.dir, "apm_modules"))
	p.remove(filepath.Join(p.dir, "apm.lock.yaml"))
	p.stopUpdate("fetch")
	p.write(map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - ./dep\n"})
	p.succeeds("install")
	if _, err := os.Lstat(filepath.Join(p.dir, "apm_modules", "acme")); !os.IsNotExist(err) {
		t.Errorf("the packages only the stopped update made are still there: %v", err)
	}
	if left := p.scratch(); len(left) > 0 {
		t.Errorf("install left %q", left)
	}
}

func TestStoppedUninstall_CopyIsNoPackage(t *testing.T) {
	t.Parallel()
	p := newRestoreProject(t)
	list := p.deps("list")
	p.write(map[string]string{"apm_modules/.apm-uninstall-refresh-1/_local/dep/apm.yml": "name: dep\nversion: 1.0.0\n"})
	if got := p.deps("list"); got != list {
		t.Errorf("deps list:\n%s\nwant:\n%s", got, list)
	}
	p.succeeds("install")
	if left := p.scratch(); len(left) > 0 {
		t.Errorf("install left %q", left)
	}
}
