package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/manifest"
	"github.com/apm-go/apm/internal/resolver"
)

const refChanged = " ref changed: was "

type pinnedPlugin struct {
	repo, catalog string
}

func (p pinnedPlugin) publish(t *testing.T, source string) {
	t.Helper()
	writeTestFile(t, filepath.Join(p.catalog, "marketplace.json"), `{"name":"shop","owner":{"name":"o"},"plugins":[{"name":"Demo","source":`+source+`}]}`)
}

func (p pinnedPlugin) publishRef(t *testing.T, ref string) {
	t.Helper()
	p.publish(t, `{"source":"github","repo":"acme/demo","ref":"`+ref+`"}`)
}

func publishedPlugin(t *testing.T) pinnedPlugin {
	t.Helper()
	root := remotesOn(t, "https://github.com/")
	remoteRepo(t, root+"/a", "acme/demo", "right")
	p := pinnedPlugin{filepath.Join(root, "a", "acme", "demo.git"), filepath.Join(t.TempDir(), "catalog")}
	gitCmd(t, p.repo, "tag", "v2.0.0")
	p.publishRef(t, "v1.0.0")
	wantRun(t, 0, "marketplace", "add", p.catalog, "--name", "shop")
	writeDeclaring(t, "", demoObjectEntry)
	return p
}

func recordedRefs(t *testing.T) map[string]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(os.Getenv("APM_CONFIG_DIR"), "cache", "marketplace", "version-pins.json"))
	if errors.Is(err, os.ErrNotExist) {
		return map[string]string{}
	}
	if err != nil {
		t.Fatal(err)
	}
	var refs map[string]string
	if err := json.Unmarshal(data, &refs); err != nil {
		t.Fatal(err)
	}
	return refs
}

func wantRecorded(t *testing.T, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for key, ref := range recordedRefs(t) {
		catalog, plugin, scoped := strings.Cut(key, "#")
		if scoped && !strings.HasPrefix(catalog, "local:") {
			t.Errorf("key %q does not name the catalog", key)
		}
		if scoped {
			key = plugin
		}
		got[key] = ref
	}
	if !maps.Equal(got, want) {
		t.Errorf("recorded refs %v, want %v", got, want)
	}
}

func wantNoRefWarning(t *testing.T, argv ...string) {
	t.Helper()
	if out := wantRun(t, 0, argv...); strings.Contains(out, refChanged) {
		t.Errorf("apm-go %s warns of a ref that did not change:\n%s", strings.Join(argv, " "), out)
	}
}

func wantRefWarning(t *testing.T, was, now string, argv ...string) {
	t.Helper()
	if out := wantRun(t, 0, argv...); strings.Count(out, refChanged+`"`+was+`", now "`+now+`".`) != 1 {
		t.Errorf("apm-go %s does not warn once of %s -> %s:\n%s", strings.Join(argv, " "), was, now, out)
	}
}

func TestRefOfAFailedInstallIsNotRecorded(t *testing.T) {
	p := publishedPlugin(t)
	p.publishRef(t, "gone")
	for _, argv := range [][]string{{"install", "demo@shop"}, {"install"}} {
		writeDeclaring(t, "", map[bool]string{true: demoObjectEntry}[len(argv) == 1])
		wantRun(t, 1, argv...)
		wantRecorded(t, map[string]string{})
	}

	p.publishRef(t, "v1.0.0")
	saved := beforeProjectWrite
	t.Cleanup(func() { beforeProjectWrite = saved })
	beforeProjectWrite = func(path string) error {
		if path == "apm.lock.yaml" {
			return errors.New("disk full")
		}
		return nil
	}
	wantRun(t, 1, "install")
	wantRecorded(t, map[string]string{})
	beforeProjectWrite = saved

	wantNoRefWarning(t, "install")
	wantRecorded(t, map[string]string{"demo": "v1.0.0"})
}

func TestChangedRefWarnsUntilItIsInstalled(t *testing.T) {
	p := publishedPlugin(t)
	wantNoRefWarning(t, "install")
	p.publishRef(t, "v2.0.0")

	wantRefWarning(t, "v1.0.0", "v2.0.0", "update", "--dry-run")
	if out := wantRun(t, 1, "install", "--frozen"); strings.Contains(out, refChanged) || !strings.Contains(out, "the catalog now selects acme/demo#v2.0.0") {
		t.Errorf("apm-go install --frozen does not refuse the changed ref with its own line alone:\n%s", out)
	}
	wantRecorded(t, map[string]string{"demo": "v1.0.0"})
	recordFile := filepath.Join(os.Getenv("APM_CONFIG_DIR"), "cache", "marketplace", "version-pins.json")
	oldRecord := readFileT(t, recordFile)

	wantRefWarning(t, "v1.0.0", "v2.0.0", "update")
	wantRecorded(t, map[string]string{"demo": "v2.0.0"})
	if err := os.WriteFile(recordFile, []byte(oldRecord), 0o600); err != nil {
		t.Fatal(err)
	}
	wantNoRefWarning(t, "install", "--frozen")
	wantRecorded(t, map[string]string{"demo": "v1.0.0"})
	wantRefWarning(t, "v1.0.0", "v2.0.0", "update")
	wantNoRefWarning(t, "update")
	wantDemoText(t, "right v2")
}

func TestUninstallRecordsNoRef(t *testing.T) {
	publishedPlugin(t)
	writeDeclaring(t, "", "    - acme/demo#v1.0.0\n")
	wantRun(t, 0, "install")
	wantRun(t, 0, "uninstall", "demo@shop")
	mustNotExist(t, ".claude/agents/demo.md")
	wantRecorded(t, map[string]string{})
}

func TestRefTheUserGaveIsNeitherCheckedNorRecorded(t *testing.T) {
	publishedPlugin(t)
	wantRun(t, 0, "install")
	for _, form := range []string{"argument", "object"} {
		deps, install := "", []string{"install", "demo@shop#v2.0.0"}
		if form == "object" {
			deps, install = demoObjectEntry+"      version: v2.0.0\n", []string{"install"}
		}
		writeDeclaring(t, "", deps)
		removeInstalled(t)
		if err := os.Remove("apm.lock.yaml"); err != nil {
			t.Fatal(err)
		}
		wantNoRefWarning(t, install...)
		wantDemoText(t, "right v2")
		wantRecorded(t, map[string]string{"demo": "v1.0.0"})
	}
}

func TestRangeRecordsEachVersionItSelects(t *testing.T) {
	p := publishedPlugin(t)
	writeDeclaring(t, "", demoObjectEntry+"      version: ~1.0.0\n")
	wantNoRefWarning(t, "install")
	gitCmd(t, p.repo, "tag", "v1.0.1")
	wantNoRefWarning(t, "update")
	wantDemoText(t, "right v2")
	wantRecorded(t, map[string]string{"demo/1.0.0": "v1.0.0", "demo/1.0.1": "v1.0.1"})
}

func TestRefIsRecordedForTheCatalogAndNotForItsName(t *testing.T) {
	first := publishedPlugin(t)
	second := pinnedPlugin{first.repo, filepath.Join(t.TempDir(), "catalog")}
	second.publishRef(t, "v2.0.0")
	wantNoRefWarning(t, "install")

	chdirTemp(t)
	writeDeclaring(t, "marketplaces:\n  - name: shop\n    source: "+filepath.ToSlash(second.catalog)+"\n", demoObjectEntry)
	wantNoRefWarning(t, "install")
	wantDemoText(t, "right v2")

	wantRun(t, 0, "marketplace", "remove", "shop", "--yes")
	wantRun(t, 0, "marketplace", "add", second.catalog, "--name", "shop")
	chdirTemp(t)
	writeDeclaring(t, "", "")
	wantNoRefWarning(t, "install", "demo@shop")

	first.publishRef(t, "v2.0.0")
	wantRun(t, 0, "marketplace", "add", first.catalog, "--name", "mine")
	chdirTemp(t)
	writeDeclaring(t, "", "")
	wantRefWarning(t, "v1.0.0", "v2.0.0", "install", "demo@mine")
	if got := recordedRefs(t); len(got) != 2 {
		t.Errorf("recorded refs %v, want one for each of the two catalogs", got)
	}
}

func TestPackageTheInstallRejectsRecordsNoRef(t *testing.T) {
	p := publishedPlugin(t)
	p.publish(t, `{"source":"url","url":"http://github.com/acme/demo","ref":"v1.0.0"}`)
	writeDeclaring(t, "", "")
	for rel, content := range agentPackage("other", "") {
		writeTestFile(t, filepath.Join("other", filepath.FromSlash(rel)), content)
	}
	if out := wantRun(t, 0, "install", "demo@shop", "./other"); !strings.Contains(out, "HTTP dependency") {
		t.Fatalf("demo@shop is not rejected, so this proves nothing:\n%s", out)
	}
	wantRecorded(t, map[string]string{})
}

func TestRecordOfAnEarlierReleaseIsKeptAndNotRead(t *testing.T) {
	publishedPlugin(t)
	writeTestFile(t, filepath.Join(os.Getenv("APM_CONFIG_DIR"), "cache", "marketplace", "version-pins.json"), `{"shop/demo": "gone"}`)
	wantNoRefWarning(t, "install")
	wantRecorded(t, map[string]string{"shop/demo": "gone", "demo": "v1.0.0"})
}

type interruptedLoader struct {
	*gitops.RealPackageLoader
	interrupt func()
}

func (l interruptedLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	defer l.interrupt()
	return l.RealPackageLoader.LoadPackage(ref, resolvedRef)
}

func TestInterruptedRunRecordsNoRefAndWarnsAgain(t *testing.T) {
	for _, argv := range [][]string{{"update"}, {"update", "demo@shop"}, {"install", "demo@shop"}} {
		t.Run(strings.Join(argv, " "), func(t *testing.T) {
			p := publishedPlugin(t)
			first := []string{"install"}
			if argv[0] == "install" {
				writeDeclaring(t, "", "")
				first = argv
			}
			wantNoRefWarning(t, first...)
			p.publishRef(t, "v2.0.0")
			before := projectState(t)

			interrupted := func() {
				t.Helper()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				defer gitops.UseContext(ctx)()
				loader := newGitPackageLoader
				defer func() { newGitPackageLoader = loader }()
				newGitPackageLoader = func(dir string) resolver.PackageLoader {
					return interruptedLoader{&gitops.RealPackageLoader{ModulesDir: dir}, cancel}
				}
				if out := wantRun(t, 1, argv...); strings.Count(out, refChanged) != 1 {
					t.Errorf("the interrupted run does not warn once:\n%s", out)
				}
			}
			for range 2 {
				interrupted()
				wantRecorded(t, map[string]string{"demo": "v1.0.0"})
			}
			if argv[0] == "update" && !maps.Equal(withoutGitIndex(projectState(t)), withoutGitIndex(before)) {
				t.Error("the interrupted update left the project changed")
			}
			wantRefWarning(t, "v1.0.0", "v2.0.0", argv...)
			wantRecorded(t, map[string]string{"demo": "v2.0.0"})
			wantNoRefWarning(t, argv...)
		})
	}
}
