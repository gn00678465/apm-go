package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const upToDateLine = " i Already up to date\n"

func writeLocalCatalog(t *testing.T, dir, source string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":`+source+`}]}`)
}

func needsDemo(t *testing.T, marketplace string) {
	t.Helper()
	subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n"+pluginEntry("demo@"+marketplace)))
}

func TestDependencyUsesALocalMarketplace(t *testing.T) {
	for _, declared := range []bool{true, false} {
		name := map[bool]string{true: "declared", false: "registered"}[declared]
		t.Run(name, func(t *testing.T) {
			declaringProject(t)
			dir := localCatalogDir(t, "from a")
			needsDemo(t, "shop")
			marketplaces := declareShop(dir)
			if !declared {
				marketplaces = ""
				wantRun(t, 0, "marketplace", "add", dir, "--name", "shop")
			}
			writeDeclaring(t, marketplaces, "    - acme/par\n")
			p := sharedPackage{row: "_local/demo"}

			if out := wantRun(t, 0, "update", "--dry-run"); !strings.Contains(out, " + "+filepath.Join(dir, "demo")+" (new)\n") {
				t.Errorf("update --dry-run printed\n%s", out)
			}
			mustNotExist(t, "apm_modules", "apm.lock.yaml")
			wantSettled(t)
			p.wantInstalled(t)
			row := readLock(t).FindByKey("_local/demo")
			if row.Source != "local" || row.LocalPath != filepath.Join(dir, "demo") || row.ResolvedBy != "acme/par" || row.Depth != 2 ||
				row.DiscoveredVia != "shop" || row.MarketplacePluginName != "demo" || row.ResolvedCommit != "" {
				t.Errorf("lock row = %+v", *row)
			}
			if out := wantRun(t, 0, "update", "--dry-run"); !strings.Contains(out, upToDateLine) {
				t.Errorf("update --dry-run printed\n%s", out)
			}

			for _, gone := range []string{"apm_modules/_local", ".claude"} {
				if err := os.RemoveAll(gone); err != nil {
					t.Fatal(err)
				}
			}
			wantRun(t, 0, "install", "--frozen")
			p.wantInstalled(t)

			for rel, content := range demoPackage("from b") {
				writeTestFile(t, filepath.Join(dir, "demo", filepath.FromSlash(rel)), content)
			}
			if out := wantRun(t, 0, "update", "--dry-run"); strings.Contains(out, upToDateLine) {
				t.Errorf("update --dry-run printed\n%s", out)
			}
			wantRun(t, 0, "update")
			wantDemoText(t, "from b")
			wantRun(t, 0, "install", "--frozen")

			wantRun(t, 0, "uninstall", "acme/par")
			p.wantGone(t)
		})
	}
}

func TestLocalPackageOfAMarketplaceIsCheckedLikeADirectOne(t *testing.T) {
	declaringProject(t)
	dir := localCatalogDir(t, "from a")
	needsDemo(t, "shop")
	for rel, content := range demoPackage("mine") {
		writeTestFile(t, filepath.Join("demo", filepath.FromSlash(rel)), content)
	}
	writeDeclaring(t, declareShop(dir), "    - ./demo\n")
	wantRun(t, 0, "install")

	writeDeclaring(t, declareShop(dir), "    - ./demo\n    - acme/par\n")
	for _, argv := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
		out := wantRun(t, 1, argv...)
		if !strings.Contains(out, "have the same directory name \"demo\"") {
			t.Errorf("apm-go %v printed\n%s", argv, out)
		}
		wantDemoText(t, "mine")
	}

	project, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	above := t.TempDir()
	writeLocalCatalog(t, above, `"./project"`)
	inner := filepath.Join(above, "project", "inner")
	if err := os.MkdirAll(inner, 0o755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(above, "project", "apm.yml"), "name: outer\nversion: 1.0.0\n")
	if err := os.Rename(filepath.Join(project, "acme"), filepath.Join(inner, "acme")); err != nil {
		t.Fatal(err)
	}
	t.Chdir(inner)
	writeDeclaring(t, declareShop(above), "    - acme/par\n")
	for _, argv := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
		if out := wantRun(t, 1, argv...); !strings.Contains(out, "is the project directory or one of its parent directories") {
			t.Errorf("apm-go %v printed\n%s", argv, out)
		}
		mustNotExist(t, "apm_modules/_local", "apm.lock.yaml", ".claude")
	}
}

func TestSelectionOfALocalMarketplaceIsFollowed(t *testing.T) {
	const git, dir = `{"source":"github","repo":"acme/other"}`, `"./demo"`
	for _, requested := range []string{"root", "dependency"} {
		for _, change := range [][2]string{{git, dir}, {dir, git}} {
			name := requested + " " + map[string]string{git: "git to directory", dir: "directory to git"}[change[0]]
			t.Run(name, func(t *testing.T) {
				declaringProject(t)
				catalog := localCatalogDir(t, "from a")
				needsDemo(t, "shop")
				entry := pluginEntry("demo@shop")
				if requested == "dependency" {
					entry = "    - acme/par\n"
				}
				text := map[string]string{git: "from b", dir: "from a"}
				row := map[string]string{git: "acme/other", dir: "_local/demo"}
				shown := map[string]string{git: "acme/other", dir: filepath.Join(catalog, "demo")}
				writeLocalCatalog(t, catalog, change[0])
				writeDeclaring(t, declareShop(catalog), entry)
				wantSettled(t)
				wantDemoText(t, text[change[0]])

				writeLocalCatalog(t, catalog, change[1])
				out := wantRun(t, 1, "install", "--frozen")
				want := "declared source differs from apm.lock.yaml: the catalog now selects " + shown[change[1]] + ", but apm.lock.yaml pins " + shown[change[0]] + ". Nothing was changed."
				if !strings.Contains(out, want) {
					t.Errorf("install --frozen printed\n%s\nwant\n%s", out, want)
				}
				wantDemoText(t, text[change[0]])
				wantRun(t, 0, "install")
				wantDemoText(t, text[change[1]])
				lock := readLock(t)
				if lock.FindByKey(row[change[1]]) == nil || lock.FindByKey(row[change[0]]) != nil {
					t.Errorf("lock rows = %+v", lock.Dependencies)
				}
				wantSettled(t)
			})
		}
	}
}

func TestRefOfALocalMarketplaceIsFollowed(t *testing.T) {
	declaringProject(t)
	gitCmd(t, "acme/demo", "tag", "v1.0.0")
	writeTestFile(t, "acme/demo/.apm/agents/demo.agent.md", "---\nname: demo\ndescription: d\n---\nlater\n")
	gitCmd(t, "acme/demo", "commit", "-am", "later")
	gitCmd(t, "acme/demo", "tag", "v1.1.0")
	catalog := localCatalogDir(t, "unused")
	at := func(ref string) {
		writeLocalCatalog(t, catalog, `{"source":"github","repo":"acme/demo","ref":"`+ref+`"}`)
	}
	ref := func() string { return readLock(t).FindByKey("acme/demo").ResolvedRef }
	at("v1.0.0")
	writeDeclaring(t, declareShop(catalog), demoObjectEntry)
	wantSettled(t)

	at("v1.1.0")
	wantRefusal(t, "Failed to resolve marketplace dependency 'demo' from marketplace 'shop': declared source differs from apm.lock.yaml: the catalog now selects acme/demo#v1.1.0, but apm.lock.yaml pins acme/demo#v1.0.0. ", "install", "--frozen")
	wantRun(t, 0, "install")
	if ref() != "v1.1.0" {
		t.Errorf("lock pins %s", ref())
	}
	wantSettled(t)

	writeDeclaring(t, declareShop(catalog), strings.TrimSuffix(demoObjectEntry, "\n")+"\n      version: v1.0.0\n")
	wantRun(t, 0, "install")
	if ref() != "v1.0.0" {
		t.Errorf("lock pins %s, want the version of the entry", ref())
	}
	wantSettled(t)
}

func TestRefusedLocalPackageLeavesApmModulesAsItWas(t *testing.T) {
	const declares, unknown = "Dependency 'dep' declares 'marketplaces', ", "Failed to resolve marketplace dependency 'demo' from marketplace 'tools' (required by _local/dep): "
	manifests := map[string]string{
		"name: dep\nversion: 2.0.0\nmarketplaces: []\n":                                  declares,
		"name: dep\nversion: 2.0.0\ndependencies:\n  apm:\n" + pluginEntry("demo@tools"): unknown,
	}
	for _, requested := range []string{"root", "marketplace entry", "dependency"} {
		for manifest, want := range manifests {
			t.Run(requested+" "+strings.Fields(want)[0], func(t *testing.T) {
				declaringProject(t)
				needsDemo(t, "shop")
				dep := filepath.Join(t.TempDir(), "dep")
				good := func() {
					for rel, content := range agentPackage("dep", "") {
						writeTestFile(t, filepath.Join(dep, filepath.FromSlash(rel)), content)
					}
				}
				good()
				writeLocalCatalog(t, filepath.Dir(dep), `"./dep"`)
				entry := map[string]string{"root": "    - " + filepath.ToSlash(dep) + "\n", "marketplace entry": demoObjectEntry, "dependency": "    - acme/par\n"}[requested]
				writeDeclaring(t, declareShop(filepath.Dir(dep)), entry)
				wantRun(t, 0, "install")

				writeTestFile(t, filepath.Join(dep, "apm.yml"), manifest)
				for _, argv := range [][]string{{"install"}, {"update"}, {"update", "--dry-run"}} {
					wantRefusal(t, want, argv...)
				}
				if err := os.RemoveAll("apm_modules/_local"); err != nil {
					t.Fatal(err)
				}
				for _, argv := range [][]string{{"install", "--frozen"}, {"install"}, {"update"}} {
					wantRefusal(t, want, argv...)
					mustNotExist(t, "apm_modules/_local/dep")
				}

				good()
				wantSettled(t)
			})
		}
	}
}

func TestPackageThatWasRefusedInstallsOnceItsSourceIsRight(t *testing.T) {
	declaringProject(t)
	subdirGitRepo(t, "acme/mid", agentPackage("mid", "marketplaces: []\n"))
	writeDeclaring(t, "", "    - acme/mid\n")
	fix := func(manifest string) {
		writeTestFile(t, "acme/mid/apm.yml", manifest)
		gitCmd(t, "acme/mid", "commit", "-am", "change")
	}
	wantRefusal(t, "Dependency 'mid' declares 'marketplaces', ", "install")
	fix("name: mid\nversion: 1.0.0\n")
	wantSettled(t)

	fix("name: mid\nversion: 1.1.0\nmarketplaces: []\n")
	wantRefusal(t, "Dependency 'mid' declares 'marketplaces', ", "update")
	wantSettledInstall(t)
	fix("name: mid\nversion: 1.2.0\n")
	wantRun(t, 0, "update")
	wantSettledInstall(t)
}

func wantSettledInstall(t *testing.T) {
	t.Helper()
	wantRun(t, 0, "install")
	wantRun(t, 0, "install", "--frozen")
}
