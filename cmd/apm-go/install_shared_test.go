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

func TestSharedModuleTwoSpellings(t *testing.T) {
	const plain, dotted, root = "{git: a/one, path: sub/one}", "{git: a/one, path: ./sub/one}", "{git: a/one, path: .}"
	for _, tc := range []struct {
		name, first, second, transitive string
		uninstall                       map[string]string
	}{
		{"dotted then plain", dotted, plain, "", map[string]string{"a/one/./sub/one": plain}},
		{"plain then dotted", plain, dotted, "", map[string]string{"a/one/./sub/one": plain}},
		{"double slash", "{git: a/one, path: sub//one}", plain, "", map[string]string{"a/one/sub//one": plain}},
		{"dotted, transitive plain", dotted, "", plain, map[string]string{"a/one/./sub/one": "a/lib", "a/lib": dotted}},
		{"plain, transitive dotted", plain, "", dotted, map[string]string{"a/one/sub/one": "a/lib", "a/lib": plain}},
		{"repository and dot", "a/one", root, "", map[string]string{"a/one/.": "a/one"}},
		{"repository, transitive dot", "a/one", "", root, map[string]string{"a/one": "a/lib", "a/lib": "a/one"}},
		{"dot, transitive repository", root, "", "a/one", map[string]string{"a/one/.": "a/lib", "a/lib": root}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			remotes := remotesOn(t, "https://github.com/")
			subdirGitRepo(t, remotes+"/a/a/one.git", map[string]string{
				"apm.yml":                             "name: root\nversion: 1.0.0\n",
				".apm/agents/root.agent.md":           summaryAgentFile("root", "root"),
				"sub/one/apm.yml":                     "name: one\nversion: 1.0.0\n",
				"sub/one/.apm/agents/nested.agent.md": summaryAgentFile("nested", "nested"),
			})
			deps := "    - " + tc.first + "\n"
			if tc.second != "" {
				deps += "    - " + tc.second + "\n"
			} else {
				subdirGitRepo(t, remotes+"/a/a/lib.git", map[string]string{"apm.yml": "name: lib\nversion: 1.0.0\ndependencies:\n  apm:\n    - " + tc.transitive + "\n"})
				deps += "    - a/lib\n"
			}
			shared, agent := "apm_modules/a/one/sub/one/", "nested"
			if strings.Contains(tc.first+tc.second+tc.transitive, "path: .}") {
				shared, agent = "apm_modules/a/one/", "root"
			}
			needed := func(when string) {
				t.Helper()
				for _, file := range []string{shared + ".apm/agents/" + agent + ".agent.md", ".claude/agents/" + agent + ".md"} {
					if !strings.Contains(readTestFile(t, file), agent) {
						t.Errorf("%s: %s has other content", when, file)
					}
				}
			}
			writeDeclaring(t, "", deps)
			wantRun(t, 0, "install")
			needed("install")
			installed := projectState(t)
			same := func(argv ...string) {
				t.Helper()
				wantRun(t, 0, argv...)
				if diff := diffTrees(projectState(t), installed); diff != "" {
					t.Errorf("%v changed the project:\n%s", argv, diff)
				}
			}
			same("install", "--frozen")
			if err := os.RemoveAll("apm_modules"); err != nil {
				t.Fatal(err)
			}
			same("install", "--frozen")
			same("update")

			project := t.TempDir()
			copyDirectory(t, ".", project)
			for name, kept := range tc.uninstall {
				dir := t.TempDir()
				copyDirectory(t, project, dir)
				t.Chdir(dir)
				wantRun(t, 0, "uninstall", name)
				needed("uninstall " + name)
				if manifest := readTestFile(t, "apm.yml"); !strings.HasSuffix(manifest, "  apm:\n    - "+kept+"\n") {
					t.Errorf("uninstall %s left apm.yml\n%s\nwant\n%s", name, manifest, kept)
				}
				installed = projectState(t)
				same("install", "--frozen")
			}
		})
	}
}

func TestSharedModuleSpellingsRefused(t *testing.T) {
	remotesOn(t, "https://github.com/", "https://gitlab.com/")
	type pair struct{ first, second, want string }
	pairs := []pair{
		{"{git: a/one, path: ./sub/one, alias: slot}", "{git: a/one, path: sub/one, alias: slot}", "overlap"},
		{"{git: a/one, path: ./sub/one, alias: one}", "{git: b/two, path: sub/one, alias: one}", "overlap"},
		{"{git: a/one, path: ./x/doc.agent.md}", "{git: a/one, path: x/doc.agent.md}", "overlap"},
		{"{git: a/one, path: ./sub/one}", "{git: https://gitlab.com/a/one, path: sub/one}", "share the lock name a/one"},
		{"{git: a/one, path: ./two}", "{git: https://github.com/a/one/two}", "overlap"},
	}
	writeDeclaring(t, "", "")
	if _, err := os.Stat("APM.YML"); err == nil {
		pairs = append(pairs, pair{"{git: a/one, path: Sub/one}", "{git: a/one, path: sub/one}", "overlap"})
	}
	for _, tc := range pairs {
		for range 2 {
			writeDeclaring(t, "", "    - "+tc.first+"\n    - "+tc.second+"\n")
			for _, args := range [][]string{{"install"}, {"update"}} {
				wantRefusalOutput(t, tc.want, args...)
			}
			tc.first, tc.second = tc.second, tc.first
		}
	}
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
		want := base.first["acme/remote"]
		if len(scratch) > 0 && (strings.HasSuffix(scratch[0], backupDone) || isFile(filepath.Join(scratch[0], scratchDone))) {
			want = second
		}
		if got := p.locked("acme/remote"); got != want {
			t.Errorf("step %d: lock pins %s, want %s", step, got, want)
		}
		if got := pInstall.head("acme/remote"); got != want {
			t.Errorf("step %d: acme/remote is at %s, want %s", step, got, want)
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

func TestUninstall_SharedLocalNameDistinctPaths(t *testing.T) {
	for _, tc := range []struct {
		name   string
		aliasA string
		aliasB string
	}{
		{"one has alias", "aliased", ""},
		{"two distinct aliases", "first", "second"},
		{"neither has alias", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			setTestHome(t, filepath.Join(root, "home"))
			proj := filepath.Join(root, "proj")
			writeCompileFile(t, proj, "a/dep/apm.yml", "name: dep\nversion: 1.0.0\n")
			writeCompileFile(t, proj, "a/dep/.apm/skills/sa/SKILL.md", sharedSkillA)
			writeCompileFile(t, proj, "b/dep/apm.yml", "name: dep\nversion: 2.0.0\n")
			writeCompileFile(t, proj, "b/dep/.apm/skills/sb/SKILL.md", sharedSkillB)
			writeCompileFile(t, proj, ".gitignore", "\n# APM dependencies\napm_modules/\n")

			dirA, dirB := "_local/dep", "_local/dep"
			if tc.aliasA != "" {
				dirA = tc.aliasA
			}
			if tc.aliasB != "" {
				dirB = tc.aliasB
			}
			if dirA != dirB {
				writeCompileFile(t, proj, "apm_modules/"+dirA+"/apm.yml", "name: dep\nversion: 1.0.0\n")
				writeCompileFile(t, proj, "apm_modules/"+dirA+"/.apm/skills/sa/SKILL.md", sharedSkillA)
				writeCompileFile(t, proj, ".claude/skills/sa/SKILL.md", sharedSkillA)
			}
			writeCompileFile(t, proj, "apm_modules/"+dirB+"/apm.yml", "name: dep\nversion: 2.0.0\n")
			writeCompileFile(t, proj, "apm_modules/"+dirB+"/.apm/skills/sb/SKILL.md", sharedSkillB)
			writeCompileFile(t, proj, ".claude/skills/sb/SKILL.md", sharedSkillB)

			depYAML := func(p, alias string) string {
				if alias == "" {
					return "    - " + p + "\n"
				}
				return "    - path: " + p + "\n      alias: " + alias + "\n"
			}
			writeCompileFile(t, proj, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n"+
				depYAML("./a/dep", tc.aliasA)+depYAML("./b/dep", tc.aliasB))

			lockEntry := func(p, alias, ver, skill, hash string) string {
				var b strings.Builder
				b.WriteString("- repo_url: _local/dep\n")
				if alias != "" {
					b.WriteString("  alias: " + alias + "\n")
				}
				b.WriteString("  name: dep\n  version: " + ver + "\n  package_type: apm_package\n")
				if skill != "" {
					b.WriteString("  deployed_files:\n  - .claude/skills/" + skill + "\n  - .claude/skills/" + skill + "/SKILL.md\n")
					b.WriteString("  deployed_file_hashes:\n    .claude/skills/" + skill + "/SKILL.md: " + hash + "\n")
				}
				b.WriteString("  source: local\n  local_path: " + p + "\n")
				return b.String()
			}
			var lock string
			if dirA != dirB {
				lock = "lockfile_version: '1'\napm_version: dev\ndependencies:\n" +
					lockEntry("./a/dep", tc.aliasA, "1.0.0", "sa", sharedHashA) +
					lockEntry("./b/dep", tc.aliasB, "2.0.0", "sb", sharedHashB) +
					"deployments:\n" +
					strings.TrimPrefix(sharedDeployments("sa", "./a/dep", sharedHashA), "deployments:\n") +
					strings.TrimPrefix(sharedDeployments("sb", "./b/dep", sharedHashB), "deployments:\n")
			} else {
				lock = sharedLocalLock("./a/dep", "./b/dep")
			}
			writeCompileFile(t, proj, "apm.lock.yaml", lock)
			t.Chdir(proj)

			for _, check := range []struct {
				args []string
				want string
			}{
				{[]string{"install"}, `have the same directory name "dep"`},
				{[]string{"install", "--frozen"}, `have the same directory name "dep"`},
				{[]string{"update"}, "share the lock name _local/dep"},
			} {
				stdout, _, code := runCompileCLI(t, check.args...)
				if code != 1 || !strings.Contains(stdout, check.want) {
					t.Errorf("%v: exit=%d, want 1 with %q\n%s", check.args, code, check.want, stdout)
				}
			}

			mustRunCLI(t, "uninstall", "./a/dep")

			gotManifest := readFileString(t, "apm.yml")
			wantManifest := "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n" + depYAML("./b/dep", tc.aliasB)
			if gotManifest != wantManifest {
				t.Errorf("apm.yml:\n%s\nwant:\n%s", gotManifest, wantManifest)
			}
			if dirA != dirB {
				mustNotExist(t, "apm_modules/"+dirA, ".claude/skills/sa/SKILL.md")
			}
			if got := readFileString(t, "apm_modules/"+dirB+"/.apm/skills/sb/SKILL.md"); got != sharedSkillB {
				t.Errorf("surviving module skill = %q, want %q", got, sharedSkillB)
			}
			if got := readFileString(t, ".claude/skills/sb/SKILL.md"); got != sharedSkillB {
				t.Errorf("surviving deployed skill = %q, want %q", got, sharedSkillB)
			}
			gotLock := readFileString(t, "apm.lock.yaml")
			if strings.Contains(gotLock, "./a/dep") {
				t.Errorf("apm.lock.yaml still mentions ./a/dep:\n%s", gotLock)
			}
			if !strings.Contains(gotLock, "local_path: ./b/dep\n") {
				t.Errorf("apm.lock.yaml missing ./b/dep:\n%s", gotLock)
			}
			if tc.aliasB != "" && !strings.Contains(gotLock, "alias: "+tc.aliasB+"\n") {
				t.Errorf("apm.lock.yaml missing alias %s:\n%s", tc.aliasB, gotLock)
			}
			mustRunCLI(t, "install", "--frozen")
		})
	}

	t.Run("nested local directories still refused", func(t *testing.T) {
		root := t.TempDir()
		setTestHome(t, filepath.Join(root, "home"))
		proj := filepath.Join(root, "proj")
		writeCompileFile(t, proj, "a/dep/apm.yml", "name: dep\nversion: 1.0.0\n")
		writeCompileFile(t, proj, "b/dep/apm.yml", "name: dep\nversion: 2.0.0\n")
		writeCompileFile(t, proj, "apm.yml", "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n"+
			"    - path: ./a/dep\n      alias: _local\n    - ./b/dep\n")
		t.Chdir(proj)
		stdout, _, code := runCompileCLI(t, "uninstall", "./a/dep")
		if code != 1 || !strings.Contains(stdout, "overlap") {
			t.Errorf("exit=%d, want 1 with overlap\n%s", code, stdout)
		}
	})
}
