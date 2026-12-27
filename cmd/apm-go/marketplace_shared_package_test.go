package main

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type sharedPackage struct {
	marketplaces string
	direct       string
	row          string
}

func sharedPackageProject(t *testing.T, kind string) sharedPackage {
	t.Helper()
	server, _ := declaringProject(t)
	p := sharedPackage{}
	if kind == "git" {
		catalog := `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":{"source":"github","repo":"acme/demo"}},{"name":"dup","source":{"source":"github","repo":"acme/demo"}}]}`
		server.catalogs["acme/cat-a"], server.catalogs["acme/cat-b"] = catalog, catalog
		p.marketplaces, p.direct, p.row = declareShop("acme/cat-a")+"  - name: tools\n    source: acme/cat-b\n", "acme/demo", "acme/demo"
		return p
	}
	dir := localCatalogDir(t, "from a")
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":"./demo"},{"name":"dup","source":"./demo"}]}`)
	p.marketplaces = declareShop(dir) + "  - name: tools\n    source: " + filepath.ToSlash(dir) + "\n"
	p.direct, p.row = filepath.ToSlash(filepath.Join(dir, "demo")), "_local/demo"
	return p
}

func pluginEntry(ref string) string {
	plugin, marketplace, _ := strings.Cut(ref, "@")
	return "    - name: " + plugin + "\n      marketplace: " + marketplace + "\n"
}

func wantOneRow(t *testing.T, key, found string) {
	t.Helper()
	var rows []string
	for _, row := range readLock(t).Dependencies {
		if row.UniqueKey() == key {
			rows = append(rows, row.MarketplacePluginName+"@"+row.DiscoveredVia)
		}
	}
	if !slices.Equal(rows, []string{found}) {
		t.Errorf("rows of %s = %v, want one of %s", key, rows, found)
	}
}

func (p sharedPackage) wantInstalled(t *testing.T) {
	t.Helper()
	wantDemoText(t, "from a")
	if _, err := os.Stat(filepath.Join("apm_modules", filepath.FromSlash(p.row), "apm.yml")); err != nil {
		t.Error(err)
	}
	if readLock(t).FindByKey(p.row) == nil {
		t.Errorf("the lock no longer has %s", p.row)
	}
}

func (p sharedPackage) wantGone(t *testing.T) {
	t.Helper()
	mustNotExist(t, ".claude/agents/demo.md", ".claude/skills/greet", "apm_modules/"+p.row)
	if _, err := os.Stat("apm.lock.yaml"); err == nil && readLock(t).FindByKey(p.row) != nil {
		t.Errorf("the lock still has %s", p.row)
	}
}

func wantSettled(t *testing.T) {
	t.Helper()
	wantRun(t, 0, "install")
	before := projectState(t)
	wantRun(t, 0, "install", "--frozen")
	wantRun(t, 0, "install")
	wantRun(t, 0, "update")
	wantRun(t, 0, "install", "--frozen")
	if after := projectState(t); !maps.Equal(before, after) {
		t.Errorf("installing again changed the project:\n%s", diffTrees(after, before))
	}
}

func TestTwoRootEntriesOfOnePackageAreRefused(t *testing.T) {
	for _, kind := range []string{"git", "local"} {
		for _, pair := range [][2]string{{"demo@shop", "dup@shop"}, {"dup@shop", "demo@shop"}, {"demo@shop", "demo@tools"}, {"demo@tools", "demo@shop"}} {
			t.Run(kind+" "+pair[0]+" "+pair[1], func(t *testing.T) {
				p := sharedPackageProject(t, kind)
				want := pair[0] + " and " + pair[1] + " in apm.yml are the same package, "
				writeDeclaring(t, p.marketplaces, pluginEntry(pair[0])+pluginEntry(pair[1]))
				for _, argv := range [][]string{{"install"}, {"install", "acme/other"}, {"update"}, {"update", "--dry-run"}} {
					wantRefusal(t, want, argv...)
				}
				writeTestFile(t, "apm.yml", "name: caller\nversion: 1.0.0\ntargets: [claude]\n"+p.marketplaces+
					"dependencies:\n  apm:\n"+pluginEntry(pair[0])+"devDependencies:\n  apm:\n"+pluginEntry(pair[1]))
				wantRefusal(t, want, "install")
				mustNotExist(t, "apm.lock.yaml", ".claude")

				writeDeclaring(t, p.marketplaces, pluginEntry(pair[1]))
				wantSettled(t)
				p.wantInstalled(t)
				wantOneRow(t, p.row, pair[1])
			})
		}
	}
}

func TestOneRootEntryWrittenTwiceIsInstalled(t *testing.T) {
	p := sharedPackageProject(t, "git")
	writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop")+pluginEntry("Demo@Shop"))
	wantRun(t, 0, "install")
	p.wantInstalled(t)
}

func TestEntriesThatShareAPackageAreRemovedOneByOne(t *testing.T) {
	type entry struct{ arg, text string }
	for _, kind := range []string{"git", "local"} {
		for _, other := range []string{"written source", "dependency by marketplace", "dependency by source"} {
			if kind == "local" && other == "dependency by source" {
				continue
			}
			for _, order := range []string{"marketplace entry first", "marketplace entry last"} {
				for _, removed := range []string{"marketplace entry", "other", "both"} {
					t.Run(strings.Join([]string{kind, other, order, removed}, "/"), func(t *testing.T) {
						p := sharedPackageProject(t, kind)
						plugin := entry{"demo@shop", pluginEntry("demo@shop")}
						second := entry{p.direct, "    - " + p.direct + "\n"}
						switch other {
						case "dependency by marketplace":
							subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n"+pluginEntry("dup@tools")))
							second = entry{"acme/par", "    - acme/par\n"}
						case "dependency by source":
							subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n    - acme/demo\n"))
							second = entry{"acme/par", "    - acme/par\n"}
						}
						entries := []entry{plugin, second}
						if order == "marketplace entry last" {
							slices.Reverse(entries)
						}
						writeDeclaring(t, p.marketplaces, entries[0].text+entries[1].text)
						wantSettled(t)
						p.wantInstalled(t)
						wantOneRow(t, p.row, "demo@shop")

						switch removed {
						case "both":
							wantRun(t, 0, "uninstall", entries[0].arg, entries[1].arg)
							p.wantGone(t)
							return
						case "other":
							plugin, second = second, plugin
						}
						before := projectState(t)
						wantRun(t, 0, "uninstall", "--dry-run", plugin.arg)
						if after := projectState(t); !maps.Equal(before, after) {
							t.Errorf("--dry-run changed the project:\n%s", diffTrees(after, before))
						}
						out := wantRun(t, 0, "uninstall", plugin.arg)
						if strings.Contains(out, "not found in apm_modules") {
							t.Errorf("uninstall printed\n%s", out)
						}
						p.wantInstalled(t)
						if got := readTestFile(t, "apm.yml"); strings.Contains(got, plugin.text) || !strings.Contains(got, second.text) {
							t.Errorf("apm.yml:\n%s", got)
						}
						wantRun(t, 0, "install", "--frozen")

						wantRun(t, 0, "uninstall", second.arg)
						p.wantGone(t)
					})
				}
			}
		}
	}
}

func TestInstallAfterRemovingOneOfTwoEntriesSettlesTheLock(t *testing.T) {
	for _, kind := range []string{"git", "local"} {
		t.Run(kind, func(t *testing.T) {
			p := sharedPackageProject(t, kind)
			subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n"+pluginEntry("dup@tools")))
			writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop")+"    - acme/par\n")
			wantRun(t, 0, "install")
			wantRun(t, 0, "uninstall", "demo@shop")
			wantSettled(t)
			p.wantInstalled(t)
			wantOneRow(t, p.row, "dup@tools")
			wantRun(t, 0, "uninstall", "acme/par")
			p.wantGone(t)
		})
	}
}

func TestPluginMovedToAPackageTheLockHasIsFollowed(t *testing.T) {
	names := []string{"demo", "second"}
	for _, requested := range []string{"root", "dependency"} {
		for _, kinds := range [][2]string{{"git", "git"}, {"directory", "directory"}, {"git", "directory"}, {"directory", "git"}} {
			t.Run(requested+" from "+kinds[0]+" to "+kinds[1], func(t *testing.T) {
				declaringProject(t)
				dir := localCatalogDir(t, "from a")
				subdirGitRepo(t, "acme/second", agentPackage("second", ""))
				for rel, content := range agentPackage("second", "") {
					writeTestFile(t, filepath.Join(dir, "second", filepath.FromSlash(rel)), content)
				}
				needsDemo(t, "shop")
				var sources, written, keys, shown []string
				for i, kind := range kinds {
					name := names[i]
					if kind == "git" {
						sources = append(sources, `{"source":"github","repo":"acme/`+name+`"}`)
						written, keys, shown = append(written, "acme/"+name), append(keys, "acme/"+name), append(shown, "acme/"+name)
						continue
					}
					path := filepath.Join(dir, name)
					sources = append(sources, `"./`+name+`"`)
					written, keys, shown = append(written, filepath.ToSlash(path)), append(keys, "_local/"+name), append(shown, path)
				}
				entry := map[string]string{"root": pluginEntry("demo@shop"), "dependency": "    - acme/par\n"}[requested]
				writeLocalCatalog(t, dir, sources[0])
				writeDeclaring(t, declareShop(dir), entry+"    - "+written[1]+"\n    - "+written[0]+"\n")
				wantSettledInstall(t)
				wantOneRow(t, keys[0], "demo@shop")

				for _, now := range []int{1, 0} {
					writeLocalCatalog(t, dir, sources[now])
					out := wantRun(t, 1, "install", "--frozen")
					if !strings.Contains(out, "the catalog now selects "+shown[now]+", but apm.lock.yaml pins ") ||
						!strings.Contains(strings.ReplaceAll(out, filepath.ToSlash(dir), dir), "pins "+shown[1-now]) &&
							!strings.Contains(out, "pins "+written[1-now]) {
						t.Errorf("install --frozen printed\n%s\nwant it to name %s and %s", out, shown[now], shown[1-now])
					}
					wantRun(t, 0, map[int]string{1: "install", 0: "update"}[now])
					wantRun(t, 0, "install", "--frozen")
					wantOneRow(t, keys[now], "demo@shop")
					wantOneRow(t, keys[1-now], "@")
				}
			})
		}
	}
}

func TestPluginWithNoRowOfItsOwnMayMoveToAPackageTheLockHas(t *testing.T) {
	p := sharedPackageProject(t, "local")
	dir := filepath.Dir(p.direct)
	for rel, content := range agentPackage("second", "") {
		writeTestFile(t, filepath.Join(dir, "second", filepath.FromSlash(rel)), content)
	}
	subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n"+pluginEntry("dup@shop")))
	writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop")+"    - acme/par\n    - "+dir+"/second\n")
	wantSettled(t)
	wantOneRow(t, p.row, "demo@shop")
	at := func(target string) {
		writeTestFile(t, filepath.Join(dir, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":"./demo"},{"name":"dup","source":"./`+target+`"}]}`)
	}

	at("second")
	wantRun(t, 0, "install", "--frozen")
	at("third")
	wantRefusal(t, "Failed to resolve marketplace dependency 'dup' from marketplace 'shop' (required by acme/par): declared source differs from apm.lock.yaml: the catalog now selects "+
		filepath.Join(dir, "third")+", but apm.lock.yaml pins no such package. ", "install", "--frozen")
}

func TestPackageOfTwoDependenciesStaysUntilBothAreRemoved(t *testing.T) {
	for _, kind := range []string{"git", "local"} {
		for _, order := range [][2]string{{"acme/one", "acme/two"}, {"acme/two", "acme/one"}} {
			t.Run(kind+" "+order[0], func(t *testing.T) {
				p := sharedPackageProject(t, kind)
				subdirGitRepo(t, "acme/one", agentPackage("one", "dependencies:\n  apm:\n"+pluginEntry("demo@shop")))
				subdirGitRepo(t, "acme/two", agentPackage("two", "dependencies:\n  apm:\n"+pluginEntry("dup@tools")))
				writeDeclaring(t, p.marketplaces, "    - acme/one\n    - acme/two\n")
				wantSettled(t)
				wantRun(t, 0, "uninstall", order[0])
				p.wantInstalled(t)
				wantRun(t, 0, "install", "--frozen")
				wantRun(t, 0, "uninstall", order[1])
				p.wantGone(t)
			})
		}
	}
}

func TestUninstallKeepsWhatAnUnrecordedEntryMayNeed(t *testing.T) {
	p := sharedPackageProject(t, "git")
	writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop"))
	wantRun(t, 0, "install")
	writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop")+pluginEntry("dup@shop"))

	out := wantRun(t, 0, "uninstall", "demo@shop")

	line := " ! Kept acme/demo: apm.lock.yaml has no entry of its own for dup@shop, which may be the same package. Run 'apm-go install' to settle it.\n"
	if !strings.Contains(out, line) {
		t.Errorf("uninstall printed\n%s\nwant\n%s", out, line)
	}
	p.wantInstalled(t)
	wantSettled(t)
	wantOneRow(t, p.row, "dup@shop")
}

func TestArgumentOfAnInstalledMarketplacePackageKeepsTheRow(t *testing.T) {
	p := sharedPackageProject(t, "git")
	writeDeclaring(t, p.marketplaces, pluginEntry("demo@shop"))
	wantRun(t, 0, "install")
	wantRun(t, 0, "install", "dup@shop")
	wantOneRow(t, p.row, "demo@shop")
	wantRun(t, 0, "install", "--frozen")
}

func TestPackageADependencyNeedsStaysWithItsFiles(t *testing.T) {
	declaringProject(t)
	subdirGitRepo(t, "acme/par", agentPackage("par", "dependencies:\n  apm:\n    - acme/demo\n"))
	writeDeclaring(t, "", "    - acme/demo\n    - acme/par\n")
	wantRun(t, 0, "install")
	p := sharedPackage{row: "acme/demo"}

	if out := wantRun(t, 0, "uninstall", "acme/demo"); !strings.Contains(out, " i Kept acme/demo: acme/par needs it\n") {
		t.Errorf("uninstall printed\n%s", out)
	}

	p.wantInstalled(t)
	wantSettled(t)
	wantRun(t, 0, "uninstall", "acme/par")
	p.wantGone(t)
}
