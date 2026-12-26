package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func writeLocalCatalog(t *testing.T, dir, source string) {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":`+source+`}]}`)
}

func TestSelectionOfALocalMarketplaceIsFollowed(t *testing.T) {
	const git, dir = `{"source":"github","repo":"acme/other"}`, `"./demo"`
	for _, requested := range []string{"root"} {
		for _, change := range [][2]string{{git, dir}, {dir, git}} {
			name := requested + " " + map[string]string{git: "git to directory", dir: "directory to git"}[change[0]]
			t.Run(name, func(t *testing.T) {
				declaringProject(t)
				catalog := localCatalogDir(t, "from a")
				text := map[string]string{git: "from b", dir: "from a"}
				row := map[string]string{git: "acme/other", dir: "_local/demo"}
				shown := map[string]string{git: "acme/other", dir: filepath.Join(catalog, "demo")}
				writeLocalCatalog(t, catalog, change[0])
				writeDeclaring(t, declareShop(catalog), demoObjectEntry)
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
