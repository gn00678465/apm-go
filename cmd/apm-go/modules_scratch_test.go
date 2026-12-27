package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var lookalikes = map[string]string{
	".apm-update-backup-personal/notes.txt":           "mine",
	".apm-update-backup-123/0/created":                "acme/mine\n",
	".apm-update-backup-123/0/content/notes.txt":      "mine",
	".apm-update-backup-124.done/0/replaced":          "acme/mine\n",
	".apm-uninstall-refresh-personal/notes.txt":       "mine",
	".apm-uninstall-refresh-9/_local/dep/notes.txt":   "mine",
	".apm-uninstall-refresh-9/_local/other/notes.txt": "mine",
	"acme/mine/notes.txt":                             "mine",
}

func localPackageProject(t *testing.T, alias string) *dryRunProject {
	t.Helper()
	entry := "    - ./dep\n"
	if alias != "" {
		entry = "    - path: ./dep\n      alias: " + alias + "\n"
	}
	return newDryRunProject(t, map[string]string{
		"apm.yml":                    "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + entry,
		"dep/apm.yml":                "name: dep\nversion: 1.0.0\n",
		"dep/.apm/agents/d.agent.md": testAgentFile("d", "body"),
	})
}

func TestModulesScratch_DirectoriesOfTheUserStay(t *testing.T) {
	t.Parallel()
	commands := [][]string{{"install"}, {"update", "--dry-run"}, {"update"}, {"install", "--frozen"}, {"deps", "list"}, {"deps", "tree"}, {"uninstall", "./dep"}}
	check := func(t *testing.T, p *dryRunProject, modules string) {
		empty := filepath.Join(modules, ".apm-update-backup-7")
		for rel, text := range lookalikes {
			writeTestFile(t, filepath.Join(modules, filepath.FromSlash(rel)), text)
		}
		if err := os.MkdirAll(empty, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, command := range commands {
			res := p.run(command...)
			if res.code != 0 || strings.Contains(res.text(), "left by a command") || strings.Contains(res.text(), "Restored") {
				t.Fatalf("%v: exit %d\n%s", command, res.code, res.text())
			}
			for rel, text := range lookalikes {
				if got, err := os.ReadFile(filepath.Join(modules, filepath.FromSlash(rel))); err != nil || string(got) != text {
					t.Errorf("%v changed %s: %q, %v", command, rel, got, err)
				}
			}
			if _, err := os.Lstat(empty); err != nil {
				t.Errorf("%v removed an empty directory of the user: %v", command, err)
			}
		}
	}
	t.Run("apm_modules is a directory", func(t *testing.T) {
		t.Parallel()
		p := localPackageProject(t, "")
		check(t, p, filepath.Join(p.dir, "apm_modules"))
	})
	t.Run("apm_modules is a link", func(t *testing.T) {
		t.Parallel()
		p := localPackageProject(t, "")
		outside := t.TempDir()
		linkDirectory(t, outside, filepath.Join(p.dir, "apm_modules"))
		check(t, p, outside)
	})
}

func TestModulesScratch_PackageWithSuchAnAliasStays(t *testing.T) {
	t.Parallel()
	for _, alias := range []string{".apm-update-backup-personal", ".apm-update-backup-123", ".apm-update-backup-5.done", ".apm-uninstall-refresh-personal", ".apm-uninstall-refresh-9"} {
		t.Run(alias, func(t *testing.T) {
			t.Parallel()
			p := localPackageProject(t, alias)
			p.install()
			manifest := filepath.Join(p.dir, "apm_modules", alias, "apm.yml")
			note := filepath.Join(p.dir, "apm_modules", alias, "notes.txt")
			installed := func(command ...string) {
				t.Helper()
				if _, err := os.Stat(manifest); err != nil {
					t.Fatalf("%v: %v", command, err)
				}
			}
			installed("install")
			for _, command := range []string{"list", "tree"} {
				if res := p.run("deps", command); res.code != 0 || !strings.Contains(res.text(), "dep") || strings.Contains(res.text(), "orphaned") {
					t.Errorf("deps %s: exit %d\n%s", command, res.code, res.text())
				}
			}
			if res := p.run("update", "--dry-run"); res.code != 0 || res.text() != dryRunUpToDate {
				t.Errorf("update --dry-run: exit %d\n%s", res.code, res.text())
			}
			for _, command := range [][]string{{"install"}, {"update"}} {
				if res := p.run(command...); res.code != 0 {
					t.Errorf("%v: exit %d\n%s", command, res.code, res.text())
				}
				installed(command...)
			}
			writeTestFile(t, note, "mine")
			if err := os.Rename(filepath.Join(p.dir, "dep"), filepath.Join(p.dir, "moved")); err != nil {
				t.Fatal(err)
			}
			if res := p.run("update"); res.code != 1 {
				t.Errorf("update with no source: exit %d\n%s", res.code, res.text())
			}
			if got, err := os.ReadFile(note); err != nil || string(got) != "mine" {
				t.Errorf("the failed update left notes.txt as %q, %v", got, err)
			}
			installed("the failed update")
		})
	}
}

func TestModulesScratch_ChangedBackupIsLeftAlone(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p *restoreProject, store string){
		"a file of the user beside the entries": func(p *restoreProject, store string) {
			writeTestFile(p.t, filepath.Join(store, "notes.txt"), "mine")
		},
		"a directory of the user beside the entries": func(p *restoreProject, store string) {
			writeTestFile(p.t, filepath.Join(store, "0x", "notes.txt"), "mine")
		},
		"a file of the user in an entry": func(p *restoreProject, store string) {
			writeTestFile(p.t, filepath.Join(store, "0", "notes.txt"), "mine")
		},
		"the marker is a link": func(p *restoreProject, store string) {
			markers, err := filepath.Glob(filepath.Join(store, ".apm-go*"))
			if err != nil || len(markers) != 1 {
				p.t.Fatalf("markers = %q, %v", markers, err)
			}
			p.remove(markers[0])
			target := p.t.TempDir()
			linkDirectory(p.t, target, markers[0])
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			p.stopUpdate("fetch")
			store := p.scratch()[0]
			change(p, store)
			before := withoutGitIndex(treeOf(t, store))
			for _, command := range [][]string{{"update", "--dry-run"}, {"install"}, {"update"}} {
				if out := p.succeeds(command...); strings.Contains(out, "Restored") || strings.Contains(out, "left by a command") {
					t.Errorf("%v used the backup:\n%s", command, out)
				}
				sameTree(t, strings.Join(command, " "), withoutGitIndex(treeOf(t, store)), before)
			}
		})
	}
}

func TestModulesScratch_OnlyTheMarkerAndTheNumberApmGoWrites(t *testing.T) {
	t.Parallel()
	const backup, refresh = updateBackupPrefix, uninstallRefreshPrefix
	for name, tc := range map[string]struct {
		dirs []string
		text string
	}{
		"notes of the user":        {dirs: []string{backup + "123", backup + "124.done", refresh + "9"}, text: "my notes"},
		"an empty file":            {dirs: []string{backup + "123", backup + "124.done", refresh + "9"}},
		"a second line break":      {dirs: []string{backup + "123", backup + "124.done", refresh + "9"}, text: scratchMarkerText + "\n"},
		"half of what is written":  {dirs: []string{backup + "123", backup + "124.done", refresh + "9"}, text: scratchMarkerText[:20]},
		"a name that is no number": {dirs: []string{backup + "personal", backup + "12a", backup + "+1", backup + "-1", backup + "01", backup + "1_0", backup + "4294967296", backup + "x.done", backup + "1.done.done", backup, backup + ".done", refresh + "personal", refresh + "9.done", refresh, "123"}, text: scratchMarkerText},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, withLock := range []bool{true, false} {
				p := localPackageProject(t, "")
				if withLock {
					p.install()
				}
				modules := filepath.Join(p.dir, "apm_modules")
				files := map[string]string{"acme/mine/notes.txt": "mine"}
				for _, dir := range tc.dirs {
					files[dir+"/"+scratchMarker] = tc.text
					if strings.HasPrefix(dir, backup) {
						files[dir+"/0/created"] = "acme/mine\n"
						files[dir+"/1/replaced"] = "acme/mine\n"
						files[dir+"/1/content/notes.txt"] = "mine too"
					} else {
						files[dir+"/_local/dep/notes.txt"] = "mine"
					}
				}
				for rel, text := range files {
					writeTestFile(t, filepath.Join(modules, filepath.FromSlash(rel)), text)
				}
				for _, command := range [][]string{{"update", "--dry-run"}, {"deps", "list"}, {"deps", "tree"}, {"install"}, {"install", "./dep"}, {"install", "--mcp", "m", "--", "node"}, {"install", "--frozen"}, {"update"}, {"update", "./dep"}, {"uninstall", "./dep"}} {
					res := p.run(command...)
					if res.code != 0 || strings.Contains(res.text(), "left by a command") || strings.Contains(res.text(), "Restored") {
						t.Errorf("%v: exit %d\n%s", command, res.code, res.text())
					}
					for rel, text := range files {
						if got, err := os.ReadFile(filepath.Join(modules, filepath.FromSlash(rel))); err != nil || string(got) != text {
							t.Errorf("%v changed %s: %q, %v", command, rel, got, err)
						}
					}
				}
			}
		})
	}
}

func TestLeftScratch(t *testing.T) {
	dir := chdirTemp(t)
	const mark = "/" + scratchMarker
	for _, path := range []string{
		"-update-backup-1" + mark, "-update-backup-1/0/replaced", "-update-backup-1/0/content/x", "-update-backup-1/1/created",
		"-update-backup-2.done" + mark,
		"-uninstall-refresh-1" + mark, "-uninstall-refresh-1/_local/dep/apm.yml",
		"-uninstall-refresh-2" + mark,
		"-update-backup-20/0/content/x",
		"-update-backup-10" + mark, "-update-backup-10/0x/content/x",
		"-update-backup-11" + mark, "-update-backup-11/01/content/x",
		"-update-backup-12" + mark, "-update-backup-12/-1/content/x",
		"-update-backup-13" + mark, "-update-backup-13/0",
		"-update-backup-14" + mark, "-update-backup-14/0/replaced/x",
		"-update-backup-15" + mark,
		"-update-backup-21",
		"-uninstall-refresh-10" + mark, "-uninstall-refresh-10/_local/a/x", "-uninstall-refresh-10/_local/b/x",
		"-uninstall-refresh-11" + mark, "-uninstall-refresh-11/_local/x",
		"-uninstall-refresh-12" + mark, "-uninstall-refresh-12/other/dep/x",
		"-other-1" + mark,
	} {
		text := ""
		if strings.HasSuffix(path, mark) {
			text = scratchMarkerText
		}
		writeTestFile(t, "apm_modules/.apm"+path, text)
	}
	writeTestFile(t, "outside"+mark, scratchMarkerText)
	linkDirectory(t, filepath.Join(dir, "outside"), filepath.Join("apm_modules", ".apm-update-backup-22"))
	left, err := leftScratch("apm_modules", map[string]bool{".APM-update-backup-15/sub": true, "acme/x": true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".apm-uninstall-refresh-1", ".apm-uninstall-refresh-2", ".apm-update-backup-1", ".apm-update-backup-2.done"}
	for i := range want {
		want[i] = filepath.Join("apm_modules", want[i])
	}
	if !slices.Equal(left, want) {
		t.Errorf("leftScratch = %q, want %q", left, want)
	}
}

func TestModulesScratch_BackupBelowALinkedModulesDirectory(t *testing.T) {
	t.Parallel()
	p, _, _ := newStoppedProject(t)
	lock := p.file("apm.lock.yaml")
	outside := filepath.Join(t.TempDir(), "modules")
	modules := filepath.Join(p.dir, "apm_modules")
	p.move(modules, outside)
	linkDirectory(t, outside, modules)
	p.stopUpdate("fetch")
	writeTestFile(t, filepath.Join(outside, ".apm-update-backup-123", "notes"), "mine")
	p.succeeds("install")
	if got := p.file("apm.lock.yaml"); got != lock || p.head("acme/remote") != p.first["acme/remote"] {
		t.Errorf("the install did not restore the locked commit; lock:\n%s", got)
	}
	if left := p.scratch(); len(left) != 1 || filepath.Base(left[0]) != ".apm-update-backup-123" {
		t.Errorf("install left %q, want the directory of the user alone", left)
	}
}

func TestStoppedUpdate_RemovalThatStoppedGoesOn(t *testing.T) {
	t.Parallel()
	p, _, _ := newStoppedProject(t)
	p.stopUpdate("fetch")
	store := p.scratch()[0]
	kept := filepath.Join(filepath.Dir(p.dir), "kept")
	if err := os.CopyFS(kept, os.DirFS(store)); err != nil {
		t.Fatal(err)
	}
	p.succeeds("update")
	p.move(kept, store)
	lock := p.file("apm.lock.yaml")
	release := holdUndeletable(t, filepath.Join(p.entry("acme/remote"), "content", "apm.yml"))
	for range 2 {
		if out := p.succeeds("install"); !strings.Contains(out, "could not remove apm_modules/"+filepath.Base(store)) {
			t.Errorf("install does not name what it could not remove:\n%s", out)
		}
	}
	if left := p.scratch(); len(left) != 1 || strings.HasSuffix(left[0], backupDone+backupDone) {
		t.Fatalf("install left %q, want the backup it could not remove", left)
	}
	if got, want := p.dryRunText(), dryRunPlan(p.removeRow()); got != want {
		t.Errorf("update --dry-run:\n%s\nwant:\n%s", got, want)
	}
	release()
	p.succeeds("install")
	if left := p.scratch(); len(left) > 0 || p.file("apm.lock.yaml") != lock {
		t.Errorf("the next install left %q and the lock\n%s", left, p.file("apm.lock.yaml"))
	}
}

func TestDropScratch_WhatTheUserAddedStays(t *testing.T) {
	chdirTemp(t)
	if err := os.Mkdir("apm_modules", 0o755); err != nil {
		t.Fatal(err)
	}
	for prefix, entry := range map[string]string{updateBackupPrefix: "0", uninstallRefreshPrefix: "_local"} {
		dir, err := newScratch(prefix)
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(dir, entry, "content", "a.md"), "a")
		writeTestFile(t, filepath.Join(dir, "notes.txt"), "mine")
		if err := dropScratch(dir); err == nil {
			t.Errorf("%s: no error for a directory that stays", prefix)
		}
		if got := readTestFile(t, filepath.Join(dir, "notes.txt")); got != "mine" || pathExists(filepath.Join(dir, entry)) || !isFile(filepath.Join(dir, scratchMarker)) {
			t.Errorf("%s: notes.txt = %q, want it, the marker and no entry", prefix, got)
		}
		if err := os.Remove(filepath.Join(dir, "notes.txt")); err != nil {
			t.Fatal(err)
		}
		if err := dropScratch(dir); err != nil || pathExists(dir) {
			t.Errorf("%s: %v, want it gone", prefix, err)
		}
	}
}

func TestStoppedUpdate_WhatCannotBeReadIsKept(t *testing.T) {
	t.Parallel()
	for name, path := range map[string]func(p *restoreProject) string{
		"the marker":               func(p *restoreProject) string { return filepath.Join(p.scratch()[0], scratchMarker) },
		"what the update made":     func(p *restoreProject) string { return filepath.Join(p.madeEntry("acme/stopped"), "created") },
		"what the update replaced": func(p *restoreProject) string { return filepath.Join(p.entry("acme/remote"), "replaced") },
		"the backup of a checkout": func(p *restoreProject) string {
			return filepath.Join(p.entry("acme/remote"), "content", ".git", "HEAD")
		},
		"the backup of a directory": func(p *restoreProject) string {
			return filepath.Join(p.entry("acme/mono/skills/x"), "content", "SKILL.md")
		},
		"the directory now, checkout": func(p *restoreProject) string {
			return filepath.Join(p.dir, "apm_modules", "acme", "remote", ".git", "HEAD")
		},
		"the directory now": func(p *restoreProject) string {
			return filepath.Join(p.dir, "apm_modules", "acme", "mono", "skills", "x", "SKILL.md")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			lock := p.file("apm.lock.yaml")
			p.stopUpdate("fetch")
			p.addMadeEntry("acme/stopped")
			held := path(p)
			before := p.modules()
			release := holdUnreadable(t, held)
			var reasons []string
			for _, command := range [][]string{{"update", "--dry-run"}, {"update"}, {"install"}} {
				res := p.run(command...)
				text := res.text()
				if !strings.Contains(text, "read what a stopped update left in apm_modules/") && !strings.Contains(text, "restore apm_modules/") {
					t.Errorf("%v gives no reason of its own:\n%s", command, text)
				}
				if res.code != 1 || !strings.Contains(text, filepath.Base(p.scratch()[0])) && !strings.Contains(filepath.ToSlash(text), "apm_modules/acme/") {
					t.Errorf("%v: exit %d, want 1 and the path\n%s", command, res.code, text)
				}
				reasons = append(reasons, strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(text, " x "), "update --dry-run: "), "update: "))
			}
			if reasons[0] != reasons[1] || reasons[1] != reasons[2] {
				t.Errorf("the reasons differ: %q", reasons)
			}
			release()
			sameTree(t, "the failed commands", p.modules(), before)
			p.succeeds("install")
			if got := p.file("apm.lock.yaml"); got != lock || p.head("acme/remote") != p.first["acme/remote"] {
				t.Errorf("the install after it is not at the locked commits; lock:\n%s", got)
			}
			if p.file("apm_modules/acme/stopped/apm.yml") == "" || len(p.scratch()) != 1 {
				t.Errorf("install removed a directory no file declares, or its record: %q", p.scratch())
			}
			p.remove(filepath.Join(p.dir, "apm_modules", "acme", "stopped"))
			p.succeeds("install")
			if left := p.scratch(); len(left) > 0 {
				t.Errorf("install left %q", left)
			}
		})
	}
}

func (p *restoreProject) addMadeEntry(dir string) {
	p.t.Helper()
	store := filepath.Base(p.scratch()[0])
	p.write(map[string]string{
		"apm_modules/" + store + "/90/created": dir + "\n" + updateRecord + "\n",
		"apm_modules/" + dir + "/apm.yml":      "name: stopped\nversion: 1.0.0\n",
	})
}

func (p *restoreProject) madeEntry(string) string {
	return filepath.Join(p.scratch()[0], "90")
}

func TestInstall_LockThatCannotBeReadIsNoMissingLock(t *testing.T) {
	t.Parallel()
	p, _, _ := newStoppedProject(t)
	lock := p.file("apm.lock.yaml")
	p.stopUpdate("fetch")
	before := p.modules()
	release := holdUnreadable(t, filepath.Join(p.dir, "apm.lock.yaml"))
	for _, command := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"update", "--dry-run"}} {
		if res := p.run(command...); res.code != 1 || !strings.Contains(res.text(), " x read apm.lock.yaml: ") {
			t.Errorf("%v: exit %d\n%s", command, res.code, res.text())
		}
	}
	release()
	sameTree(t, "the failed commands", p.modules(), before)
	p.succeeds("install")
	if got := p.file("apm.lock.yaml"); got != lock || p.head("acme/remote") != p.first["acme/remote"] {
		t.Errorf("the install after it is not at the locked commits; lock:\n%s", got)
	}
}

func TestStoppedUpdate_DryRunRefusesWhatUpdateRefuses(t *testing.T) {
	t.Parallel()
	p, _, _ := newStoppedProject(t)
	p.stopUpdate("fetch")
	acme := filepath.Join(p.dir, "apm_modules", "acme")
	outside := filepath.Join(t.TempDir(), "acme")
	p.move(acme, outside)
	linkDirectory(t, outside, acme)
	before := treeOf(t, outside)
	var reasons []string
	for _, command := range [][]string{{"update", "--dry-run"}, {"update"}} {
		res := p.run(command...)
		if res.code != 1 || !strings.Contains(res.text(), "outside the allowed base directory") {
			t.Errorf("%v: exit %d\n%s", command, res.code, res.text())
		}
		reasons = append(reasons, strings.TrimPrefix(res.text(), " x "+strings.Join(command, " ")+": "))
	}
	if reasons[0] != reasons[1] {
		t.Errorf("the reasons differ: %q", reasons)
	}
	sameTree(t, "the refused commands", withoutGitIndex(treeOf(t, outside)), withoutGitIndex(before))
	if len(p.scratch()) != 1 {
		t.Errorf("the backups are %q", p.scratch())
	}
}

func TestStoppedUpdate_CheckoutGitCannotJudgeIsKept(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		env  func(p *restoreProject) []string
		head string
		says string
	}{
		"git refuses the backup": {head: "broken\n", says: "read the commit of apm_modules/"},
		"git cannot be started":  {env: func(p *restoreProject) []string { return []string{"PATH=" + p.tmp} }, says: "executable file not found"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p, _, _ := newStoppedProject(t)
			p.stopUpdate("fetch")
			if tc.head != "" {
				writeTestFile(t, filepath.Join(p.entry("acme/remote"), "content", ".git", "HEAD"), tc.head)
			}
			before := p.modules()
			env := p.env
			if tc.env != nil {
				env = append(append([]string{}, env...), tc.env(p)...)
			}
			for _, command := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
				res, err := runChild(p.dir, p.home, env, command...)
				if err != nil {
					t.Fatal(err)
				}
				if res.code != 1 || !strings.Contains(res.text(), "restore apm_modules/acme/") || !strings.Contains(res.text(), tc.says) {
					t.Errorf("%v: exit %d\n%s", command, res.code, res.text())
				}
				sameTree(t, strings.Join(command, " "), p.modules(), before)
			}
		})
	}
}
