package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestInstallRefetchOffline(t *testing.T) {
	for _, tc := range []struct{ name, entry, dir string }{
		{"repository", "acme/tools", "acme/tools"},
		{"subdirectory", "acme/tools/skills/alpha", "acme/tools/skills/alpha"},
		{"file", "acme/tools/" + virtualFileCases[0].path, virtualFileCases[0].moduleDir},
	} {
		t.Run(tc.name, func(t *testing.T) {
			summaryProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - " + tc.entry + "\n"})
			useLocalGitRemotes(t)
			summaryGitRepo(t, "acme/tools", map[string]string{"apm.yml": "name: tools\nversion: 1.0.0\n", "skills/alpha/SKILL.md": subdirAlphaSkill, virtualFileCases[0].path: virtualInstruction})
			if _, err := virtualFileInstall(t, false); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename("acme", "offline"); err != nil {
				t.Fatal(err)
			}
			if _, err := virtualFileInstall(t, true); err != nil {
				t.Errorf("unchanged package: %v", err)
			}
			dir := filepath.Join("apm_modules", tc.dir)
			if _, err := os.Stat(dir); err != nil {
				t.Fatal(err)
			}
			writeTestFile(t, filepath.Join(dir, "notes.txt"), "mine\x00\r\n")
			before := treeSnapshot(t, "apm_modules")
			for _, frozen := range []bool{false, true} {
				if _, err := virtualFileInstall(t, frozen); err == nil {
					t.Fatalf("changed package reused, frozen=%v", frozen)
				}
				sameTree(t, "failed refetch", treeSnapshot(t, "apm_modules"), before)
			}
			if err := os.Rename("offline", "acme"); err != nil {
				t.Fatal(err)
			}
			if _, err := virtualFileInstall(t, true); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dir, "notes.txt")); !os.IsNotExist(err) {
				t.Fatalf("stale file after refetch: %v", err)
			}
		})
	}
}

func TestInstallRefetchFrozenExtractionFailure(t *testing.T) {
	t.Chdir(t.TempDir())
	body := summaryTarGz(t, map[string]string{"a": "new", "b": "second"})
	writeTestFile(t, "sample.tar.gz", string(body))
	first := summaryTarGz(t, map[string]string{"a": "new"})
	writeTestFile(t, "first.tar.gz", string(first))
	writeTestFile(t, "apm_modules/acme/first/notes.txt", "mine")
	writeTestFile(t, "apm.lock.yaml", "lockfile_version: \"2\"\ndependencies:\n  - repo_url: acme/first\n    source: registry\n    resolved_hash: "+archiveDigest(first)+"\n    version: \"1.0.0\"\n    depth: 1\n  - repo_url: acme/sample\n    source: registry\n    resolved_hash: "+archiveDigest(body)+"\n    version: \"1.0.0\"\n    depth: 1\n")
	writeTestFile(t, "apm_modules/acme/sample/notes.txt", "mine")
	before := treeSnapshot(t, "apm_modules")
	if err := runInstall(&installDeps{maxEntries: 1}, true, false, "", nil, nil); err == nil || !strings.Contains(err.Error(), "entry count exceeds limit") {
		t.Fatalf("extraction failure: %v", err)
	}
	sameTree(t, "failed extraction", treeSnapshot(t, "apm_modules"), before)
}

func TestInstallRefetchLockWriteFailure(t *testing.T) {
	coldProject(t)
	writeTestFile(t, "apm_modules/_local/style/notes.txt", "mine")
	writeTestFile(t, "vendor/style/SKILL.md", coldSkillMD+"new\n")
	before := treeSnapshot(t, "apm_modules")
	_, heal := failProjectWriteAt(t, "apm.lock.yaml")
	if _, err := coldFrozen(t, false, "claude"); err == nil || !strings.Contains(err.Error(), "injected failure") {
		t.Fatalf("lock failure: %v", err)
	}
	sameTree(t, "failed lock write", treeSnapshot(t, "apm_modules"), before)
	heal()
	if _, err := coldFrozen(t, false, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := coldFrozen(t, true, "claude"); err != nil {
		t.Fatal(err)
	}
}

func TestInstallRefetchFrozenLaterFailure(t *testing.T) {
	summaryProject(t, map[string]string{
		"apm.yml":       "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - acme/first\n    - acme/second\n    - ./dep\n",
		"dep/apm.yml":   "name: dep\nversion: 1.0.0\n",
		"dep/README.md": "dep\n",
	})
	useLocalGitRemotes(t)
	for _, name := range []string{"first", "second"} {
		summaryGitRepo(t, "acme/"+name, map[string]string{"apm.yml": "name: " + name + "\nversion: 1.0.0\n"})
	}
	if _, err := virtualFileInstall(t, false); err != nil {
		t.Fatal(err)
	}
	second := readTestFile(t, "apm_modules/acme/second/apm.yml")
	for _, dir := range []string{"apm_modules/acme/second", "apm_modules/_local", "dep"} {
		if err := os.RemoveAll(dir); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, "apm_modules/acme/first/notes.txt", "mine")
	before := treeSnapshot(t, "apm_modules/acme/first")
	if _, err := virtualFileInstall(t, true); err == nil || !strings.Contains(err.Error(), "./dep") {
		t.Fatalf("missing local source: %v", err)
	}
	sameTree(t, "failed frozen install", treeSnapshot(t, "apm_modules/acme/first"), before)
	if got := readTestFile(t, "apm_modules/acme/second/apm.yml"); got != second {
		t.Errorf("package fetched before the failure = %q, want %q", got, second)
	}
	entries, err := os.ReadDir("apm_modules")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "acme" {
		t.Errorf("apm_modules holds %v, want acme alone", entries)
	}
}

func TestInstallRefetchKilledFrozen(t *testing.T) {
	t.Parallel()
	base, _, _ := newStoppedProject(t)
	lock, head := base.file("apm.lock.yaml"), base.head("acme/remote")
	base.write(map[string]string{"apm_modules/acme/remote/notes.txt": "mine"})
	before := treeSnapshot(t, filepath.Join(base.dir, "apm_modules", "acme", "remote"))
	left, backed := 0, 0
	for step := 1; ; step++ {
		dir := filepath.Join(t.TempDir(), "p")
		copyDirectory(t, base.dir, dir)
		copied := *base.dryRunProject
		copied.dir = dir
		p := *base
		p.dryRunProject = &copied
		res, err := runChild(p.dir, p.home, append([]string{childStopEnv + "=" + childModuleStep + strconv.Itoa(step)}, p.env...), "install", "--frozen")
		if err != nil {
			t.Fatal(err)
		}
		if res.code == 0 {
			break
		}
		if res.code != 9 {
			t.Fatalf("step %d: exit %d\n%s", step, res.code, res.text())
		}
		for _, dir := range p.scratch() {
			left++
			if !strings.HasPrefix(filepath.Base(dir), installBackupPrefix) || !isFile(filepath.Join(dir, scratchMarker)) {
				t.Errorf("step %d: %s is not a marked install backup", step, dir)
			}
			records, err := filepath.Glob(filepath.Join(dir, "*", "replaced"))
			if err != nil {
				t.Fatal(err)
			}
			for _, record := range records {
				content := filepath.Join(filepath.Dir(record), "content")
				if !strings.HasPrefix(readTestFile(t, record), "acme/remote\n") {
					continue
				}
				if there, err := present(content); err != nil {
					t.Fatal(err)
				} else if there {
					backed++
					sameTree(t, "the backup", treeSnapshot(t, content), before)
				}
			}
		}
		p.succeeds("install")
		if scratch := p.scratch(); len(scratch) > 0 {
			t.Errorf("step %d: install left %q", step, scratch)
		}
		if got := p.head("acme/remote"); got != head || p.file("apm.lock.yaml") != lock {
			t.Errorf("step %d: acme/remote is at %s, want %s, and the lock unchanged", step, got, head)
		}
	}
	if left == 0 || backed == 0 {
		t.Fatalf("incomplete coverage: %d backups left, %d with acme/remote", left, backed)
	}
}
