package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type pluginRemote struct {
	t   *testing.T
	dir string
}

func newPluginRemote(t *testing.T, root string) *pluginRemote {
	t.Helper()
	r := &pluginRemote{t: t, dir: filepath.Join(root, "acme", "demo.git")}
	subdirGitRepo(t, r.dir, pluginRemoteFiles("one"))
	gitCmd(t, r.dir, "branch", "-M", "main")
	gitCmd(t, r.dir, "tag", "v1.0.0")
	return r
}

func pluginRemoteFiles(text string) map[string]string {
	files := demoPackage(text)
	for rel, content := range demoPackage(text) {
		files["plugins/x.y/"+rel] = content
	}
	return files
}

func (r *pluginRemote) move(text string) string {
	r.t.Helper()
	for rel, content := range pluginRemoteFiles(text) {
		writeTestFile(r.t, filepath.Join(r.dir, filepath.FromSlash(rel)), content)
	}
	gitCmd(r.t, r.dir, "add", "-A")
	gitCmd(r.t, r.dir, "commit", "-m", text)
	gitCmd(r.t, r.dir, "tag", "-f", "v1.0.0")
	return r.head()
}

func (r *pluginRemote) head() string {
	r.t.Helper()
	return strings.TrimSpace(gitCmd(r.t, r.dir, "rev-parse", "HEAD"))
}

func wantPlugin(t *testing.T, what, commit, text string) {
	t.Helper()
	lock := readLock(t)
	if len(lock.Dependencies) != 1 || lock.Dependencies[0].ResolvedCommit != commit {
		t.Errorf("%s: the lock has %+v, want one package at %s", what, lock.Dependencies, commit)
	}
	if got := readTestFile(t, filepath.Join(".claude", "skills", "greet", "extra.txt")); got != text+"\n" {
		t.Errorf("%s: deployed %q, want %q", what, got, text)
	}
}

func TestMarketplacePluginKeepsTheLockedCommit(t *testing.T) {
	const github, ported, ssh = "https://github.com/", "https://git.example.com:8443/", "ssh://git@git.example.com/"
	for _, tt := range []struct{ name, side, source, version string }{
		{name: "github with no ref", side: "a", source: `{"source":"github","repo":"acme/demo"}`},
		{name: "github with a branch", side: "a", source: `{"source":"github","repo":"acme/demo","ref":"main"}`},
		{name: "github with a tag", side: "a", source: `{"source":"github","repo":"acme/demo","ref":"v1.0.0"}`},
		{name: "github with a range", side: "a", source: `{"source":"github","repo":"acme/demo"}`, version: "^1.0.0"},
		{name: "directory", side: "a", source: `{"source":"git-subdir","repo":"acme/demo","subdir":"plugins/x.y","ref":"main"}`},
		{name: "port and directory", side: "b", source: `{"source":"url","url":"https://git.example.com:8443/acme/demo.git","path":"plugins/x.y","ref":"main"}`},
		{name: "ssh", side: "c", source: `{"source":"url","url":"ssh://git@git.example.com/acme/demo.git","ref":"main"}`},
		{name: "ssh and directory with no ref", side: "c", source: `{"source":"url","url":"ssh://git@git.example.com/acme/demo.git","path":"plugins/x.y"}`},
	} {
		for _, form := range []string{"argument", "entry"} {
			if form == "argument" && tt.version != "" {
				continue
			}
			t.Run(tt.name+" by "+form, func(t *testing.T) {
				root := remotesOn(t, github, ported, ssh)
				remote := newPluginRemote(t, filepath.Join(root, tt.side))
				first := remote.head()
				registerPlugin(t, tt.source)
				const head = "name: caller\nversion: 1.0.0\ntargets: [claude]\n"
				install := []string{"install"}
				if form == "argument" {
					writeTestFile(t, "apm.yml", head)
					install = append(install, "demo@shop")
				} else {
					entry := demoObjectEntry
					if tt.version != "" {
						entry += "      version: " + tt.version + "\n"
					}
					writeTestFile(t, "apm.yml", head+"dependencies:\n  apm:\n"+entry)
				}
				wantRun(t, 0, install...)
				wantPlugin(t, "first install", first, "one")
				lock, manifest := readTestFile(t, "apm.lock.yaml"), readTestFile(t, "apm.yml")

				second := remote.move("two")
				for _, step := range []struct {
					what  string
					clear bool
					argv  []string
				}{
					{what: "install again", argv: []string{"install"}},
					{what: "install in a fresh clone", clear: true, argv: []string{"install"}},
					{what: "frozen install", argv: []string{"install", "--frozen"}},
					{what: "frozen install in a fresh clone", clear: true, argv: []string{"install", "--frozen"}},
					{what: "install after a frozen one", argv: []string{"install"}},
				} {
					if step.clear {
						removeInstalled(t)
					}
					wantRun(t, 0, step.argv...)
					wantPlugin(t, step.what, first, "one")
					if got := readTestFile(t, "apm.lock.yaml"); got != lock {
						t.Fatalf("%s changed the lock:\n%s\nwant\n%s", step.what, got, lock)
					}
				}

				wantRun(t, 0, "update")
				wantPlugin(t, "update", second, "two")
				if got := readTestFile(t, "apm.yml"); got != manifest {
					t.Errorf("apm.yml changed:\n%s\nwant\n%s", got, manifest)
				}
			})
		}
	}
}

func TestMarketplacePluginWhoseLockedCommitIsGone(t *testing.T) {
	for _, form := range []string{"argument", "entry"} {
		t.Run(form, func(t *testing.T) {
			root := remotesOn(t, "ssh://git@git.example.com/")
			remote := newPluginRemote(t, filepath.Join(root, "a"))
			first := remote.head()
			registerPlugin(t, `{"source":"url","url":"ssh://git@git.example.com/acme/demo.git","ref":"main"}`)
			const head = "name: caller\nversion: 1.0.0\ntargets: [claude]\n"
			if form == "argument" {
				writeTestFile(t, "apm.yml", head)
				wantRun(t, 0, "install", "demo@shop")
			} else {
				writeTestFile(t, "apm.yml", head+"dependencies:\n  apm:\n"+demoObjectEntry)
				wantRun(t, 0, "install")
			}
			if err := os.RemoveAll(remote.dir); err != nil {
				t.Fatal(err)
			}
			subdirGitRepo(t, remote.dir, pluginRemoteFiles("two"))
			gitCmd(t, remote.dir, "branch", "-M", "main")
			gitCmd(t, remote.dir, "commit", "--amend", "-m", "another history")
			second := remote.head()
			removeInstalled(t)

			before := readTestFile(t, "apm.lock.yaml")
			out := strings.Join(strings.Fields(wantRun(t, 1, "install")), " ")
			for _, want := range []string{"has commit " + first, "run 'apm-go update acme/demo' to take a commit the remote has"} {
				if !strings.Contains(out, want) {
					t.Errorf("the error does not hold %q:\n%s", want, out)
				}
			}
			if got := readTestFile(t, "apm.lock.yaml"); got != before {
				t.Errorf("the refused install changed the lock:\n%s", got)
			}
			wantRun(t, 0, "update", "acme/demo")
			wantPlugin(t, "update acme/demo", second, "two")
		})
	}
}

func TestMarketplacePluginBesideARepublishedRegistryPackage(t *testing.T) {
	root := remotesOn(t, "https://github.com/")
	remote := newPluginRemote(t, filepath.Join(root, "a"))
	first := remote.head()
	registerPlugin(t, `{"source":"github","repo":"acme/demo","ref":"main"}`)
	wantRun(t, 0, "experimental", "enable", "registries")
	registry := newPackageRegistry(t)
	locked := registry.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "original"))
	writeTestFile(t, "apm.yml", registryManifest(registry.URL, "caller", demoObjectEntry+libDep))
	wantRun(t, 0, "install")
	second := remote.move("two")
	served := registry.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "republished"))
	removeInstalled(t)
	lock, manifest := readTestFile(t, "apm.lock.yaml"), readTestFile(t, "apm.yml")
	for _, argv := range [][]string{{"install"}, {"install", "--frozen"}, {"install", "demo@shop"}, {"update", "--dry-run"}, {"update"}} {
		out := wantRun(t, 1, argv...)
		if !strings.Contains(out, locked) || !strings.Contains(out, served) {
			t.Errorf("%v does not name both hashes:\n%s", argv, out)
		}
		if readTestFile(t, "apm.lock.yaml") != lock || readTestFile(t, "apm.yml") != manifest {
			t.Errorf("%v changed apm.lock.yaml or apm.yml", argv)
		}
		mustNotExist(t, ".claude/agents")
	}

	registry.publish(t, "acme/lib", "1.0.0", packageWithAgent("lib", "original"))
	commit := func() string { return readLock(t).FindByKey("acme/demo").ResolvedCommit }
	wantRun(t, 0, "install")
	if got := readTestFile(t, "apm.lock.yaml"); got != lock || commit() != first {
		t.Errorf("install changed the lock:\n%s\nwant\n%s", got, lock)
	}
	wantRun(t, 0, "update")
	if row := readLock(t).FindByKey("acme/lib"); commit() != second || row.ResolvedHash != locked {
		t.Errorf("update locked %s and %s, want %s and %s", commit(), row.ResolvedHash, second, locked)
	}
}
