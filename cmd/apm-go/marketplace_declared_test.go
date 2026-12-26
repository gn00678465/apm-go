package main

import (
	"bytes"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/yamlcore"
)

type catalogServer struct {
	catalogs map[string]string
	asked    []string
}

func (s *catalogServer) RoundTrip(req *http.Request) (*http.Response, error) {
	s.asked = append(s.asked, req.URL.Path)
	status, body := http.StatusNotFound, "{}"
	for repo, catalog := range s.catalogs {
		if req.URL.Host == "api.github.com" && req.URL.Path == "/repos/"+repo+"/contents/marketplace.json" {
			status, body = http.StatusOK, catalog
		}
	}
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{}, Body: io.NopCloser(bytes.NewBufferString(body)), ContentLength: int64(len(body)), Request: req}, nil
}

func (s *catalogServer) take() []string {
	asked := s.asked
	s.asked = nil
	return asked
}

const (
	demoFromGit     = `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":{"source":"github","repo":"acme/demo"}}]}`
	otherFromGit    = `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":{"source":"github","repo":"acme/other"}}]}`
	demoFromLocal   = `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","source":"./demo"}]}`
	demoObjectEntry = "    - name: demo\n      marketplace: shop\n"
)

func demoPackage(text string) map[string]string {
	return map[string]string{
		"apm.yml":                     "name: demo\nversion: 1.0.0\n",
		".apm/agents/demo.agent.md":   "---\nname: demo\ndescription: d\n---\n" + text + "\n",
		".apm/skills/greet/SKILL.md":  "---\nname: greet\ndescription: d\n---\n" + text + "\n",
		".apm/skills/greet/extra.txt": text + "\n",
	}
}

func agentPackage(name, manifest string) map[string]string {
	return map[string]string{
		"apm.yml":                           "name: " + name + "\nversion: 1.0.0\n" + manifest,
		".apm/agents/" + name + ".agent.md": "---\nname: " + name + "\ndescription: d\n---\n" + name + "\n",
	}
}

func declaringProject(t *testing.T) (*catalogServer, string) {
	t.Helper()
	config := t.TempDir()
	t.Setenv("APM_CONFIG_DIR", config)
	setTestHome(t, t.TempDir())
	chdirTemp(t)
	useLocalGitRemotes(t)
	server := &catalogServer{catalogs: map[string]string{"acme/cat-a": demoFromGit, "acme/cat-b": otherFromGit}}
	before := http.DefaultTransport
	http.DefaultTransport = server
	t.Cleanup(func() { http.DefaultTransport = before })
	subdirGitRepo(t, "acme/demo", demoPackage("from a"))
	subdirGitRepo(t, "acme/other", demoPackage("from b"))
	return server, config
}

func localCatalogDir(t *testing.T, text string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "catalog")
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), demoFromLocal)
	for rel, content := range demoPackage(text) {
		writeTestFile(t, filepath.Join(dir, "demo", filepath.FromSlash(rel)), content)
	}
	return dir
}

func declareShop(source string) string {
	return "marketplaces:\n  - name: shop\n    source: " + filepath.ToSlash(source) + "\n"
}

func writeDeclaring(t *testing.T, marketplaces, deps string) {
	t.Helper()
	if deps == "" {
		deps = "    []\n"
	}
	writeTestFile(t, "apm.yml", "name: caller\nversion: 1.0.0\ntargets: [claude]\n"+marketplaces+"dependencies:\n  apm:\n"+deps)
}

func projectState(t *testing.T) map[string]string {
	t.Helper()
	tree, err := readTree(".", ".claude", "apm_modules", "apm.yml", "apm.lock.yaml", ".gitignore")
	if err != nil {
		t.Fatal(err)
	}
	return tree
}

func wantRun(t *testing.T, code int, argv ...string) string {
	t.Helper()
	out, errOut, got := runCompileCLI(t, argv...)
	if got != code {
		t.Fatalf("apm-go %s: exit %d, want %d\n%s%s", strings.Join(argv, " "), got, code, out, errOut)
	}
	return out + errOut
}

func wantRefusal(t *testing.T, want string, argv ...string) {
	t.Helper()
	before := projectState(t)
	if out := wantRun(t, 1, argv...); !strings.Contains(out, " x "+want) {
		t.Errorf("apm-go %s printed\n%s\nwant ` x %s`", strings.Join(argv, " "), out, want)
	}
	after := projectState(t)
	for _, tree := range []map[string]string{before, after} {
		maps.DeleteFunc(tree, func(rel, _ string) bool {
			return isModuleFile(rel) && !strings.HasPrefix(rel, "apm_modules/_local")
		})
	}
	if !maps.Equal(before, after) {
		t.Errorf("apm-go %s changed the project:\n%s", strings.Join(argv, " "), diffTrees(after, before))
	}
}

func readLock(t *testing.T) *lockfile.Lockfile {
	t.Helper()
	node, err := yamlcore.SafeLoad([]byte(readTestFile(t, "apm.lock.yaml")))
	if err != nil {
		t.Fatal(err)
	}
	lock, err := lockfile.ParseLockfile(node)
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func wantDemoText(t *testing.T, text string) {
	t.Helper()
	for _, p := range []string{".claude/agents/demo.md", ".claude/skills/greet/SKILL.md"} {
		if got := readTestFile(t, p); !strings.HasSuffix(got, "\n"+text+"\n") {
			t.Errorf("%s = %q, want the package %q", p, got, text)
		}
	}
}

func TestDeclaredMarketplaceNeedsNoRegistration(t *testing.T) {
	for _, form := range []string{"argument", "object"} {
		for _, kind := range []string{"git", "local"} {
			t.Run(form+" "+kind, func(t *testing.T) {
				server, config := declaringProject(t)
				source, sourceURL := "acme/cat-a", "https://github.com/acme/cat-a"
				if kind == "local" {
					source, sourceURL = localCatalogDir(t, "from a"), ""
				}
				install := []string{"install"}
				if form == "argument" {
					writeDeclaring(t, declareShop(source), "")
					install = append(install, "demo@shop")
				} else {
					writeDeclaring(t, declareShop(source), demoObjectEntry)
				}

				wantRun(t, 0, install...)
				wantDemoText(t, "from a")
				lock := readLock(t)
				if len(lock.Dependencies) != 1 {
					t.Fatalf("lock has %d dependencies, want 1", len(lock.Dependencies))
				}
				if row := lock.Dependencies[0]; row.DiscoveredVia != "shop" || row.MarketplacePluginName != "demo" || row.SourceURL != sourceURL {
					t.Errorf("lock records %q %q %q, want shop demo %q", row.DiscoveredVia, row.MarketplacePluginName, row.SourceURL, sourceURL)
				}

				installed := projectState(t)
				server.take()
				wantRun(t, 0, "install")
				wantRun(t, 0, "install", "--frozen")
				for _, dir := range []string{"apm_modules", ".claude"} {
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				}
				wantRun(t, 0, "install", "--frozen")
				if asked := server.take(); len(asked) != 0 {
					t.Errorf("an install the lock satisfies asked for %v", asked)
				}
				wantDemoText(t, "from a")
				wantRun(t, 0, "update", "--dry-run")
				wantRun(t, 0, "update")
				if got := projectState(t); got["apm.lock.yaml"] != installed["apm.lock.yaml"] || got["apm.yml"] != installed["apm.yml"] {
					t.Errorf("update with nothing new changed the project:\n%s", diffTrees(got, installed))
				}

				wantRun(t, 0, "uninstall", "demo@shop")
				mustNotExist(t, "apm.lock.yaml", ".claude/agents/demo.md", ".claude/skills/greet", "apm_modules/acme/demo", "apm_modules/_local/demo")
				if got := readTestFile(t, "apm.yml"); strings.Contains(got, "demo") || !strings.Contains(got, declareShop(source)) {
					t.Errorf("apm.yml after uninstall:\n%s", got)
				}
				mustNotExist(t, filepath.Join(config, "marketplaces.json"))
			})
		}
	}
}

func TestDeclaredMarketplaceWinsOverTheRegisteredOne(t *testing.T) {
	_, config := declaringProject(t)
	writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry+"    - acme/plain\n")
	subdirGitRepo(t, "acme/plain", agentPackage("plain", "dependencies:\n  apm:\n    - name: demo\n      marketplace: shop\n"))
	wantRun(t, 0, "marketplace", "add", "acme/cat-b", "--name", "Shop")
	registered := readTestFile(t, filepath.Join(config, "marketplaces.json"))

	out := wantRun(t, 0, "install")

	line := " i Using marketplace 'shop' from apm.yml (acme/cat-a); the registered 'Shop' (acme/cat-b) is not used in this project.\n"
	if strings.Count(out, line) != 1 {
		t.Errorf("install printed\n%s\nwant once\n%s", out, line)
	}
	wantDemoText(t, "from a")
	if got := readTestFile(t, filepath.Join(config, "marketplaces.json")); got != registered {
		t.Errorf("marketplaces.json changed:\n%s", got)
	}
}

func TestRegisteredMarketplaceEntryIsInstalledAndRemoved(t *testing.T) {
	for _, kind := range []string{"git", "local"} {
		t.Run(kind, func(t *testing.T) {
			declaringProject(t)
			source := "acme/cat-a"
			if kind == "local" {
				source = localCatalogDir(t, "from a")
			}
			wantRun(t, 0, "marketplace", "add", source, "--name", "shop")
			writeDeclaring(t, "", demoObjectEntry)
			wantRun(t, 0, "install")
			wantDemoText(t, "from a")
			wantRun(t, 0, "install", "--frozen")
			wantRun(t, 0, "update")
			wantRun(t, 0, "uninstall", "demo@shop")
			mustNotExist(t, "apm.lock.yaml", ".claude/agents/demo.md", ".claude/skills/greet", "apm_modules/acme/demo", "apm_modules/_local/demo")
		})
	}
}

func TestDeclaredMarketplaceSourceChange(t *testing.T) {
	refused := "Failed to resolve marketplace dependency 'demo' from marketplace 'shop': "
	for name, change := range map[string]struct {
		via, now func(*testing.T) string
		frozen   string
		text     string
	}{
		"registered to declared": {frozen: refused, text: "from b"},
		"git to local": {
			via: func(*testing.T) string { return "acme/cat-a" }, now: func(t *testing.T) string { return localCatalogDir(t, "from local") },
			frozen: refused, text: "from local",
		},
		"git to git": {
			via: func(*testing.T) string { return "acme/cat-a" }, now: func(*testing.T) string { return "acme/cat-b" },
			frozen: refused, text: "from b",
		},
	} {
		t.Run(name, func(t *testing.T) {
			declaringProject(t)
			now := "acme/cat-b"
			if change.via == nil {
				wantRun(t, 0, "marketplace", "add", "acme/cat-a", "--name", "shop")
				writeDeclaring(t, "", demoObjectEntry)
			} else {
				writeDeclaring(t, declareShop(change.via(t)), demoObjectEntry)
				now = change.now(t)
			}
			wantRun(t, 0, "install")
			wantDemoText(t, "from a")

			writeDeclaring(t, declareShop(now), demoObjectEntry)
			wantRefusal(t, change.frozen, "install", "--frozen")
			out := wantRun(t, 0, "install")
			if n := strings.Count(out, "https://github.com/acme/cat-a"); n != 1 {
				t.Errorf("install names the locked source %d times, want once:\n%s", n, out)
			}
			wantDemoText(t, change.text)
			mustRun := wantRun(t, 0, "install", "--frozen")
			if strings.Contains(mustRun, "acme/cat-a") {
				t.Errorf("a frozen install after the change printed\n%s", mustRun)
			}
		})
	}
}

func TestDependencyMayNotBringItsOwnMarketplace(t *testing.T) {
	entries := map[string]string{"git": "    - acme/mid\n", "local": "    - ./acme/mid\n"}
	manifests := map[string]string{
		"declares":       declareShop("acme/cat-a"),
		"declares empty": "marketplaces: []\n",
	}
	for kind, entry := range entries {
		for what, text := range manifests {
			t.Run(kind+" "+what, func(t *testing.T) {
				declaringProject(t)
				subdirGitRepo(t, "acme/mid", agentPackage("mid", text))
				writeDeclaring(t, "", entry)
				want := "Dependency 'mid' declares 'marketplaces', which only the root project's apm.yml may declare: "
				wantRefusal(t, want, "install")
				wantRefusal(t, want, "update")
				wantRefusal(t, want, "update", "--dry-run")
				writeDeclaring(t, "", "")
				wantRefusal(t, want, "install", strings.TrimSpace(strings.TrimPrefix(entry, "    - ")))
			})
		}
	}
}

func TestDependencyOfADependencyUsesDeclaredNamesAlone(t *testing.T) {
	server, _ := declaringProject(t)
	subdirGitRepo(t, "acme/mid", agentPackage("mid", "dependencies:\n  apm:\n    - name: demo\n      marketplace: tools\n"))
	wantRun(t, 0, "marketplace", "add", "acme/cat-a", "--name", "tools")
	server.take()
	want := "Failed to resolve marketplace dependency 'demo' from marketplace 'tools' (required by acme/mid): "

	for _, marketplaces := range []string{declareShop("acme/cat-a"), "marketplaces: []\n", "marketplaces:\n"} {
		writeDeclaring(t, marketplaces, "    - acme/mid\n")
		wantRefusal(t, want, "install")
		wantRefusal(t, want, "update")
		if asked := server.take(); len(asked) != 0 {
			t.Errorf("a refused marketplace was asked: %v", asked)
		}
	}

	writeDeclaring(t, "", "    - acme/mid\n")
	wantRun(t, 0, "install")
	wantDemoText(t, "from a")

	writeDeclaring(t, declareShop("acme/cat-a"), "    - acme/mid\n")
	wantRefusal(t, want, "install", "--frozen")

	writeDeclaring(t, strings.ReplaceAll(declareShop("acme/cat-a"), "shop", "tools"), "    - acme/mid\n")
	wantRun(t, 0, "install")
	wantRun(t, 0, "install", "--frozen")
}

func TestFrozenInstallRefusesAPackageManifestItCannotRead(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "dep/apm.yml", "name: dep\nversion: 1.0.0\n")
	writeTestFile(t, "dep/.apm/agents/a.agent.md", "---\nname: a\ndescription: d\n---\n")
	writeDeclaring(t, "", "    - ./dep\n")
	wantRun(t, 0, "install")
	wantRun(t, 0, "install", "--frozen")

	writeTestFile(t, "apm_modules/_local/dep/apm.yml", "name: [\n")
	wantRefusal(t, "frozen install: read apm.yml of _local/dep: ", "install", "--frozen")
}

func TestTagWithoutVIsAGitRef(t *testing.T) {
	declaringProject(t)
	gitCmd(t, "acme/demo", "tag", "1.2.4")
	tagged := gitCmd(t, "acme/demo", "rev-parse", "HEAD")
	writeTestFile(t, "acme/demo/.apm/agents/demo.agent.md", "---\nname: demo\ndescription: d\n---\nlater\n")
	gitCmd(t, "acme/demo", "commit", "-am", "later")
	writeDeclaring(t, declareShop("acme/cat-a"), "")

	wantRun(t, 0, "install", "demo@shop#1.2.4")

	wantDemoText(t, "from a")
	if row := readLock(t).Dependencies[0]; row.ResolvedRef != "1.2.4" || row.ResolvedCommit != tagged {
		t.Errorf("lock pins %q %s, want 1.2.4 %s", row.ResolvedRef, row.ResolvedCommit, tagged)
	}
}

func TestBadDeclarationIsRefusedBeforeAnything(t *testing.T) {
	server, config := declaringProject(t)
	writeDeclaring(t, "marketplaces:\n  - name: shop\n    source: acme/cat-a\n    url: x\n", "    - acme/demo\n")
	commands := [][]string{
		{"install"}, {"install", "acme/other"}, {"install", "demo@shop"}, {"install", "--frozen"},
		{"update"}, {"update", "--dry-run"}, {"compile"}, {"pack"}, {"validate", "apm.yml"},
	}
	for _, argv := range commands {
		wantRefusal(t, "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: unknown key(s) url; allowed keys are name, source, ref\n", argv...)
	}
	if asked := server.take(); len(asked) != 0 {
		t.Errorf("a refused apm.yml asked for %v", asked)
	}
	mustNotExist(t, filepath.Join(config, "marketplaces.json"), "build")
}

func TestRelativeFileURLIsRefusedBeforeAnything(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "catalog/marketplace.json", demoFromLocal)
	for _, source := range []string{"file://./catalog", "file://catalog"} {
		writeDeclaring(t, "marketplaces:\n  - name: shop\n    source: "+source+"\n", demoObjectEntry)
		want := "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: local source '" + source + "' must be an absolute path or start with '~/'\n"
		for _, argv := range [][]string{{"install"}, {"install", "--frozen"}, {"update"}, {"update", "--dry-run"}} {
			wantRefusal(t, want, argv...)
		}
	}
}

func TestMarketplaceCommandsReadTheRegistryAlone(t *testing.T) {
	declaringProject(t)
	writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
	for _, argv := range [][]string{
		{"marketplace", "browse", "shop"}, {"marketplace", "update", "shop"}, {"marketplace", "validate", "shop"},
		{"marketplace", "audit", "shop"}, {"marketplace", "remove", "shop", "--yes"}, {"search", "demo@shop"},
	} {
		if out := wantRun(t, 1, argv...); !strings.Contains(out, "shop") {
			t.Errorf("%v printed\n%s", argv, out)
		}
	}
	if out := wantRun(t, 0, "marketplace", "list"); strings.Contains(out, "acme/cat-a") {
		t.Errorf("marketplace list shows a declared marketplace:\n%s", out)
	}
}

func TestNamedUpdateOfAMarketplaceEntry(t *testing.T) {
	for _, name := range []string{"demo@shop", "acme/demo"} {
		t.Run(name, func(t *testing.T) {
			declaringProject(t)
			writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
			wantRun(t, 0, "install")
			writeTestFile(t, "acme/demo/.apm/agents/demo.agent.md", "---\nname: demo\ndescription: d\n---\nlater\n")
			gitCmd(t, "acme/demo", "commit", "-am", "later")
			wantRun(t, 0, "update", name)
			if got := readTestFile(t, ".claude/agents/demo.md"); !strings.HasSuffix(got, "\nlater\n") {
				t.Errorf("agent after update = %q", got)
			}
		})
	}
}

func TestCatalogThatNamesAnotherPackageIsFollowedByUpdateAlone(t *testing.T) {
	for _, argv := range [][]string{{"update"}, {"update", "demo@shop"}} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			server, _ := declaringProject(t)
			writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
			wantRun(t, 0, "install")
			server.catalogs["acme/cat-a"] = otherFromGit
			server.take()

			wantRun(t, 0, "install")
			wantDemoText(t, "from a")
			if asked := server.take(); len(asked) != 0 {
				t.Errorf("install read the marketplace: %v", asked)
			}
			wantRun(t, 0, argv...)
			wantDemoText(t, "from b")

			if len(argv) == 2 {
				wantRefusal(t, "apm.lock.yaml records 2 packages for demo@shop, so uninstall cannot tell which one to remove. Nothing was changed. Run 'apm-go install' to regenerate apm.lock.yaml, then retry.", "uninstall", "demo@shop")
				wantRefusal(t, "--frozen: apm.lock.yaml is out of sync with apm.yml.\n  - demo@shop: no apm.lock.yaml entry matches this declaration", "install", "--frozen")
				wantRun(t, 0, "install")
				wantDemoText(t, "from b")
			}
			if rows := readLock(t).Dependencies; len(rows) != 1 || rows[0].RepoURL != "acme/other" {
				t.Errorf("lock rows = %+v", rows)
			}
			wantRun(t, 0, "install", "--frozen")
			wantRun(t, 0, "uninstall", "demo@shop")
			if left := projectState(t); left[".claude/agents/demo.md"] != "" || left["apm.lock.yaml"] != "" {
				t.Errorf("after uninstall: %v", slices.Sorted(maps.Keys(left)))
			}
		})
	}
}

func TestLockWithoutSourceURLStaysUsable(t *testing.T) {
	server, _ := declaringProject(t)
	writeDeclaring(t, declareShop("acme/cat-a"), demoObjectEntry)
	wantRun(t, 0, "install")
	var kept []string
	for _, line := range strings.SplitAfter(readTestFile(t, "apm.lock.yaml"), "\n") {
		if field := strings.TrimSpace(line); !strings.HasPrefix(field, "source_url:") && !strings.HasPrefix(field, "source_digest:") {
			kept = append(kept, line)
		}
	}
	old := strings.Join(kept, "")
	server.take()
	for _, argv := range [][]string{{"install", "--frozen"}, {"install"}, {"update"}, {"uninstall", "demo@shop"}} {
		writeTestFile(t, "apm.lock.yaml", old)
		wantRun(t, 0, argv...)
	}
	mustNotExist(t, ".claude/agents/demo.md", "apm.lock.yaml")
}

func TestMarketplaceEntryOfDevDependenciesIsNotPacked(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "apm.yml", "name: caller\nversion: 1.0.0\ntargets: [claude]\n"+declareShop("acme/cat-a")+
		"dependencies:\n  apm:\n    - acme/mid\ndevDependencies:\n  apm:\n"+demoObjectEntry)
	subdirGitRepo(t, "acme/mid", agentPackage("mid", ""))
	wantRun(t, 0, "install")
	wantRun(t, 0, "pack")
	packed, err := readTree(".", "build")
	if err != nil {
		t.Fatal(err)
	}
	names := slices.Sorted(maps.Keys(packed))
	if s := strings.Join(names, "\n"); !strings.Contains(s, "mid") || strings.Contains(s, "demo") || strings.Contains(s, "greet") {
		t.Errorf("packed files:\n%s", s)
	}
}

func TestFrozenInstallRefusesALocalCatalogThatSelectsAnotherDirectory(t *testing.T) {
	declaringProject(t)
	catalog := localCatalogDir(t, "from a")
	for rel, content := range demoPackage("from b") {
		writeTestFile(t, filepath.Join(catalog, "newer", filepath.FromSlash(rel)), content)
	}
	writeDeclaring(t, declareShop(catalog), demoObjectEntry)
	wantRun(t, 0, "install")
	wantDemoText(t, "from a")

	writeTestFile(t, filepath.Join(catalog, "marketplace.json"), strings.Replace(demoFromLocal, "./demo", "./newer", 1))
	wantRefusal(t, "Failed to resolve marketplace dependency 'demo' from marketplace 'shop': declared source differs from apm.lock.yaml: the catalog now selects ", "install", "--frozen")
	wantRun(t, 0, "install")
	wantDemoText(t, "from b")
	wantRun(t, 0, "install", "--frozen")
}

func TestUninstallHandsASharedFileToTheMarketplaceEntryDeclaredFirst(t *testing.T) {
	declaringProject(t)
	for _, dir := range []string{"first", "last"} {
		writeTestFile(t, dir+"/apm.yml", "name: "+dir+"\nversion: 1.0.0\n")
		writeTestFile(t, dir+"/.apm/agents/demo.agent.md", "---\nname: demo\ndescription: d\n---\n"+dir+"\n")
	}
	writeDeclaring(t, declareShop("acme/cat-a"), "    - ./first\n"+demoObjectEntry+"    - ./last\n")
	wantRun(t, 0, "install")
	if got := readTestFile(t, ".claude/agents/demo.md"); !strings.HasSuffix(got, "\nfirst\n") {
		t.Fatalf("agent after install = %q", got)
	}
	wantRun(t, 0, "uninstall", "./first")
	wantDemoText(t, "from a")
	after := projectState(t)
	wantRun(t, 0, "install")
	if again := projectState(t); !maps.Equal(after, again) {
		t.Errorf("the next install changed the project:\n%s", diffTrees(again, after))
	}
}
