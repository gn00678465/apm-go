package main

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

const projectHead = "name: caller\nversion: 1.0.0\ntargets: [claude]\n"

func wantManifest(t *testing.T, want string) {
	t.Helper()
	if got := readTestFile(t, "apm.yml"); got != want {
		t.Errorf("apm.yml\n got %q\nwant %q", got, want)
	}
}

func wantNoRegistry(t *testing.T) {
	t.Helper()
	config := os.Getenv("APM_CONFIG_DIR")
	if left, err := os.ReadDir(config); err != nil || len(left) > 0 {
		t.Errorf("%s holds %v, %v; want nothing in it", config, left, err)
	}
}

func TestMarketplaceAddToProject_WritesTheSourceAsGiven(t *testing.T) {
	for _, c := range []struct {
		name  string
		argv  []string
		entry string
	}{
		{"shorthand", []string{"acme/cat-a"}, "  - name: shop\n    source: acme/cat-a\n"},
		{"ref in the source", []string{"acme/cat-a#v2"}, "  - name: shop\n    source: acme/cat-a\n    ref: v2\n"},
		{"--ref", []string{"acme/cat-a", "--ref", "v2"}, "  - name: shop\n    source: acme/cat-a\n    ref: v2\n"},
		{"--branch", []string{"acme/cat-a", "--branch", "dev"}, "  - name: shop\n    source: acme/cat-a\n    ref: dev\n"},
		{"--name", []string{"acme/cat-a", "--name", "Mine"}, "  - name: Mine\n    source: acme/cat-a\n"},
		{"host in the source", []string{"github.com/acme/cat-a"}, "  - name: shop\n    source: github.com/acme/cat-a\n"},
		{"URL", []string{"https://github.com/acme/cat-a.git#v2"}, "  - name: shop\n    source: https://github.com/acme/cat-a.git\n    ref: v2\n"},
		{"--host that changes nothing", []string{"acme/cat-a", "--host", "github.com"}, "  - name: shop\n    source: acme/cat-a\n"},
		{"--host that a URL ignores", []string{"https://github.com/acme/cat-a", "--host", "github.com"}, "  - name: shop\n    source: https://github.com/acme/cat-a\n"},
		{"a ref YAML 1.1 reads as a number", []string{"acme/cat-a", "--ref", "017"}, "  - name: shop\n    source: acme/cat-a\n    ref: '017'\n"},
		{"a name YAML 1.1 reads as a boolean", []string{"acme/cat-a", "--name", "yes"}, "  - name: 'yes'\n    source: acme/cat-a\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			declaringProject(t)
			writeTestFile(t, "apm.yml", projectHead)
			out := wantRun(t, 0, append([]string{"marketplace", "add", "--scope", "project"}, c.argv...)...)
			wantManifest(t, projectHead+"marketplaces:\n"+c.entry)
			if !strings.Contains(out, "added to apm.yml (1 plugins)") {
				t.Errorf("output:\n%s", out)
			}
			wantNoRegistry(t)
		})
	}
}

func TestMarketplaceAddToProject_RefNullIsWritten(t *testing.T) {
	for _, old := range []string{"null", "~", ""} {
		for _, argv := range [][]string{{"acme/cat-a", "--ref", "null"}, {"acme/cat-a", "--branch", "null"}, {"acme/cat-a#null"}} {
			t.Run(old+" "+strings.Join(argv, " "), func(t *testing.T) {
				declaringProject(t)
				writeTestFile(t, "apm.yml", projectHead+"marketplaces:\n  - name: shop\n    source: acme/cat-a\n    ref: "+old+"\n")
				out := wantRun(t, 0, append([]string{"marketplace", "add", "--scope", "project"}, argv...)...)
				if !strings.Contains(out, "Marketplace 'shop' updated in apm.yml") {
					t.Errorf("output:\n%s", out)
				}
				if got, want := declaredEntries(t, readTestFile(t, "apm.yml")), []declaredEntry{{"shop", "acme/cat-a", "null"}}; !slices.Equal(got, want) {
					t.Errorf("read as %v, want %v\n%s", got, want, readTestFile(t, "apm.yml"))
				}
			})
		}
	}
}

func TestMarketplaceAddToProject_InstallStillTakesTheLastOfAFieldGivenTwice(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead+"marketplaces:\n  - name: other\n    name: shop\n    source: acme/none\n    source: acme/cat-a\n")
	wantRun(t, 0, "install", "demo@shop")
	wantDemoText(t, "from a")
}

func TestMarketplaceAddToProject_Host(t *testing.T) {
	branchedCatalog(t)
	writeTestFile(t, "apm.yml", projectHead)
	wantRun(t, 0, "marketplace", "add", "acme/mk", "--host", "git.example.com", "--ref", "feature/x", "--scope", "project")
	wantManifest(t, projectHead+"marketplaces:\n  - name: shop\n    source: git.example.com/acme/mk\n    ref: feature/x\n")
}

func TestMarketplaceAddToProject_SaysWhatItDid(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead)
	add := func(argv ...string) string {
		return wantRun(t, 0, append([]string{"marketplace", "add", "--scope", "project"}, argv...)...)
	}
	const start, install = " > Adding marketplace 'cat-a' to apm.yml...\n", " i Install plugins with: apm-go install <plugin>@shop\n"
	if got, want := add("acme/cat-a"), start+" + Marketplace 'shop' added to apm.yml (1 plugins)\n"+install; got != want {
		t.Errorf("first add\n got %s\nwant %s", got, want)
	}
	if got, want := add("acme/cat-a", "--ref", "v2"), start+" + Marketplace 'shop' updated in apm.yml (1 plugins)\n"+install; got != want {
		t.Errorf("add of the same name\n got %s\nwant %s", got, want)
	}
	before, err := os.Stat("apm.yml")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := add("acme/cat-a#v2"), start+" + Marketplace 'shop' is already in apm.yml (1 plugins)\n"+install; got != want {
		t.Errorf("add of the same entry\n got %s\nwant %s", got, want)
	}
	if after, err := os.Stat("apm.yml"); err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
		t.Errorf("apm.yml was written again: %v", err)
	}
	if out := add("acme/cat-a#v2", "-v"); !strings.Contains(out, "source: https://github.com/acme/cat-a\n") || !strings.Contains(out, "ref: v2\n") || !strings.Contains(out, "plugins: 1\n") {
		t.Errorf("-v prints\n%s", out)
	}
	wantNoRegistry(t)
}

func TestMarketplaceAddToProject_RefusesBeforeItConnects(t *testing.T) {
	const bad = projectHead + "marketplaces:\n  - name: a\n"
	relative := func(source string) string {
		return "Failed to add marketplace 'shop' to apm.yml: local source '" + source + "' must be an absolute path or start with '~/'"
	}
	query := func(source string) string {
		return "Failed to add marketplace 'shop' to apm.yml: " + source + " has a query string, which may hold a secret and which --scope project does not write to apm.yml. To use this source, leave out --scope project; it is then registered for you alone."
	}
	for _, c := range []struct {
		name, manifest string
		argv           []string
		code           int
		want           string
	}{
		{"relative path", projectHead, []string{"./shop"}, 1, relative("./shop")},
		{"parent path", projectHead, []string{"../shop"}, 1, relative("../shop")},
		{"dot path", projectHead, []string{".github/plugin/marketplace.json"}, 1, relative(".github/plugin/marketplace.json")},
		{"relative file URL", projectHead, []string{"file://./shop"}, 1, relative("file://./shop")},
		{"file URL without a path", projectHead, []string{"file://shop"}, 1, relative("file://shop")},
		{"query of a repository", projectHead, []string{"https://github.com/acme/cat-a?token=s3cret"}, 1, query("https://github.com/acme/cat-a")},
		{"query of a manifest", projectHead, []string{"https://example.com/marketplace.json?token=s3cret"}, 1, query("https://example.com/marketplace.json")},
		{"empty query", projectHead, []string{"https://github.com/acme/cat-a?"}, 1, query("https://github.com/acme/cat-a")},
		{"query of a shorthand", projectHead, []string{"acme/cat-a?token=s3cret"}, 1, query("https://github.com/acme/cat-a")},
		{"no apm.yml", "", []string{"acme/cat-a"}, 1, "Failed to add marketplace 'shop' to apm.yml: there is no apm.yml in this directory. Run 'apm-go init' to create one, or leave out --scope project to register the marketplace for you alone."},
		{"invalid list", bad, []string{"acme/cat-a"}, 1, "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: 'name' and 'source' are required"},
		{"list that is no list", projectHead + "marketplaces: shop\n", []string{"acme/cat-a"}, 1, "Failed to parse apm.yml: Invalid 'marketplaces' in apm.yml"},
		{"key given twice", projectHead + "marketplaces: []\nmarketplaces: []\n", []string{"acme/cat-a"}, 1, "Failed to parse apm.yml: it has the key 'marketplaces' more than once"},
		{"name given twice", projectHead + "marketplaces:\n  - name: shop\n    name: other\n    source: acme/cat-a\n", []string{"acme/cat-b"}, 1, "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: it has the key 'name' more than once"},
		{"source given twice", projectHead + "marketplaces:\n  - name: shop\n    source: acme/cat-a\n    source: ~/missing\n", []string{"acme/cat-b"}, 1, "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: it has the key 'source' more than once"},
		{"ref given twice", projectHead + "marketplaces: [{name: a, source: acme/a}, {name: shop, source: acme/cat-a, ref: v1, ref: v2}]\n", []string{"acme/cat-b"}, 1, "Failed to parse apm.yml: Invalid marketplaces[1] in apm.yml: it has the key 'ref' more than once"},
		{"field given twice, the last one empty", projectHead + "marketplaces:\n  - name: other\n    source: acme/cat-a\n    source:\n", []string{"acme/cat-b"}, 1, "Failed to parse apm.yml: Invalid marketplaces[0] in apm.yml: it has the key 'source' more than once"},
		{"not YAML", "a: [\n", []string{"acme/cat-a"}, 1, "Failed to parse apm.yml: "},
		{"not a mapping", "- a\n", []string{"acme/cat-a"}, 1, "Failed to parse apm.yml: "},
		{"invalid ref", projectHead, []string{"acme/cat-a", "--ref", "a..b"}, 1, "Failed to add marketplace 'shop' to apm.yml: source 'acme/cat-a' is not valid: Catalog ref 'a..b' is not a valid branch, tag or commit."},
		{"password", projectHead, []string{"https://u:s3cret@github.com/acme/cat-a"}, 1, "must not contain embedded credentials"},
		{"page", projectHead, []string{"https://github.com/acme/mk/tree/dev"}, 1, "so nothing was added; add the repository with 'apm-go marketplace add https://github.com/acme/mk --ref dev --name shop --scope project'"},
		{"usage error of a page", projectHead, []string{"https://github.com/acme/mk/tree/dev", "--host", "bad host"}, 2, `invalid host "bad host"`},
		{"usage error of a relative path without apm.yml", "", []string{"./shop", "--host", "bad host"}, 2, `invalid host "bad host"`},
		{"two refs without apm.yml", "", []string{"acme/cat-a#v1", "--ref", "v2"}, 2, "cannot be combined with --ref/--branch"},
	} {
		t.Run(c.name, func(t *testing.T) {
			server, _ := declaringProject(t)
			if c.manifest != "" {
				writeTestFile(t, "apm.yml", c.manifest)
			}
			out := wantRun(t, c.code, append([]string{"marketplace", "add", "--scope", "project", "--name", "shop"}, c.argv...)...)
			if !strings.Contains(out, c.want) || strings.Contains(out, "s3cret") || strings.Contains(out, "Adding marketplace") {
				t.Errorf("output:\n%s\nwant %s", out, c.want)
			}
			if asked := server.take(); len(asked) > 0 {
				t.Errorf("connected: %v", asked)
			}
			if c.manifest != "" {
				wantManifest(t, c.manifest)
			} else if _, err := os.Lstat("apm.yml"); !os.IsNotExist(err) {
				t.Errorf("apm.yml was made: %v", err)
			}
			wantNoRegistry(t)
		})
	}
}

func TestMarketplaceAddToProject_WindowsRelativePaths(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("a backslash is a separator on Windows alone")
	}
	declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead)
	for _, source := range []string{`.\shop`, `..\shop`} {
		if out := wantRun(t, 1, "marketplace", "add", source, "--scope", "project"); !strings.Contains(out, "must be an absolute path or start with '~/'") {
			t.Errorf("%s:\n%s", source, out)
		}
	}
	wantManifest(t, projectHead)
}

func TestMarketplaceAdd_ScopeIsUserOrProject(t *testing.T) {
	server, _ := declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead)
	for _, scope := range []string{"", "Project", "global", "project "} {
		out := wantRun(t, 2, "marketplace", "add", "acme/cat-a", "--scope", scope)
		if !strings.Contains(out, "--scope takes user or project") {
			t.Errorf("--scope %q:\n%s", scope, out)
		}
	}
	if asked := server.take(); len(asked) > 0 {
		t.Errorf("connected: %v", asked)
	}
	wantManifest(t, projectHead)
	wantNoRegistry(t)
}

func TestMarketplaceAdd_UserScopeIsTheDefault(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead)
	var outputs, registries []string
	for _, argv := range [][]string{nil, {"--scope", "user"}} {
		outputs = append(outputs, wantRun(t, 0, append([]string{"marketplace", "add", "acme/cat-a", "--ref", "v2", "-v"}, argv...)...))
		registries = append(registries, registeredCatalogs(t))
		if err := os.Remove(filepath.Join(os.Getenv("APM_CONFIG_DIR"), "marketplaces.json")); err != nil {
			t.Fatal(err)
		}
	}
	if outputs[0] != outputs[1] || registries[0] != registries[1] || !strings.Contains(outputs[0], " > Registering marketplace 'cat-a'...\n + Marketplace 'shop' registered (1 plugins)\n") {
		t.Errorf("outputs %q\nregistries %q", outputs, registries)
	}
	wantManifest(t, projectHead)
}

func TestMarketplaceAddToProject_FailedFetchChangesNothing(t *testing.T) {
	declaringProject(t)
	const manifest = projectHead + "marketplaces:\n  - name: shop\n    source: acme/cat-b\n"
	writeTestFile(t, "apm.yml", manifest)
	out := wantRun(t, 1, "marketplace", "add", "acme/none", "--name", "shop", "--scope", "project")
	if !strings.Contains(out, "Failed to add marketplace 'shop' to apm.yml: ") || !strings.Contains(out, "Check the source, then run 'apm-go marketplace add --scope project' again.") {
		t.Errorf("output:\n%s", out)
	}
	wantManifest(t, manifest)

	gone := filepath.ToSlash(filepath.Join(t.TempDir(), "gone"))
	if out := wantRun(t, 1, "marketplace", "add", gone, "--name", "shop", "--scope", "project"); !strings.Contains(out, "local marketplace path does not exist. Check the source, then run 'apm-go marketplace add --scope project' again.") {
		t.Errorf("output:\n%s", out)
	}
	wantManifest(t, manifest)
	wantNoRegistry(t)
}

func TestMarketplaceAddToProject_NameNoEntryMayHave(t *testing.T) {
	declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead)
	dir := filepath.Join(t.TempDir(), "my shop")
	writeTestFile(t, filepath.Join(dir, "marketplace.json"), strings.Replace(demoFromLocal, `"name":"shop"`, `"name":"my shop"`, 1))
	if out := wantRun(t, 1, "marketplace", "add", filepath.ToSlash(dir), "--scope", "project"); !strings.Contains(out, "name 'my shop' must only contain letters, digits, '.', '_' and '-'. Give it another name with --name.") {
		t.Errorf("output:\n%s", out)
	}
	wantManifest(t, projectHead)
}

func TestMarketplaceAddToProject_KeepsAnEditMadeWhileItFetches(t *testing.T) {
	server, _ := declaringProject(t)
	writeTestFile(t, "apm.yml", projectHead)
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		writeTestFile(t, "apm.yml", projectHead+"# mine\n")
		return server.RoundTrip(r)
	})
	wantRun(t, 0, "marketplace", "add", "acme/cat-a", "--scope", "project")
	wantManifest(t, projectHead+"# mine\nmarketplaces:\n  - name: shop\n    source: acme/cat-a\n")
}

func TestMarketplaceAddToProject_ThenInstallNeedsNoRegistration(t *testing.T) {
	t.Run("git", func(t *testing.T) {
		declaringProject(t)
		writeTestFile(t, "apm.yml", projectHead)
		wantRun(t, 0, "marketplace", "add", "acme/cat-a", "--scope", "project")
		wantRun(t, 0, "install", "demo@shop")
		wantDemoText(t, "from a")
		wantRun(t, 0, "marketplace", "add", "acme/cat-b", "--scope", "project")
		wantRun(t, 0, "uninstall", "demo@shop")
		wantRun(t, 0, "install", "demo@shop")
		wantDemoText(t, "from b")
		wantNoRegistry(t)
	})
	t.Run("local", func(t *testing.T) {
		declaringProject(t)
		writeTestFile(t, "apm.yml", projectHead)
		wantRun(t, 0, "marketplace", "add", filepath.ToSlash(localCatalogDir(t, "from here")), "--scope", "project")
		wantRun(t, 0, "install", "demo@shop")
		wantDemoText(t, "from here")
		wantNoRegistry(t)
	})
	t.Run("home", func(t *testing.T) {
		declaringProject(t)
		writeTestFile(t, "apm.yml", projectHead)
		home := t.TempDir()
		setTestHome(t, home)
		if err := os.CopyFS(filepath.Join(home, "cat"), os.DirFS(localCatalogDir(t, "from home"))); err != nil {
			t.Fatal(err)
		}
		wantRun(t, 0, "marketplace", "add", "~/cat", "--scope", "project")
		wantManifest(t, projectHead+"marketplaces:\n  - name: shop\n    source: ~/cat\n")
		wantRun(t, 0, "install", "demo@shop")
		wantDemoText(t, "from home")
		wantNoRegistry(t)
	})
}

func TestMarketplaceAddToProject_KeepsLinkAndMode(t *testing.T) {
	declaringProject(t)
	target := filepath.Join(t.TempDir(), "shared.yml")
	writeTestFile(t, target, projectHead)
	if err := os.Chmod(target, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, "apm.yml"); err != nil {
		t.Skipf("no symlinks here: %v", err)
	}
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	wantRun(t, 0, "marketplace", "add", "acme/cat-a", "--scope", "project")
	link, err := os.Lstat("apm.yml")
	if err != nil || link.Mode()&os.ModeSymlink == 0 {
		t.Errorf("apm.yml is no link any more: %v, %v", link, err)
	}
	if after, err := os.Stat(target); err != nil || after.Mode() != before.Mode() {
		t.Errorf("mode = %v, %v; want %v", after.Mode(), err, before.Mode())
	}
	if got := readTestFile(t, target); !strings.Contains(got, "source: acme/cat-a") {
		t.Errorf("the target holds %q", got)
	}
}
