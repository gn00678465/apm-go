package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStopped_RecordThatNamesNoPackageOfTheProject(t *testing.T) {
	t.Parallel()
	noLock := "no apm.lock.yaml"
	for name, record := range map[string]func(second, dir string) string{
		"not declared":             func(second, _ string) string { return "notes\n" + second + "\n" },
		"another case":             func(second, _ string) string { return "_LOCAL/dep\n" + second + "\n" },
		"cut short in the path":    func(_, _ string) string { return "_local/d" },
		"cut short in the rest":    func(second, _ string) string { return "_local/dep\n" + second[:len(second)-1] },
		"another second line":      func(_, _ string) string { return "_local/dep\nmine\n" },
		"a line too many":          func(second, _ string) string { return "_local/dep\n" + second + "\n\n" },
		"a parent":                 func(second, _ string) string { return "../outside\n" + second + "\n" },
		"a parent inside the path": func(second, _ string) string { return "_local/x/../dep\n" + second + "\n" },
		"an absolute path":         func(second, dir string) string { return filepath.ToSlash(dir) + "/outside\n" + second + "\n" },
		"apm_modules itself":       func(second, _ string) string { return ".\n" + second + "\n" },
		"empty":                    func(_, _ string) string { return "" },
	} {
		for prefix, second := range map[string]string{updateBackupPrefix: updateRecord, uninstallBackupPrefix: noLock} {
			t.Run(stoppedCommand(prefix)+"/"+name, func(t *testing.T) {
				t.Parallel()
				p := localPackageProject(t, "")
				text := record(second, p.dir)
				entry := "apm_modules/" + prefix + "123/"
				p.write(map[string]string{
					"apm_modules/notes/mine.txt":  "mine",
					"apm_modules/_LOCAL/dep/m.md": "mine",
					"outside/mine.txt":            "mine",
					"apm_modules/_local/x/m.txt":  "mine",
					entry + scratchMarker:         scratchMarkerText,
					entry + "0/created":           text,
					entry + "1/replaced":          text,
					entry + "1/content/mine.txt":  "mine",
					entry + "1/content/.git/HEAD": "mine",
				})
				kept := func() map[string]string {
					files := map[string]string{}
					for _, dir := range []string{"apm_modules/notes", "outside", "apm_modules/_local/x", entry} {
						for path, text := range treeOf(t, filepath.Join(p.dir, filepath.FromSlash(dir))) {
							files[dir+path] = text
						}
					}
					return files
				}
				before := kept()
				commands := [][]string{{"install"}, {"update"}}
				if prefix == uninstallBackupPrefix {
					commands = append([][]string{{"uninstall", "./absent"}}, commands...)
				}
				for _, command := range commands {
					res := p.run(command...)
					if res.code != 0 || !strings.Contains(res.text(), " ! ") || !strings.Contains(res.text(), entry+"1/content") || strings.Contains(res.text(), "Restored") {
						t.Errorf("%v: exit %d, want 0 and where the content is\n%s", command, res.code, res.text())
					}
					sameTree(t, strings.Join(command, " "), kept(), before)
				}
			})
		}
	}
}

func (p *restoreProject) refusesUntilDeleted(dir string, commands ...[]string) {
	p.t.Helper()
	before := p.modules()
	for _, command := range commands {
		res := p.run(command...)
		if res.code != 1 || !strings.Contains(res.text(), "apm_modules/"+dir+" is not what the stopped update wrote") || !strings.Contains(res.text(), "/content.") {
			p.t.Errorf("%v: exit %d, want 1 and where both sides are\n%s", command, res.code, res.text())
		}
		sameTree(p.t, strings.Join(command, " "), p.modules(), before)
	}
}

func TestStoppedUpdate_WhatTheUserAddedAfterItIsNotDeleted(t *testing.T) {
	t.Parallel()
	commands := [][]string{{"update", "--dry-run"}, {"install"}, {"update"}}
	for _, added := range []string{"acme/remote/NOTE", "acme/remote/__pycache__/x.pyc", "acme/other/.apm/agents/o.agent.md", "acme/mono/skills/x/NOTE", "acme/mono/skills/x/__pycache__/x.pyc"} {
		t.Run(added, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			lock := p.file("apm.lock.yaml")
			p.stopUpdate("fetch")
			p.write(map[string]string{"apm_modules/" + added: "mine"})
			dir := strings.Join(strings.Split(added, "/")[:2], "/")
			if strings.HasPrefix(added, "acme/mono") {
				dir = "acme/mono/skills/x"
			}
			p.refusesUntilDeleted(dir, commands...)
			p.remove(filepath.Join(p.dir, "apm_modules", filepath.FromSlash(dir)))
			p.succeeds("install")
			if got := p.file("apm.lock.yaml"); got != lock || len(p.scratch()) > 0 {
				t.Errorf("the install after it left %q and the lock\n%s", p.scratch(), got)
			}
		})
	}
	for what, args := range map[string][][]string{
		"a stash":        {{"stash"}},
		"a local branch": {{"checkout", "-q", "-b", "mine"}, {"commit", "-qam", "mine"}, {"checkout", "-q", "main"}},
	} {
		t.Run(what, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			p.stopUpdate("fetch")
			p.write(map[string]string{"apm_modules/acme/remote/.apm/agents/r.agent.md": "mine"})
			for _, a := range args {
				gitCmd(t, filepath.Join(p.dir, "apm_modules", "acme", "remote"), a...)
			}
			p.refusesUntilDeleted("acme/remote", commands...)
		})
	}
	t.Run("a link in its place", func(t *testing.T) {
		t.Parallel()
		p, _, _ := newStoppedProject(t)
		p.stopUpdate("fetch")
		dir := filepath.Join(p.dir, "apm_modules", "acme", "remote")
		inside := filepath.Join(p.dir, "apm_modules", "mine")
		p.move(dir, inside)
		linkDirectory(t, inside, dir)
		p.refusesUntilDeleted("acme/remote", commands...)
	})
}

func TestStoppedUpdate_WhileItWritesAPackage(t *testing.T) {
	t.Parallel()
	for _, dir := range []string{"acme/remote", "acme/mono/skills/x", "acme/demo", "_local/dep"} {
		for _, command := range []string{"install", "update"} {
			t.Run(dir+"/"+command, func(t *testing.T) {
				t.Parallel()
				p, _, _ := newStoppedProject(t)
				lock := p.file("apm.lock.yaml")
				p.stopUpdate("new apm_modules/" + dir)
				if pathExists(filepath.Join(p.dir, "apm_modules", filepath.FromSlash(dir))) {
					t.Fatalf("%s is there before it is written whole", dir)
				}
				p.succeeds(command)
				if left := p.scratch(); len(left) > 0 {
					t.Errorf("%s left %q", command, left)
				}
				if got := p.file("apm.lock.yaml"); command == "install" && got != lock {
					t.Errorf("install changed the lock:\n%s\nwant:\n%s", got, lock)
				}
				p.succeeds("install", "--frozen")
			})
		}
	}
}

func (p *restoreProject) asBeforeDigests() {
	p.t.Helper()
	records, err := filepath.Glob(filepath.Join(p.scratch()[0], "*", "*ed"))
	if err != nil {
		p.t.Fatal(err)
	}
	for _, path := range records {
		text, _, _ := strings.Cut(readTestFile(p.t, path), "\n")
		if err := os.WriteFile(path, []byte(text+"\n"), 0o644); err != nil {
			p.t.Fatal(err)
		}
	}
	written, err := filepath.Glob(filepath.Join(p.scratch()[0], "*", "written"))
	if err != nil {
		p.t.Fatal(err)
	}
	for _, path := range written {
		p.remove(path)
	}
}

func TestStoppedUpdate_BackupWithNoDigest(t *testing.T) {
	t.Parallel()
	for _, command := range []string{"install", "update"} {
		t.Run(command, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			lock := p.file("apm.lock.yaml")
			p.stopUpdate("fetch")
			p.asBeforeDigests()
			p.write(map[string]string{"apm_modules/acme/remote/NOTE": "mine", "apm_modules/acme/mono/skills/x/NOTE": "mine"})
			out := p.succeeds(command)
			for _, dir := range []string{"acme/remote", "acme/other", "acme/mono/skills/x"} {
				if !strings.Contains(out, " i Restored apm_modules/"+dir+", ") {
					t.Errorf("%s did not restore %s:\n%s", command, dir, out)
				}
				aside, err := filepath.Glob(filepath.Join(p.dir, "apm_modules", ".apm-*", "*", "aside", filepath.FromSlash(dir)))
				if err != nil {
					t.Fatal(err)
				}
				if dir == "acme/other" {
					if len(aside) > 0 {
						t.Errorf("a clean checkout was set aside: %q", aside)
					}
				} else if len(aside) != 1 || readTestFile(t, filepath.Join(aside[0], "NOTE")) != "mine" || !strings.Contains(out, "/aside holds what was below apm_modules") {
					t.Errorf("%s: set aside %q, want the note of the user and a line that says where:\n%s", dir, aside, out)
				}
			}
			if got := p.file("apm.lock.yaml"); command == "install" && got != lock {
				t.Errorf("install changed the lock:\n%s\nwant:\n%s", got, lock)
			}
			before := withoutGitIndex(treeOf(t, p.scratch()[0]))
			p.succeeds("install")
			sameTree(t, "the next install", withoutGitIndex(treeOf(t, p.scratch()[0])), before)
			if out := p.deps("list"); strings.Contains(out, "aside") || strings.Contains(out, "orphan") {
				t.Errorf("deps list takes what was set aside as a package:\n%s", out)
			}
		})
	}
}

func TestStoppedUninstall_WhatTheUserAddedAfterItIsNotDeleted(t *testing.T) {
	t.Parallel()
	p := newSharedSlotProject(t, "_local/dep")
	if res := p.run("deployed files", "uninstall", "./a/dep"); res.code != 9 {
		t.Fatalf("uninstall did not stop: exit %d\n%s", res.code, res.text())
	}
	writeCompileFile(t, p.dir, "apm_modules/_local/dep/NOTE", "mine\n")
	before := p.tree()
	for _, command := range [][]string{{"uninstall", "./a/dep"}, {"uninstall", "./absent"}} {
		res := p.run("", command...)
		if res.code != 1 || !strings.Contains(res.text(), "apm_modules/_local/dep is not what the stopped uninstall wrote") || !strings.Contains(res.text(), "/content.") {
			t.Errorf("%v: exit %d, want 1 and where both sides are\n%s", command, res.code, res.text())
		}
		p.sameTree(strings.Join(command, " "), before)
	}
	if err := os.RemoveAll(filepath.Join(p.dir, "apm_modules", "_local", "dep")); err != nil {
		t.Fatal(err)
	}
	p.succeeds("uninstall", "./a/dep")
	want := newSharedSlotProject(t, "_local/dep")
	want.succeeds("uninstall", "./a/dep")
	p.sameTree("uninstall after the note was moved", want.tree())
}

func TestReplacedModules_PackageInsideAnother(t *testing.T) {
	chdirTemp(t)
	outer, inner := filepath.Join("apm_modules", "acme", "mono"), filepath.Join("apm_modules", "acme", "mono", "skills", "x")
	write := func(name string) func(string) error {
		return func(into string) error {
			writeTestFile(t, filepath.Join(into, name), name)
			return nil
		}
	}
	var r replacedModules
	for _, step := range []struct{ dir, file string }{{outer, "skills/x/a.md"}, {inner, "b.md"}} {
		if err := r.place(step.dir, write(filepath.FromSlash(step.file))); err != nil {
			t.Fatal(err)
		}
	}
	for _, step := range r.steps {
		if wrote, err := step.wrote(step.dir); !wrote || err != nil {
			t.Error(wrote, err)
		}
	}
	if err := r.steps[1].undo(); err != nil {
		t.Fatal(err)
	}
	if wrote, err := r.steps[0].wrote(outer); !wrote || err != nil {
		t.Error(wrote, err)
	}
	writeTestFile(t, filepath.Join(outer, "NOTE"), "mine")
	if wrote, err := r.steps[0].wrote(outer); wrote || err != nil {
		t.Error("a file of the user is taken for what was written", err)
	}
}
