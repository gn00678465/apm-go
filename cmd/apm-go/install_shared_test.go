package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestSharedModuleDirectory(t *testing.T) {
	remotesOn(t, "https://github.com/")
	for _, tc := range []struct{ first, second, want string }{
		{"{git: a/one, alias: same}", "{git: b/two, alias: same}", "apm_modules/same"},
		{"{git: a/one, alias: b}", "b/two", "apm_modules/b/two"},
		{"gitlab.com/a/one#main", "git.example.test/a/one#main", "git.example.test/a/one"},
		{"{git: https://gitlab.com/a/one, alias: x}", "{git: https://git.example.test/a/one, alias: y}", "gitlab.com/a/one"},
		{"https://git.example.test:123/a/one", "https://git.example.test:456/a/one", ":456"},
		{"a/one/x/doc.agent.md", "a/one/y/doc.prompt.md", "apm_modules/a/one-doc"},
		{"a/one/x/doc.agent.md", "a/one-doc", "apm_modules/a/one-doc"},
		{"https://gitlab.com/a/one.git", "https://gitlab.com/a/one/two.git", "apm_modules/a/one/two"},
		{"./lib/a", "{git: b/two, alias: _local}", "apm_modules/_local/a"},
	} {
		for range 2 {
			writeDeclaring(t, "", "    - "+tc.first+"\ndevDependencies:\n  apm:\n    - "+tc.second+"\n")
			wantRefusalOutput(t, tc.want, "install", "--frozen")
			tc.first, tc.second = tc.second, tc.first
		}
	}
	writeDeclaring(t, "", "    - {git: a/one, alias: same}\n    - {git: b/two, alias: same}\n")
	for _, args := range [][]string{{"install"}, {"install", "a/one"}, {"update"}, {"update", "a/one"}, {"update", "--dry-run"}, {"uninstall", "a/one"}} {
		wantRefusalOutput(t, "apm_modules/same", args...)
	}
	writeDeclaring(t, "", "    - a/one\n")
	wantRefusalOutput(t, "gitlab.com/a/one", "install", "gitlab.com/a/one")
}

func TestSharedModuleTransitive(t *testing.T) {
	root := remotesOn(t, "https://github.com/")
	subdirGitRepo(t, root+"/a/a/parent.git", map[string]string{"apm.yml": "name: parent\nversion: 1.0.0\ndependencies:\n  apm:\n    - {git: b/two, alias: slot}\n"})
	writeDeclaring(t, "", "    - a/parent\n    - {git: c/one, alias: slot}\n")
	for _, args := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
		wantRefusalOutput(t, "required by a/parent", args...)
	}
	mustNotExist(t, "apm_modules")
	writeTestFile(t, "apm_modules/a/parent/keep", "existing")
	wantRefusalOutput(t, "b/two", "install")
	if got := readTestFile(t, "apm_modules/a/parent/keep"); got != "existing" {
		t.Fatalf("existing module dir changed: %q", got)
	}
}

func TestSharedModuleScopedUpdateTransitive(t *testing.T) {
	root := remotesOn(t, "https://github.com/")
	parentRepo := root + "/a/a/parent.git"
	subdirGitRepo(t, parentRepo, map[string]string{"apm.yml": "name: parent\nversion: 1.0.0\n"})
	subdirGitRepo(t, root+"/a/c/one.git", map[string]string{"apm.yml": "name: one\nversion: 1.0.0\n"})
	writeDeclaring(t, "", "    - a/parent\n    - {git: c/one, alias: slot}\n")
	wantRun(t, 0, "install")
	writeTestFile(t, filepath.Join(parentRepo, "apm.yml"), "name: parent\nversion: 1.0.1\ndependencies:\n  apm:\n    - {git: b/two, alias: slot}\n")
	gitCmd(t, parentRepo, "add", "--", "apm.yml")
	gitCmd(t, parentRepo, "commit", "-m", "v2")
	wantRefusalOutput(t, "required by a/parent", "update", "a/parent")
	wantRefusalOutput(t, "required by a/parent", "update", "--dry-run", "a/parent")
}

func TestSharedModuleFrozenAndUninstall(t *testing.T) {
	remotesOn(t, "https://github.com/")
	writeDeclaring(t, "", "    - a/one\n    - b/two\n")
	writeTestFile(t, "apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n- repo_url: a/one\n  alias: slot\n- repo_url: b/two\n  alias: slot\n")
	writeTestFile(t, "apm_modules/slot/keep", "existing")
	wantRefusalOutput(t, "apm_modules/slot", "install", "--frozen")
	wantRefusalOutput(t, "apm_modules/slot", "uninstall", "a/one")
}

func TestSharedModuleFrozenWithoutManifestCaseFold(t *testing.T) {
	remotesOn(t, "https://github.com/")
	writeTestFile(t, "apm.lock.yaml", "lockfile_version: '1'\ndependencies:\n- repo_url: a/one\n  alias: Al\n- repo_url: b/two\n  alias: al\n")
	if _, err := os.Stat("APM.LOCK.YAML"); err == nil {
		wantRefusalOutput(t, "apm_modules/Al", "install", "--frozen")
	}
}

func TestSharedModuleCredentialsRedacted(t *testing.T) {
	remotesOn(t, "https://github.com/")
	writeDeclaring(t, "", "    - {git: https://bob:supersecret@gitlab.com/a/one}\n    - git.example.test/a/one\n")
	before := projectState(t)
	out := wantRun(t, 1, "install")
	if strings.Contains(out, "supersecret") {
		t.Fatalf("credentials leaked in output:\n%s", out)
	}
	if !strings.Contains(out, "gitlab.com/a/one") {
		t.Fatalf("expected host in output:\n%s", out)
	}
	if after := projectState(t); len(diffTrees(after, before)) != 0 {
		t.Fatalf("install changed project:\n%s", diffTrees(after, before))
	}
}

func TestSharedModuleAllowsRepositoryAndItsSubdirectory(t *testing.T) {
	root := remotesOn(t, "https://github.com/")
	subdirGitRepo(t, root+"/a/a/one.git", map[string]string{"apm.yml": "name: one\nversion: 1.0.0\n", "child/apm.yml": "name: child\nversion: 1.0.0\n"})
	writeDeclaring(t, "", "    - a/one\n    - a/one/child\n")
	wantRun(t, 0, "install")
	mustExist(t, "apm_modules/a/one/apm.yml", "apm_modules/a/one/child/apm.yml")
}

func TestSharedModuleCaseAndSource(t *testing.T) {
	remotesOn(t, "https://github.com/")
	writeDeclaring(t, "", "    - {git: a/one, alias: Al}\n    - {git: b/two, alias: al}\n")
	if _, err := os.Stat("APM.YML"); err == nil {
		wantRefusalOutput(t, "apm_modules/Al", "install", "--frozen")
	} else {
		wantRefusalOutput(t, "requires a lockfile", "install", "--frozen")
	}
	writeDeclaring(t, "registries:\n  local:\n    url: http://127.0.0.1:1\n    insecure: true\n  default: local\n", "    - {id: acme/sample, version: 1.0.0, alias: slot}\n    - {git: a/one, alias: slot}\n")
	wantRefusalOutput(t, "apm_modules/slot", "install")
	registerPlugin(t, `{"source":"url","url":"https://git.example.com/acme/demo"}`)
	writeDeclaring(t, "", "    - github.com/acme/demo\n    - {name: demo, marketplace: shop}\n")
	wantRefusalOutput(t, "demo@shop", "install")
}

func TestStoppedInstall_AfterModuleStep(t *testing.T) {
	t.Parallel()
	base, _, _ := newStoppedProject(t)
	manifest := base.file("apm.yml")
	second := gitCmd(t, filepath.Join(base.dir, "acme", "remote"), "rev-parse", "HEAD")
	cloneProject := func(src *restoreProject, name string) *restoreProject {
		dir := filepath.Join(t.TempDir(), name)
		copyDirectory(t, src.dir, dir)
		dp := *src.dryRunProject
		dp.dir = dir
		cp := *src
		cp.dryRunProject = &dp
		return &cp
	}
	stopInstallAt := func(t *testing.T, step int) (p *restoreProject, stopped bool) {
		t.Helper()
		p = cloneProject(base, "stop-"+strconv.Itoa(step))
		p.write(map[string]string{"apm.yml": strings.Replace(manifest, "acme/remote#main", "acme/remote#"+second, 1)})
		res, err := runChild(p.dir, p.home, append([]string{childStopEnv + "=" + childModuleStep + strconv.Itoa(step)}, p.env...), "install")
		if err != nil {
			t.Fatal(err)
		}
		p.write(map[string]string{"apm.yml": manifest})
		if res.code == 0 {
			return p, false
		}
		if res.code != 9 {
			t.Fatalf("step %d: exit %d\n%s", step, res.code, res.text())
		}
		return p, true
	}

	steps := 0
	restored := false
	refusedEdited := false
	for step := 1; ; step++ {
		p, stopped := stopInstallAt(t, step)
		if !stopped {
			break
		}
		steps = step
		scratch := p.scratch()
		for _, dir := range scratch {
			if !strings.HasPrefix(filepath.Base(dir), installBackupPrefix) {
				t.Fatalf("step %d: unexpected scratch dir %q", step, dir)
			}
		}
		if got := p.deps("list"); strings.Contains(got, installBackupPrefix) || strings.Contains(got, "orphaned") {
			t.Errorf("step %d: deps list leaked scratch or orphan:\n%s", step, got)
		}
		if res := p.run("update", "--dry-run"); res.code != 0 {
			t.Fatalf("step %d: update --dry-run exit %d\n%s", step, res.code, res.text())
		}
		if len(scratch) > 0 && len(p.scratch()) != len(scratch) {
			t.Errorf("step %d: update --dry-run removed scratch %q", step, scratch)
		}

		pFrozen := cloneProject(p, "frozen")
		lockBefore := pFrozen.file("apm.lock.yaml")
		deployedBefore := treeOf(t, filepath.Join(pFrozen.dir, ".claude"))
		if res := pFrozen.run("install", "--frozen"); res.code != 0 && res.code != 1 {
			t.Fatalf("step %d: install --frozen exit %d\n%s", step, res.code, res.text())
		}
		if pFrozen.file("apm.lock.yaml") != lockBefore {
			t.Errorf("step %d: install --frozen changed lock", step)
		}
		sameTree(t, "install --frozen", treeOf(t, filepath.Join(pFrozen.dir, ".claude")), deployedBefore)
		if len(scratch) > 0 && len(pFrozen.scratch()) != len(scratch) {
			t.Errorf("step %d: install --frozen removed scratch %q", step, scratch)
		}

		hasContent := false
		if len(scratch) > 0 && !strings.HasSuffix(scratch[0], backupDone) &&
			isFile(filepath.Join(scratch[0], "0", "replaced")) &&
			isFile(filepath.Join(scratch[0], "0", "written")) {
			if _, err := os.Stat(filepath.Join(scratch[0], "0", "content")); err == nil {
				hasContent = true
			}
		}

		pInstall := cloneProject(p, "install")
		out := pInstall.succeeds("install")
		if left := pInstall.scratch(); len(left) > 0 {
			t.Errorf("step %d: install left %q", step, left)
		}
		if strings.Contains(out, "stopped update") {
			t.Errorf("step %d: install misattributed backup to update:\n%s", step, out)
		}
		if strings.Contains(out, " i Restored apm_modules/acme/remote, which a stopped install had replaced\n") {
			restored = true
		}
		if got := pInstall.head("acme/remote"); got != base.first["acme/remote"] {
			t.Errorf("step %d: acme/remote is at %s, want %s", step, got, base.first["acme/remote"])
		}

		pUpdate := cloneProject(p, "update")
		pUpdate.succeeds("update")
		if left := pUpdate.scratch(); len(left) > 0 {
			t.Errorf("step %d: update left %q", step, left)
		}

		pUninstall := cloneProject(p, "uninstall")
		pUninstall.succeeds("uninstall", "acme/other")
		if len(scratch) > 0 && len(pUninstall.scratch()) == 0 {
			t.Errorf("step %d: uninstall removed install scratch", step)
		}

		if hasContent {
			pEdited := cloneProject(p, "edited")
			note := filepath.Join(pEdited.dir, "apm_modules", "acme", "remote", "NOTE")
			pEdited.write(map[string]string{"apm_modules/acme/remote/NOTE": "mine"})
			for _, argv := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
				res := pEdited.run(argv...)
				if res.code != 1 {
					t.Errorf("step %d %v: exit %d, want 1\n%s", step, argv, res.code, res.text())
				}
				if !strings.Contains(res.text(), "which a stopped install replaced") {
					t.Errorf("step %d %v: missing stopped install message:\n%s", step, argv, res.text())
				}
				if _, err := os.Stat(note); err != nil {
					t.Fatalf("step %d %v: user file NOTE was removed", step, argv)
				}
			}
			refusedEdited = true
		}
	}
	if steps == 0 || !restored || !refusedEdited {
		t.Fatalf("incomplete coverage: steps=%d restored=%v refusedEdited=%v", steps, restored, refusedEdited)
	}
}
