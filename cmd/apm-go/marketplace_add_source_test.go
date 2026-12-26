package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func branchedCatalog(t *testing.T) {
	t.Helper()
	root := remotesOn(t, "https://git.example.com/")
	dir := filepath.Join(root, "a", "acme", "mk")
	catalog := func(branch string) map[string]string {
		return map[string]string{"marketplace.json": `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"demo","description":"from ` + branch + `","source":"./"}]}`}
	}
	subdirGitRepo(t, dir, catalog("main"))
	gitCmd(t, dir, "branch", "-M", "main")
	gitCmd(t, dir, "checkout", "-b", "feature/x")
	for rel, content := range catalog("the branch") {
		writeTestFile(t, filepath.Join(dir, rel), content)
	}
	gitCmd(t, dir, "commit", "-am", "branch")
	gitCmd(t, dir, "checkout", "main")
}

func registeredCatalogs(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("APM_CONFIG_DIR"), "marketplaces.json"))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(data)
}

func TestMarketplaceAddTakesARefInTheSource(t *testing.T) {
	branchedCatalog(t)
	for i, source := range []string{"git.example.com/acme/mk#feature/x", "https://git.example.com/acme/mk#feature/x"} {
		name := string(rune('a' + i))
		wantRun(t, 0, "marketplace", "add", source, "--name", name)
		if out := wantRun(t, 0, "marketplace", "browse", name); !strings.Contains(out, "from the branch") {
			t.Errorf("%s lists\n%s", source, out)
		}
	}
	if out := wantRun(t, 2, "marketplace", "add", "git.example.com/acme/mk#feature/x", "--ref", "main", "--name", "c"); !strings.Contains(out, "'#feature/x' fragment cannot be combined with --ref/--branch") {
		t.Errorf("a ref in both places:\n%s", out)
	}
	if strings.Contains(registeredCatalogs(t), `"c"`) {
		t.Error("the refused marketplace is registered")
	}
}

func TestMarketplaceAddOfAPageNamesTheCommandThatWorks(t *testing.T) {
	branchedCatalog(t)
	const directory = "; when the end of that --ref is a directory of the branch, leave it out"
	for _, c := range []struct{ source, command, hint string }{
		{"https://git.example.com/acme/mk/tree/feature/x", "apm-go marketplace add https://git.example.com/acme/mk --ref feature/x --name m", directory},
		{"https://github.com/acme/mk/issues", "apm-go marketplace add https://github.com/acme/mk --name m", "\n"},
		{"https://github.com/acme/mk/blob/dev/marketplace.json", "apm-go marketplace add https://github.com/acme/mk --ref dev --name m", "\n"},
	} {
		out := wantRun(t, 1, "marketplace", "add", c.source, "--name", "m")
		if !strings.Contains(out, "nothing was registered; add the repository with '"+c.command+"'"+c.hint) {
			t.Errorf("%s:\n%s", c.source, out)
		}
		if state := registeredCatalogs(t); state != "" {
			t.Fatalf("%s registered %s", c.source, state)
		}
	}
	wantRun(t, 0, "marketplace", "add", "https://git.example.com/acme/mk", "--ref", "feature/x", "--name", "m")
	if out := wantRun(t, 0, "marketplace", "browse", "m"); !strings.Contains(out, "from the branch") {
		t.Errorf("the suggested command lists\n%s", out)
	}
}

func TestDeclaredMarketplaceOfAPageIsRefused(t *testing.T) {
	branchedCatalog(t)
	writeTestFile(t, "apm.yml", "name: p\nversion: 1.0.0\ntargets: [claude]\nmarketplaces:\n  - name: shop\n    source: https://git.example.com/acme/mk/tree/feature/x\n")
	if out := wantRun(t, 1, "install", "demo@shop"); !strings.Contains(out, "Invalid marketplaces[0] in apm.yml") || !strings.Contains(out, "use https://git.example.com/acme/mk#feature/x") {
		t.Errorf("output:\n%s", out)
	}
}
