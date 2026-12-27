package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const skillShop = "https://git.example.com/acme/shop.git"

func skillCatalog(plugins ...string) string {
	return `{"name":"shop","owner":{"name":"o"},"plugins":[` + strings.Join(plugins, ",") + `]}`
}

func listing(name, source, skills string) string {
	return `{"name":"` + name + `","source":` + source + `,"strict":false,"skills":` + skills + `}`
}

func skillRepo(t *testing.T, plugins ...string) string {
	t.Helper()
	root := remotesOn(t, "https://git.example.com/", "https://github.com/")
	files := map[string]string{".claude-plugin/marketplace.json": skillCatalog(plugins...), "other/o1/SKILL.md": "---\nname: o1\n---\no1\n"}
	for _, name := range []string{"docx", "pdf", "xlsx"} {
		files["skills/"+name+"/SKILL.md"] = "---\nname: " + name + "\ndescription: d\n---\n" + name + "\n"
	}
	dir := filepath.Join(root, "a", "acme", "shop.git")
	subdirGitRepo(t, dir, files)
	gitCmd(t, dir, "branch", "-M", "main")
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n")
	return dir
}

func wantSkills(t *testing.T, names ...string) {
	t.Helper()
	for _, dir := range []string{".claude/skills", ".agents/skills"} {
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		var got []string
		for _, e := range entries {
			if _, err := os.Stat(filepath.Join(dir, e.Name(), "SKILL.md")); err == nil {
				got = append(got, e.Name())
			}
		}
		if !slices.Equal(got, names) {
			t.Errorf("%s has the skills %v, want %v", dir, got, names)
		}
	}
}

func wantLockedSkills(t *testing.T, key string, names ...string) {
	t.Helper()
	row := readLock(t).FindByKey(key)
	if row == nil || !slices.Equal(row.SkillSubset, names) {
		t.Errorf("the lock row of %s is %+v, want the skills %v", key, row, names)
	}
}

const skillEntry = "dependencies:\n  apm:\n    - name: office\n      marketplace: shop\n"

func TestPluginInstallsTheSkillsItsEntryLists(t *testing.T) {
	for _, c := range []struct{ name, source, skills, key, want string }{
		{"two of three", `"./"`, `["./skills/xlsx","./skills/docx"]`, "acme/shop", "docx xlsx"},
		{"one path", `"./"`, `"./skills/xlsx"`, "acme/shop", "xlsx"},
		{"a directory of skills", `"./"`, `["./skills/"]`, "acme/shop", "docx pdf xlsx"},
		{"source is the directory of skills", `"./skills"`, `["./xlsx"]`, "acme/shop/skills", "xlsx"},
	} {
		for _, form := range []string{"argument", "entry"} {
			t.Run(c.name+" "+form, func(t *testing.T) {
				skillRepo(t, listing("office", c.source, c.skills))
				names := strings.Fields(c.want)
				install := []string{"install", "office@shop"}
				if form == "entry" {
					install = install[:1]
					writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"+skillEntry)
				}
				wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
				wantRun(t, 0, install...)
				wantSkills(t, names...)
				wantLockedSkills(t, c.key, names...)
				before := projectState(t)
				if written := strings.Contains(before["apm.yml"], "skills:\n"); written != (form == "argument") {
					t.Errorf("apm.yml:\n%s", before["apm.yml"])
				}
				for _, again := range []string{"install", "update"} {
					wantRun(t, 0, again)
					if after := projectState(t); after["apm.yml"] != before["apm.yml"] || after["apm.lock.yaml"] != before["apm.lock.yaml"] {
						t.Errorf("%s changed the project:\n%s\n%s", again, after["apm.yml"], after["apm.lock.yaml"])
					}
					wantSkills(t, names...)
				}
				removeInstalled(t)
				if err := os.RemoveAll(".agents"); err != nil {
					t.Fatal(err)
				}
				wantRun(t, 0, "install", "--frozen")
				wantSkills(t, names...)
				wantRun(t, 0, "uninstall", "office@shop")
				wantSkills(t)
			})
		}
	}
}

func TestPluginOfADirectoryOfSkillsInstallsThem(t *testing.T) {
	skillRepo(t, `{"name":"office","source":"./skills"}`)
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRun(t, 0, "install", "office@shop")
	wantSkills(t, "docx", "pdf", "xlsx")
	before := projectState(t)
	wantRun(t, 0, "install")
	if after := projectState(t); after["apm.lock.yaml"] != before["apm.lock.yaml"] {
		t.Errorf("a second install changed the lock:\n%s\n%s", before["apm.lock.yaml"], after["apm.lock.yaml"])
	}
	removeInstalled(t)
	if err := os.RemoveAll(".agents"); err != nil {
		t.Fatal(err)
	}
	wantRun(t, 0, "install", "--frozen")
	wantSkills(t, "docx", "pdf", "xlsx")
}

func TestPluginSkillListThatCannotBeFollowedStopsTheInstall(t *testing.T) {
	for _, c := range []struct{ name, skills, want string }{
		{"unknown", `["./skills/xlsx","./skills/nope"]`, `lists the skill "./skills/nope", which its package does not have; it has docx, pdf, xlsx`},
		{"elsewhere", `["./other/o1"]`, `lists the skill "./other/o1", which is not in a place apm-go installs skills from`},
		{"parent", `["../skills/xlsx"]`, `'skills'`},
		{"number", `[1]`, `'skills' has to be a path or a list of paths`},
		{"object", `{"a":"b"}`, `'skills' has to be a path or a list of paths`},
	} {
		t.Run(c.name, func(t *testing.T) {
			skillRepo(t, listing("office", `"./"`, c.skills))
			wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
			wantRefusalOutput(t, c.want, "install", "office@shop")
			writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"+skillEntry)
			wantRefusalOutput(t, c.want, "install")
		})
	}
}

func TestSkillFlagNarrowsThePluginsList(t *testing.T) {
	skillRepo(t, listing("office", `"./"`, `["./skills/xlsx","./skills/docx"]`))
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRefusalOutput(t, `unknown skill(s) pdf; office@shop offers docx, xlsx`, "install", "office@shop", "--skill", "pdf")
	wantRun(t, 0, "install", "office@shop", "--skill", "xlsx")
	wantSkills(t, "xlsx")
	wantLockedSkills(t, "acme/shop", "xlsx")
	if out := wantRun(t, 0, "install", "office@shop"); !strings.Contains(out, " i office@shop also has docx; ") {
		t.Errorf("a second install does not name the skill that is left out:\n%s", out)
	}
	wantSkills(t, "xlsx")
	wantRun(t, 0, "install", "office@shop", "--skill", "docx")
	wantSkills(t, "docx", "xlsx")
	wantRun(t, 0, "install", "office@shop", "--skill", "docx")
	wantSkills(t, "docx")
	wantRun(t, 0, "install", "office@shop", "--skill", "*")
	wantSkills(t, "docx", "xlsx")
}

func TestSkillListOfALocalMarketplace(t *testing.T) {
	skillRepo(t)
	dir := filepath.Join(t.TempDir(), "catalog")
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), skillCatalog(listing("office", `"./office"`, `["./skills/xlsx"]`)))
	writeTestFile(t, filepath.Join(dir, "office", "apm.yml"), "name: office\nversion: 1.0.0\n")
	for _, name := range []string{"docx", "xlsx"} {
		writeTestFile(t, filepath.Join(dir, "office", "skills", name, "SKILL.md"), "---\nname: "+name+"\n---\n"+name+"\n")
	}
	wantRun(t, 0, "marketplace", "add", dir, "--name", "shop")
	whole := "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"
	for _, c := range []struct{ manifest, arg string }{{whole, "office@shop"}, {whole + skillEntry, ""}} {
		writeTestFile(t, "apm.yml", c.manifest)
		wantRun(t, 0, strings.Fields("install "+c.arg)...)
		wantSkills(t, "xlsx")
		wantLockedSkills(t, "_local/office", "xlsx")
		before := projectState(t)
		for _, again := range []string{"install", "update", "install --frozen"} {
			wantRun(t, 0, strings.Fields(again)...)
			if after := projectState(t); after["apm.lock.yaml"] != before["apm.lock.yaml"] {
				t.Errorf("%s changed the lock:\n%s", again, after["apm.lock.yaml"])
			}
			wantSkills(t, "xlsx")
		}
		wantRun(t, 0, "uninstall", "office@shop")
		wantSkills(t)
	}
}

func TestPluginsOfOneRepositoryAddTheirSkills(t *testing.T) {
	skillRepo(t, listing("office", `"./"`, `["./skills/docx"]`), listing("sheets", `"./"`, `["./skills/xlsx"]`))
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRun(t, 0, "install", "office@shop")
	wantSkills(t, "docx")
	wantRun(t, 0, "install", "sheets@shop")
	wantSkills(t, "docx", "xlsx")
	wantLockedSkills(t, "acme/shop", "docx", "xlsx")

	skillRepo(t, listing("office", `"./"`, `["./skills/docx"]`), listing("sheets", `"./"`, `["./skills/xlsx"]`))
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRun(t, 0, "install", "office@shop", "sheets@shop")
	wantSkills(t, "docx", "xlsx")
}

func TestPluginListLeavesAPackageTheUserDeclaredWhole(t *testing.T) {
	skillRepo(t, listing("office", `"./"`, `["./skills/docx"]`))
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\ndependencies:\n  apm:\n    - git: https://git.example.com/acme/shop\n")
	wantRun(t, 0, "install")
	wantRun(t, 0, "install", "office@shop")
	wantSkills(t, "docx", "pdf", "xlsx")
}

func TestInstallAgainGivesAnOldEntryThePluginsList(t *testing.T) {
	repo := skillRepo(t, `{"name":"office","source":"./"}`)
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRun(t, 0, "install", "office@shop")
	wantSkills(t, "docx", "pdf", "xlsx")
	writeTestFile(t, filepath.Join(repo, ".claude-plugin", "marketplace.json"), skillCatalog(listing("office", `"./"`, `["./skills/docx"]`)))
	gitCmd(t, repo, "commit", "-am", "list")
	wantRun(t, 0, "marketplace", "update", "shop")
	wantRun(t, 0, "install", "office@shop")
	wantSkills(t, "docx")
	wantLockedSkills(t, "acme/shop", "docx")
}

func TestShorterPluginListIsTakenWithTheSkillWildcard(t *testing.T) {
	office := func(skills string) string { return listing("office", `"./"`, skills) }
	sheets := listing("sheets", `"./"`, `["./skills/pdf"]`)
	repo := skillRepo(t, office(`["./skills/docx","./skills/xlsx"]`), sheets)
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRun(t, 0, "install", "office@shop")
	writeTestFile(t, filepath.Join(repo, ".claude-plugin", "marketplace.json"), skillCatalog(office(`["./skills/docx"]`), sheets))
	gitCmd(t, repo, "commit", "-am", "list")
	wantRun(t, 0, "marketplace", "update", "shop")
	want := func(argv string, names ...string) {
		t.Helper()
		t.Log(argv + "\n" + wantRun(t, 0, strings.Fields(argv)...))
		wantSkills(t, names...)
		wantLockedSkills(t, "acme/shop", names...)
		if got := readTestFile(t, "apm.yml"); !strings.HasSuffix(got, "      skills:\n        - "+strings.Join(names, "\n        - ")+"\n") {
			t.Errorf("after %s, apm.yml is\n%s\nwant the skills %v", argv, got, names)
		}
	}
	want("install office@shop", "docx", "xlsx")
	want("update", "docx", "xlsx")
	want("install office@shop --skill *", "docx")
	want("install sheets@shop", "docx", "pdf")
	want("install office@shop --skill *", "docx")
	want("install office@shop sheets@shop --skill *", "docx", "pdf")
}

func TestUpdateFollowsTheListOfAMarketplaceEntry(t *testing.T) {
	repo := skillRepo(t, listing("office", `"./"`, `["./skills/docx"]`))
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\n"+skillEntry)
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	wantRun(t, 0, "install")
	writeTestFile(t, filepath.Join(repo, ".claude-plugin", "marketplace.json"), skillCatalog(listing("office", `"./"`, `["./skills/pdf"]`)))
	gitCmd(t, repo, "commit", "-am", "list")
	wantRun(t, 0, "marketplace", "update", "shop")
	wantRun(t, 0, "install")
	wantSkills(t, "docx")
	if out := wantRun(t, 0, "update", "--dry-run"); strings.Contains(out, "Already up to date") {
		t.Errorf("update --dry-run does not see the new list:\n%s", out)
	}
	wantRun(t, 0, "update")
	wantSkills(t, "pdf")
	wantLockedSkills(t, "acme/shop", "pdf")
}

func TestPluginListHoldsForADependencyOfADependency(t *testing.T) {
	repo := skillRepo(t, listing("office", `"./"`, `["./skills/docx"]`))
	wantRun(t, 0, "marketplace", "add", skillShop, "--name", "shop")
	subdirGitRepo(t, filepath.Join(repo, "..", "..", "..", "b", "acme", "mid.git"), agentPackage("mid", skillEntry))
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\ndependencies:\n  apm:\n    - acme/mid\n")
	wantRun(t, 0, "install")
	wantSkills(t, "docx")
	wantLockedSkills(t, "acme/shop", "docx")
	before := projectState(t)
	wantRun(t, 0, "install")
	wantRun(t, 0, "update")
	if after := projectState(t); after["apm.lock.yaml"] != before["apm.lock.yaml"] {
		t.Errorf("the lock changed:\n%s\n%s", before["apm.lock.yaml"], after["apm.lock.yaml"])
	}
	wantSkills(t, "docx")
	removeInstalled(t)
	if err := os.RemoveAll(".agents"); err != nil {
		t.Fatal(err)
	}
	wantRun(t, 0, "install", "--frozen")
	wantSkills(t, "docx")
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\ndependencies:\n  apm:\n    - acme/mid\n    - git: https://git.example.com/acme/shop\n")
	wantRun(t, 0, "install")
	wantSkills(t, "docx", "pdf", "xlsx")
}

func TestSkillsOfAPackageOnAnotherHostAreLocked(t *testing.T) {
	skillRepo(t)
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude, codex]\ndependencies:\n  apm:\n    - git: https://git.example.com/acme/shop\n      skills: [docx]\n")
	wantRun(t, 0, "install")
	wantSkills(t, "docx")
	wantLockedSkills(t, "acme/shop", "docx")
}
