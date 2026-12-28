package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func writeModules(t *testing.T, files map[string]string) {
	t.Helper()
	for path, text := range files {
		writeTestFile(t, filepath.FromSlash(path), text)
	}
}

func TestReplacedModules_RollbackAndCommit(t *testing.T) {
	before := map[string]string{"apm_modules/acme/a/old.md": "old\n", "apm_modules/acme/keep/k.md": "k\n"}
	commit := func(r *replacedModules) {
		if err := r.commit(); err != nil {
			t.Error(err)
		}
	}
	for _, tc := range []struct {
		name   string
		files  map[string]string
		finish func(*replacedModules)
		want   map[string]string
	}{
		{"rollback", before, (*replacedModules).rollback, before},
		{"rollback with no apm_modules before", nil, (*replacedModules).rollback, map[string]string{}},
		{"commit", before, commit, map[string]string{"apm_modules/acme/a/new.md": "new\n", "apm_modules/acme/keep/k.md": "k\n", "apm_modules/other/b/new.md": "new\n"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := chdirTemp(t)
			writeModules(t, tc.files)
			var r replacedModules
			for _, pkg := range []string{"acme/a", "other/b"} {
				if err := r.place(filepath.Join("apm_modules", filepath.FromSlash(pkg)), func(into string) error {
					writeTestFile(t, filepath.Join(into, "new.md"), "new\n")
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			tc.finish(&r)
			got := map[string]string{}
			for path := range snapshotTree(t, dir) {
				got[path] = readTestFile(t, path)
			}
			if !maps.Equal(got, tc.want) {
				t.Errorf("tree = %q, want %q", got, tc.want)
			}
			for path, gone := range map[string]bool{"apm_modules": tc.files == nil, filepath.Join("apm_modules", "other"): len(tc.want) != 3} {
				if _, err := os.Lstat(path); os.IsNotExist(err) != gone {
					t.Errorf("%s: %v, want it gone: %v", path, err, gone)
				}
			}
		})
	}
}

func TestReplacedModules_FailureNamesThePackageDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := filepath.Join("apm_modules", "acme", "tools")
	var cause error
	err := (&replacedModules{}).place(dir, func(into string) error {
		cause = fmt.Errorf("Cloning into '%s'... %s %q", into, filepath.ToSlash(into)+"/x", into)
		return cause
	})
	want := fmt.Sprintf("Cloning into '%s'... %s %q", dir, filepath.ToSlash(dir)+"/x", dir)
	if err == nil || err.Error() != want || !errors.Is(err, cause) {
		t.Errorf("error = %v, want %s", err, want)
	}
}

func TestReplacedModules_BackupThatCannotBePutBackStays(t *testing.T) {
	chdirTemp(t)
	writeModules(t, map[string]string{"apm_modules/acme/a/old.md": "old\n", "outside/o.md": "user\n"})
	var r replacedModules
	if err := r.replace(filepath.Join("apm_modules", "acme", "a")); err != nil {
		t.Fatal(err)
	}
	content := filepath.ToSlash(r.steps[0].content())
	r.steps[0].dir = "outside"
	out := captureStdout(t, r.rollback)
	if !strings.Contains(out, "could not restore outside: ") || !strings.Contains(out, "what it held before this update is in "+content) {
		t.Errorf("rollback printed %q", out)
	}
	if readTestFile(t, content+"/old.md") != "old\n" || readTestFile(t, "outside/o.md") != "user\n" {
		t.Error("rollback changed the backup or the directory outside apm_modules")
	}
}

func TestModuleStep_UndoWithoutItsContentKeepsTheEntry(t *testing.T) {
	chdirTemp(t)
	writeModules(t, map[string]string{"apm_modules/" + updateBackupPrefix + "1/0/replaced": "acme/a\n"})
	steps, _, err := leftSteps(filepath.Join("apm_modules", updateBackupPrefix+"1"))
	if err != nil {
		t.Fatal(err)
	}
	step := steps[0]
	if err := step.undo(); err == nil {
		t.Error("undo put back a directory it has no content of")
	}
	if !pathExists(filepath.Join(step.entry, "replaced")) {
		t.Error("undo removed the entry")
	}
}

func TestReplacedModules_DirectoryThatDidNotMoveStays(t *testing.T) {
	chdirTemp(t)
	writeModules(t, map[string]string{"apm_modules/acme/a/old.md": "old\n"})
	var r replacedModules
	if err := r.record(moduleStep{dir: filepath.Join("apm_modules", "acme", "a"), replaced: true}); err != nil {
		t.Fatal(err)
	}
	store := r.store
	if out := captureStdout(t, r.rollback); out != "" || readTestFile(t, "apm_modules/acme/a/old.md") != "old\n" || pathExists(store) {
		t.Errorf("rollback printed %q; want the directory as it was and no backup", out)
	}
}

func TestLeftByStoppedUpdate_DirectoryThatStaysIsNotChecked(t *testing.T) {
	dir := chdirTemp(t)
	writeModules(t, map[string]string{"apm_modules/" + updateBackupPrefix + "1/" + scratchMarker: scratchMarkerText, "apm_modules/" + updateBackupPrefix + "1/0/created": "acme/a\n", "outside/a/a.md": "a\n"})
	linkDirectory(t, filepath.Join(dir, "outside"), filepath.Join("apm_modules", "acme"))
	for source, fails := range map[string]bool{"local": false, "git": true} {
		lock := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{{RepoURL: "acme/a", Source: source, ResolvedCommit: strings.Repeat("a", 40)}}}
		left, err := leftByStopped(&manifest.Manifest{}, lock)
		if (err != nil) != fails || len(left.undone) > 0 {
			t.Errorf("%s: %+v, %v", source, left, err)
		}
	}
}

func TestHoldsLocked_WhatCannotBeJudged(t *testing.T) {
	chdirTemp(t)
	if holds, err := hashesToLocked("missing", &lockfile.LockedDep{ContentHash: "sha256:0"}); holds || err != nil {
		t.Errorf("a missing directory: %v, %v", holds, err)
	}
	locked := &lockfile.LockedDep{RepoURL: "acme/a", ResolvedCommit: subdirGitRepo(t, "repo", map[string]string{"a.md": "a"})}
	gitCmd(t, "repo", "config", "core.autocrlf", "false")
	if holds, err := holdsLocked("repo", locked); !holds || err != nil {
		t.Fatalf("the locked commit: %v, %v", holds, err)
	}
	release := holdUnreadable(t, filepath.Join("repo", ".git", "index"))
	if holds, err := holdsLocked("repo", locked); holds || err == nil {
		t.Errorf("an index that cannot be read: %v, %v", holds, err)
	}
	release()
	t.Setenv("PATH", "")
	if holds, err := holdsLocked("repo", locked); holds || err == nil {
		t.Errorf("no git: %v, %v", holds, err)
	}
}

func TestLeftSteps(t *testing.T) {
	chdirTemp(t)
	files := map[string]string{"1/replaced": "acme/a\n", "2/created": "other/x/b\n", "4/replaced": "acme/b\n" + updateRecord + "\n", "5/replaced": "acme/unfinished", "6/created": "\n", "7/aside/x": "", "8/created": "acme/c\nmore\n", "9/replaced": "acme/after-a-gap\n"}
	steps := map[string][][]string{}
	kept := map[string]int{}
	for _, name := range []string{updateBackupPrefix + "1", updateBackupPrefix + "2" + backupDone, uninstallRefreshPrefix + "3"} {
		store := filepath.Join("apm_modules", name)
		for path, text := range files {
			writeTestFile(t, filepath.Join(store, filepath.FromSlash(path)), text)
		}
		left, unread, err := leftSteps(store)
		if err != nil {
			t.Fatal(err)
		}
		kept[name] = len(unread)
		for _, s := range left {
			steps[name] = append(steps[name], append([]string{filepath.ToSlash(s.dir), s.kind(), filepath.Base(s.entry)}, s.parents...))
		}
	}
	want := map[string][][]string{updateBackupPrefix + "1": {
		{"apm_modules/acme/a", "replaced", "1", filepath.Join("apm_modules", "acme")},
		{"apm_modules/other/x/b", "created", "2", filepath.Join("apm_modules", "other", "x"), filepath.Join("apm_modules", "other")},
		{"apm_modules/acme/b", "replaced", "4", filepath.Join("apm_modules", "acme")},
		{"apm_modules/acme/after-a-gap", "replaced", "9", filepath.Join("apm_modules", "acme")},
	}}
	if want := map[string]int{updateBackupPrefix + "1": 4, updateBackupPrefix + "2" + backupDone: 1, uninstallRefreshPrefix + "3": 0}; !maps.Equal(kept, want) {
		t.Errorf("entries that stay = %v, want %v", kept, want)
	}
	if !reflect.DeepEqual(steps, want) {
		t.Errorf("leftSteps = %q, want %q", steps, want)
	}
}

func TestLeftModules_At(t *testing.T) {
	in := func(path string) string { return filepath.Join("apm_modules", filepath.FromSlash(path)) }
	left := leftModules{undone: []moduleStep{{dir: in("acme/a"), entry: "e0", replaced: true}, {dir: in("acme/new"), entry: "e1"}}}
	for dir, want := range map[string]string{
		in("acme/a"):       filepath.Join("e0", "content"),
		in("acme/a/sub"):   filepath.Join("e0", "content", "sub"),
		in("acme/new"):     "",
		in("acme/new/sub"): "",
		in("acme/other"):   in("acme/other"),
		in("acme"):         in("acme"),
	} {
		if got := left.at(dir); got != want {
			t.Errorf("at(%s) = %q, want %q", dir, got, want)
		}
	}
}

func TestModuleStep_Undoes(t *testing.T) {
	chdirTemp(t)
	hash := func(dir, text string) string {
		writeTestFile(t, filepath.Join(dir, "a.md"), text)
		sum, err := lockfile.ComputePackageHash(dir)
		if err != nil {
			t.Fatal(err)
		}
		return sum
	}
	first, second := hash("entry/content", "first\n"), hash("current", "second\n")
	commits := map[string]string{}
	for _, dir := range []string{"gitentry/content", "gitcurrent"} {
		commits[dir] = subdirGitRepo(t, dir, map[string]string{"a.md": dir})
		gitCmd(t, dir, "config", "core.autocrlf", "false")
	}
	sub := func(sum string) *lockfile.LockedDep {
		return &lockfile.LockedDep{RepoURL: "acme/a", VirtualPath: "s", ContentHash: sum}
	}
	registry := func(sum string) *lockfile.LockedDep {
		return &lockfile.LockedDep{RepoURL: "acme/a/s", Source: "registry", ContentHash: sum}
	}
	git := func(commit string) *lockfile.LockedDep {
		return &lockfile.LockedDep{RepoURL: "acme/a/s", ResolvedCommit: commit}
	}
	for _, tc := range []struct {
		name              string
		locked            *lockfile.LockedDep
		current           string
		replaced, created bool
	}{
		{"not in the lock", nil, "current", false, true},
		{"local", &lockfile.LockedDep{RepoURL: "acme/a/s", Source: "local"}, "", false, false},
		{"subdirectory, the backup is what the lock records", sub(first), "current", true, true},
		{"subdirectory, what is there is what the lock records", sub(second), "current", false, false},
		{"subdirectory, neither is", sub("sha256:0"), "current", false, true},
		{"subdirectory, the lock has no hash", sub(""), "current", false, true},
		{"subdirectory, nothing is there", sub(first), "", true, true},
		{"registry, the backup is what the lock records", registry(first), "current", true, true},
		{"registry, what is there is what the lock records", registry(second), "current", false, false},
		{"git, the backup is what the lock records", git(commits["gitentry/content"]), "gitcurrent", true, true},
		{"git, what is there is what the lock records", git(commits["gitcurrent"]), "gitcurrent", false, false},
		{"git, neither is", git(strings.Repeat("a", 40)), "gitcurrent", false, true},
		{"git, the lock has no commit", git(""), "", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lock *lockfile.Lockfile
			entry := "entry"
			if tc.locked != nil {
				lock = &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{{RepoURL: "acme/first"}, *tc.locked}}
				if tc.locked.VirtualPath == "" && tc.locked.Source == "" {
					entry = "gitentry"
				}
			}
			for replaced, want := range map[bool]bool{true: tc.replaced, false: tc.created} {
				step := moduleStep{dir: filepath.Join("apm_modules", "acme", "a", "s"), entry: entry, replaced: replaced, noDigest: true}
				if got, err := step.undoes(tc.current, lock); got != want || err != nil {
					t.Errorf("undoes with replaced=%v = %v, %v, want %v", replaced, got, err, want)
				}
			}
		})
	}
	t.Run("git, the backup is no checkout but the project is one", func(t *testing.T) {
		project := subdirGitRepo(t, ".", map[string]string{"apm.yml": "name: p\nversion: 1.0.0\n"})
		if backsUp, err := backsUpLocked(filepath.Join("entry", "content"), git(project)); backsUp || err != nil {
			t.Error(err, "a directory with no .git backs up the commit of the project it is in")
		}
	})
}
