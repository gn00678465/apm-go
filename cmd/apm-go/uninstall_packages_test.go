package main

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func TestUninstallDeclaredSpelling(t *testing.T) {
	for _, tc := range []struct{ path, plain string }{
		{"./sub/one", "o/m/sub/one"}, {`sub\one`, "o/m/sub/one"}, {"my pkg", "o/m/my pkg"}, {"技能", "o/m/技能"}, {"sub/one/.", "o/m/sub/one"},
	} {
		p := tc.path
		d := &manifest.DependencyReference{RepoURL: "o/m", VirtualPath: p, Source: "git"}
		m := &manifest.Manifest{ParsedDevDeps: []*manifest.DependencyReference{d}}
		for _, name := range []string{d.IdentityKey(), tc.plain} {
			r := resolveUninstallTargets([]string{name}, m, nil, panicResolver, false)
			if len(r.APMTargets) != 1 || r.APMTargets[0].IdentityKey != d.IdentityKey() || !r.APMTargets[0].IsDev {
				t.Errorf("%q missed %q", name, p)
			}
		}
	}
	d := &manifest.DependencyReference{RepoURL: "own/套件", Source: "registry"}
	m := &manifest.Manifest{ParsedDeps: []*manifest.DependencyReference{d}}
	if r := resolveUninstallTargets([]string{d.RepoURL}, m, nil, panicResolver, false); len(r.APMTargets) != 1 {
		t.Error("missing registry id")
	}
	m.ParsedDeps = []*manifest.DependencyReference{{RepoURL: "o/m", VirtualPath: "./pkg"}, {RepoURL: "o/m", VirtualPath: "pkg"}}
	if r := resolveUninstallTargets([]string{"o/m/pkg"}, m, nil, panicResolver, false); len(r.Ambiguous) != 1 {
		t.Error("expected ambiguous")
	}
}

func TestUninstallModuleOverlap(t *testing.T) {
	for _, tc := range []struct{ name, other, remove string }{
		{"remove repository", "git: o/m\n      path: sub/pkg", "o/m"},
		{"remove subdirectory", "git: o/m\n      path: sub/pkg", "o/m/sub/pkg"},
		{"keep transitive subdirectory", "o/parent", "o/m"},
		{"remove orphan subdirectory", "o/parent", "o/parent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitFetchProject(t, "    - o/m\n    - "+tc.other+"\n")
			summaryGitRepo(t, "o/m", map[string]string{
				"apm.yml":         "name: root\nversion: 1.0.0\n",
				"sub/pkg/apm.yml": "name: pkg\nversion: 1.0.0\n",
				"sub/other":       "other",
			})
			if tc.other == "o/parent" {
				summaryGitRepo(t, "o/parent", map[string]string{"apm.yml": "name: parent\nversion: 1.0.0\ndependencies:\n  apm:\n    - git: o/m\n      path: sub/pkg\n"})
			}
			if out, err := gitFetchInstall(t, false); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			before := treeSnapshot(t, "apm_modules/o/m")
			mustRunCLI(t, "uninstall", tc.remove)
			if tc.remove == "o/m" {
				before = map[string]string{"sub/pkg/apm.yml": before["sub/pkg/apm.yml"]}
			}
			if got := treeSnapshot(t, "apm_modules/o/m"); !maps.Equal(got, before) {
				t.Errorf("unexpected files after removing %s: %v", tc.remove, got)
			}
			lock := readTestFile(t, "apm.lock.yaml")
			if strings.Contains(lock, "virtual_path: sub/pkg") != (tc.remove == "o/m") {
				t.Fatal(lock)
			}
			if out, err := gitFetchInstall(t, true); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		})
	}
}

func TestUninstallMissingLockWarning(t *testing.T) {
	gitFetchProject(t, "    - o/m\n")
	gitFetchRepo(t, "o/m", "agent")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	if err := os.Remove("apm.lock.yaml"); err != nil {
		t.Fatal(err)
	}
	writeCompileFile(t, ".", ".claude/agents/other.md", "other")
	writeCompileFile(t, ".", "apm_modules/o/m/.apm/agents/absent.agent.md", summaryAgentFile("absent", "absent"))
	before := treeSnapshot(t, ".claude")
	for _, args := range [][]string{{"uninstall", "o/m", "--dry-run"}, {"uninstall", "o/m"}} {
		warn, stderr, code := runCompileCLI(t, args...)
		warn += stderr
		if code != 0 || !strings.Contains(warn, "apm.lock.yaml") || !strings.Contains(warn, ".claude/agents/agent.md") || strings.Contains(warn, "other.md") || strings.Contains(warn, "absent.md") || !strings.Contains(warn, "manually") {
			t.Errorf("code %d %q", code, warn)
		}
		if !maps.Equal(before, treeSnapshot(t, ".claude")) {
			t.Error("deployment changed")
		}
		if !pathExists("apm_modules/o/m/apm.yml") {
			t.Fatal("missing package copy")
		}
	}
}

func TestUpdateDeclaredSubdirectory(t *testing.T) {
	useLocalGitRemotes(t)
	for _, p := range []string{"./sub/pkg", "sub\\pkg", "."} {
		t.Run(p, func(t *testing.T) {
			gitFetchProject(t, "    - git: o/m\n      path: '"+p+"'\n")
			writeCompileFile(t, ".", "apm.yml", readTestFile(t, "apm.yml")+"targets: [claude]\n")
			files := map[string]string{"apm.yml": "name: root\nversion: 1.0.0\n"}
			if p != "." {
				files[p+"/apm.yml"] = "name: pkg\nversion: 1.0.0\n"
			}
			first := summaryGitRepo(t, "o/m", files)
			if out, err := gitFetchInstall(t, false); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if got := gitFetchLockedCommit(t, "o/m/"+p); got != first {
				t.Errorf("commit %q want %q", got, first)
			}
			if out, err := gitFetchInstall(t, false); err != nil || !strings.Contains(out, "(cached)") {
				t.Errorf("%v %s", err, out)
			}
			name := "o/m/sub/pkg"
			if p == "." {
				name = ""
				gitFetchMarker(t, "o/m")
			}
			out := captureUninstallStdout(t, func() {
				if err := runUpdate(&installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}, false, false, name, true); err != nil {
					t.Error(err)
				}
			})
			if !strings.Contains(out, upToDate) {
				t.Error(out)
			}
		})
	}
}

func TestUninstallMissingLockUnknown(t *testing.T) {
	gitFetchProject(t, "    - o/m\n")
	out := mustRunCLI(t, "uninstall", "o/m")
	if !strings.Contains(out, "Cannot determine") || !strings.Contains(out, "manually") {
		t.Fatal(out)
	}
}

func TestUninstallPruneModuleLinks(t *testing.T) {
	links := map[string]func(string, string) error{"symlink": os.Symlink}
	if runtime.GOOS == "windows" {
		links["junction"] = makeJunction
	}
	for kind, link := range links {
		for _, rel := range []string{"discard", "sub/pkg", "sub"} {
			t.Run(kind+"/"+rel, func(t *testing.T) {
				root := t.TempDir()
				t.Chdir(root)
				outside := t.TempDir()
				writeCompileFile(t, outside, "sentinel", "safe")
				name := filepath.Join(root, "apm_modules/o/m", rel)
				if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
					t.Fatal(err)
				}
				if err := link(outside, name); err != nil {
					t.Skip(err)
				}
				err := pruneModule("o/m", []string{moduleDirOf("o/m/sub/pkg")})
				if (err != nil) != (rel == "sub") {
					t.Fatalf("prune %s: %v", rel, err)
				}
				if _, err := os.Lstat(name); (rel == "discard" && !os.IsNotExist(err)) || (rel != "discard" && err != nil) {
					t.Fatalf("unexpected link state %s: %v", rel, err)
				}
				if readTestFile(t, filepath.Join(outside, "sentinel")) != "safe" {
					t.Fatal("changed external file")
				}
			})
		}
	}
}
