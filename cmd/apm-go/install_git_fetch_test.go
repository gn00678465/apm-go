package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func gitFetchProject(t *testing.T, deps string) {
	t.Helper()
	summaryProject(t, map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ndependencies:\n  apm:\n" + deps})
}

func gitFetchRepo(t *testing.T, dir, name string, tags ...string) string {
	t.Helper()
	return summaryGitRepo(t, dir, map[string]string{
		"apm.yml":                           "name: " + name + "\nversion: 1.0.0\n",
		".apm/agents/" + name + ".agent.md": summaryAgentFile(name, name),
	}, tags...)
}

func gitFetchAdvance(t *testing.T, dir, name, body string) string {
	t.Helper()
	writeCompileFile(t, dir, ".apm/agents/"+name+".agent.md", summaryAgentFile(name, body))
	gitCmd(t, dir, "commit", "-am", body)
	return gitCmd(t, dir, "rev-parse", "HEAD")
}

func gitFetchInstall(t *testing.T, frozen bool) (string, error) {
	t.Helper()
	deps := &installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}
	var err error
	out := captureInstallStdout(t, func() {
		err = runInstall(deps, frozen, true, "claude", nil, nil)
	})
	return elapsed86.ReplaceAllString(out, "in <t>s."), err
}

func gitFetchMarker(t *testing.T, key string) string {
	t.Helper()
	marker := filepath.Join("apm_modules", filepath.FromSlash(key), ".git", "apm-go-reuse-marker")
	writeCompileFile(t, ".", filepath.ToSlash(marker), "kept\n")
	return marker
}

func gitFetchLockedCommit(t *testing.T, key string) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return subdirLockEntry(t, wd, key).ResolvedCommit
}

func TestInstall_UnpinnedGitPackageReusesCheckout(t *testing.T) {
	gitFetchProject(t, "    - o/a\n")
	first := gitFetchRepo(t, "o/a", "a")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	marker := gitFetchMarker(t, "o/a")
	gitFetchAdvance(t, "o/a", "a", "second")
	cached := "   + o/a @" + first[:8] + " (cached)\n"

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	if !strings.Contains(out, cached) || strings.Contains(out, "Resolving") {
		t.Errorf("second install output:\n%s\nwant the header %q and no Resolving line", out, cached)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("second install cloned the package again: %v", err)
	}
	if got := gitFetchLockedCommit(t, "o/a"); got != first {
		t.Errorf("resolved_commit = %s, want the locked %s", got, first)
	}

	if err := os.Rename("o", "gone"); err != nil {
		t.Fatal(err)
	}
	out, err = gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install with the remote gone: %v\n%s", err, out)
	}
	if !strings.Contains(out, cached) || strings.Contains(out, "Resolving") {
		t.Errorf("install with the remote gone, output:\n%s\nwant the header %q and no Resolving line", out, cached)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("install with the remote gone replaced the checkout: %v", err)
	}
}

func TestInstall_UnpinnedGitPackageRefetchesChangedCheckout(t *testing.T) {
	checkout := filepath.Join("apm_modules", "o", "a")
	for _, tc := range []struct {
		name   string
		change func(t *testing.T)
	}{
		{"dirty worktree", func(t *testing.T) {
			writeCompileFile(t, checkout, "stray.txt", "stray\n")
		}},
		{"head is not the locked commit", func(t *testing.T) {
			gitCmd(t, checkout, "commit", "--allow-empty", "-m", "local")
		}},
		{"no autocrlf setting", func(t *testing.T) {
			gitCmd(t, checkout, "config", "--unset", "core.autocrlf")
		}},
		{"checkout removed", func(t *testing.T) {
			if err := os.RemoveAll(checkout); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitFetchProject(t, "    - o/a\n")
			first := gitFetchRepo(t, "o/a", "a")
			if out, err := gitFetchInstall(t, false); err != nil {
				t.Fatalf("first install: %v\n%s", err, out)
			}
			marker := gitFetchMarker(t, "o/a")
			second := gitFetchAdvance(t, "o/a", "a", "second")
			tc.change(t)

			out, err := gitFetchInstall(t, false)
			if err != nil {
				t.Fatalf("second install: %v\n%s", err, out)
			}
			fetched := "   + o/a #main @" + second[:8] + "\n"
			if !strings.Contains(out, " > Resolving o/a...\n") || !strings.Contains(out, fetched) || strings.Contains(out, "(cached)") {
				t.Errorf("second install output:\n%s\nwant a Resolving line and the header %q (first commit %s)", out, fetched, first[:8])
			}
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("second install kept the checkout (marker: %v)", err)
			}
			if got := gitFetchLockedCommit(t, "o/a"); got != second {
				t.Errorf("resolved_commit = %s, want the fetched %s", got, second)
			}
		})
	}
}

func TestInstall_SemverAnnotatedTagLocksCommit(t *testing.T) {
	gitFetchProject(t, "    - o/t#^1.0.0\n    - o/l#^2.0.0\n")
	annotated := gitFetchRepo(t, "o/t", "t")
	gitCmd(t, "o/t", "tag", "-a", "v1.0.0", "-m", "release")
	tagObject := gitCmd(t, "o/t", "rev-parse", "v1.0.0")
	if tagObject == annotated {
		t.Fatal("v1.0.0 is not an annotated tag")
	}
	lightweight := gitFetchRepo(t, "o/l", "l", "v2.0.0")

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	for _, want := range []string{
		"   + o/t #v1.0.0 @" + annotated[:8] + "\n",
		"   + o/l #v2.0.0 @" + lightweight[:8] + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("install output:\n%s\nwant the header %q", out, want)
		}
	}
	for key, want := range map[string]string{"o/t": annotated, "o/l": lightweight} {
		got := gitFetchLockedCommit(t, key)
		if got != want {
			t.Errorf("%s resolved_commit = %s, want the commit %s", key, got, want)
		}
		if kind := gitCmd(t, key, "cat-file", "-t", got); kind != "commit" {
			t.Errorf("%s resolved_commit %s is a %s", key, got, kind)
		}
	}
}

func TestInstall_SemverAnnotatedTagRewritesTagObjectLock(t *testing.T) {
	gitFetchProject(t, "    - o/t#^1.0.0\n")
	commit := gitFetchRepo(t, "o/t", "t")
	gitCmd(t, "o/t", "tag", "-a", "v1.0.0", "-m", "release")
	tagObject := gitCmd(t, "o/t", "rev-parse", "v1.0.0")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	lock := readTestFile(t, "apm.lock.yaml")
	oldLock := strings.ReplaceAll(lock, "resolved_commit: "+gitFetchLockedCommit(t, "o/t"), "resolved_commit: "+tagObject)
	if !strings.Contains(oldLock, "resolved_commit: "+tagObject+"\n") {
		t.Fatalf("no resolved_commit to replace in the lock:\n%s", lock)
	}
	writeCompileFile(t, ".", "apm.lock.yaml", oldLock)

	if out, err := gitFetchInstall(t, true); err != nil {
		t.Fatalf("frozen install of the old lock: %v\n%s", err, out)
	}
	if got := readTestFile(t, "apm.lock.yaml"); got != oldLock {
		t.Errorf("frozen install wrote the lock:\n%s", got)
	}

	cached := "   + o/t #v1.0.0 @" + commit[:8] + " (cached)\n"
	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install over the old lock: %v\n%s", err, out)
	}
	if !strings.Contains(out, cached) {
		t.Errorf("install over the old lock, output:\n%s\nwant the header %q (tag object %s)", out, cached, tagObject[:8])
	}
	if got := gitFetchLockedCommit(t, "o/t"); got != commit {
		t.Errorf("resolved_commit = %s after install over the old lock, want the commit %s (tag object %s)", got, commit, tagObject)
	}
	out, err = gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install after the rewrite: %v\n%s", err, out)
	}
	if !strings.Contains(out, cached) {
		t.Errorf("install after the rewrite, output:\n%s\nwant the header %q", out, cached)
	}
}

func gitFetchMonoRepo(t *testing.T, dir string) string {
	t.Helper()
	return summaryGitRepo(t, dir, map[string]string{
		"README.md":                  "mono\n",
		"pkg/apm.yml":                "name: pkg\nversion: 1.0.0\n",
		"pkg/.apm/agents/p.agent.md": summaryAgentFile("p", "p"),
	})
}

func TestInstall_SubdirectoryPackageReusesCopy(t *testing.T) {
	gitFetchProject(t, "    - git: o/m\n      path: pkg\n")
	first := gitFetchMonoRepo(t, "o/m")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	lock := readTestFile(t, "apm.lock.yaml")
	gitFetchAdvance(t, "o/m/pkg", "p", "second")
	if err := os.Rename("o", "gone"); err != nil {
		t.Fatal(err)
	}

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("second install with the remote gone: %v\n%s", err, out)
	}
	if want := " @" + first[:8] + " (cached)\n"; !strings.Contains(out, want) || strings.Contains(out, "Resolving") {
		t.Errorf("second install output:\n%s\nwant a header ending %q and no Resolving line", out, want)
	}
	if got := readTestFile(t, "apm.lock.yaml"); got != lock {
		t.Errorf("second install changed the lock:\n%s\nwant:\n%s", got, lock)
	}
}

func TestInstall_SubdirectoryPackageRefetchesChangedCopy(t *testing.T) {
	gitFetchProject(t, "    - git: o/m\n      path: pkg\n")
	first := gitFetchMonoRepo(t, "o/m")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	second := gitFetchAdvance(t, "o/m/pkg", "p", "second")
	writeCompileFile(t, filepath.Join("apm_modules", "o", "m", "pkg"), "stray.txt", "stray\n")

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("second install: %v\n%s", err, out)
	}
	fetched := " #default @" + second[:8] + "\n"
	if !strings.Contains(out, " > Resolving m-pkg...\n") || !strings.Contains(out, fetched) || strings.Contains(out, "(cached)") {
		t.Errorf("second install output:\n%s\nwant a Resolving line and a header ending %q (first commit %s)", out, fetched, first[:8])
	}
	if _, err := os.Stat(filepath.Join("apm_modules", "o", "m", "pkg", "stray.txt")); !os.IsNotExist(err) {
		t.Errorf("second install kept the changed copy (stray.txt: %v)", err)
	}
	if got := gitFetchLockedCommit(t, "o/m/pkg"); got != second {
		t.Errorf("resolved_commit = %s, want the fetched %s", got, second)
	}
}

func TestInstall_SubdirectoryPackageAnnotatedTag(t *testing.T) {
	gitFetchProject(t, "    - git: o/m\n      path: pkg\n      ref: ^1.0.0\n")
	commit := gitFetchMonoRepo(t, "o/m")
	gitCmd(t, "o/m", "tag", "-a", "v1.0.0", "-m", "release")
	tagObject := gitCmd(t, "o/m", "rev-parse", "v1.0.0")

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if want := " #v1.0.0 @" + commit[:8] + "\n"; !strings.Contains(out, want) {
		t.Errorf("install output:\n%s\nwant a header ending %q", out, want)
	}
	if got := gitFetchLockedCommit(t, "o/m/pkg"); got != commit {
		t.Errorf("resolved_commit = %s, want the commit %s", got, commit)
	}

	lock := readTestFile(t, "apm.lock.yaml")
	oldLock := strings.ReplaceAll(lock, "resolved_commit: "+gitFetchLockedCommit(t, "o/m/pkg"), "resolved_commit: "+tagObject)
	if !strings.Contains(oldLock, "resolved_commit: "+tagObject+"\n") {
		t.Fatalf("no resolved_commit to replace in the lock:\n%s", lock)
	}
	writeCompileFile(t, ".", "apm.lock.yaml", oldLock)
	if out, err := gitFetchInstall(t, true); err != nil {
		t.Fatalf("frozen install of the old lock: %v\n%s", err, out)
	}
	deps := &installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}
	var updateErr error
	updateOut := captureInstallStdout(t, func() { updateErr = runUpdate(deps, false, false, "", false) })
	if updateErr != nil {
		t.Fatalf("update over the old lock: %v\n%s", updateErr, updateOut)
	}
	if got := gitFetchLockedCommit(t, "o/m/pkg"); got != commit {
		t.Errorf("resolved_commit = %s after update over the old lock, want the commit %s (tag object %s)", got, commit, tagObject)
	}
}

func TestUpdate_UnpinnedGitPackageTakesTheUpstreamHead(t *testing.T) {
	gitFetchProject(t, "    - o/a\n")
	gitFetchRepo(t, "o/a", "a")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	second := gitFetchAdvance(t, "o/a", "a", "second")
	deps := &installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}
	out := captureInstallStdout(t, func() {
		if err := runUpdate(deps, false, false, "", false); err != nil {
			t.Fatalf("update: %v", err)
		}
	})
	if got := gitFetchLockedCommit(t, "o/a"); got != second {
		t.Errorf("update: resolved_commit = %s, want the upstream head %s\n%s", got, second, out)
	}
	if got := gitCmd(t, filepath.Join("apm_modules", "o", "a"), "rev-parse", "HEAD"); got != second {
		t.Errorf("update: checkout HEAD = %s, want the upstream head %s", got, second)
	}
}

func gitFetchMoveHost(t *testing.T, from, to string) {
	t.Helper()
	manifest := readTestFile(t, "apm.yml")
	if !strings.Contains(manifest, from) {
		t.Fatalf("apm.yml has no %q:\n%s", from, manifest)
	}
	writeCompileFile(t, ".", "apm.yml", strings.Replace(manifest, from, to, 1))
}

func gitFetchAssertRefetched(t *testing.T, out, resolving, header, key, host, commit string) {
	t.Helper()
	if !strings.Contains(out, " > Resolving "+resolving+"...\n") || !strings.Contains(out, header) || strings.Contains(out, "(cached)") {
		t.Errorf("install after the host change, output:\n%s\nwant a Resolving line for %s and the header %q", out, resolving, header)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	entry := subdirLockEntry(t, wd, key)
	if entry.Host != host || entry.ResolvedCommit != commit {
		t.Errorf("lock records %s at host %q commit %s, want host %q commit %s", key, entry.Host, entry.ResolvedCommit, host, commit)
	}
}

func TestInstall_GitPackageRefetchedWhenHostChanges(t *testing.T) {
	for _, tc := range []struct {
		name, decl, moved string
		ref               string
	}{
		{"no ref", "o/a", "https://gitlab.com/o/a", ""},
		{"same ref", "o/a#main", "https://gitlab.com/o/a#main", " #main"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitFetchProject(t, "    - "+tc.decl+"\n")
			gitFetchRepo(t, "o/a", "a")
			if out, err := gitFetchInstall(t, false); err != nil {
				t.Fatalf("first install: %v\n%s", err, out)
			}
			marker := gitFetchMarker(t, "o/a")
			second := gitFetchAdvance(t, "o/a", "a", "second")
			gitFetchMoveHost(t, tc.decl, tc.moved)

			out, err := gitFetchInstall(t, false)
			if err != nil {
				t.Fatalf("install after the host change: %v\n%s", err, out)
			}
			header := "   + o/a"
			if tc.ref != "" {
				header += tc.ref
			} else {
				header += " #main"
			}
			gitFetchAssertRefetched(t, out, "o/a", header+" @"+second[:8]+"\n", "o/a", "gitlab.com", second)
			if _, err := os.Stat(marker); !os.IsNotExist(err) {
				t.Errorf("install after the host change kept the checkout (marker: %v)", err)
			}
		})
	}
}

func TestInstall_SemverGitPackageResolvedAgainWhenHostChanges(t *testing.T) {
	for _, tc := range []struct{ name, decl, moved, host string }{
		{"to gitlab.com", "o/t#^1.0.0", "https://gitlab.com/o/t#^1.0.0", "gitlab.com"},
		{"to github.com", "https://gitlab.com/o/t#^1.0.0", "o/t#^1.0.0", "github.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			gitFetchProject(t, "    - "+tc.decl+"\n")
			gitFetchRepo(t, "o/t", "t", "v1.0.0")
			if out, err := gitFetchInstall(t, false); err != nil {
				t.Fatalf("first install: %v\n%s", err, out)
			}
			second := gitFetchAdvance(t, "o/t", "t", "second")
			gitCmd(t, "o/t", "tag", "v1.1.0")
			gitFetchMoveHost(t, tc.decl, tc.moved)

			out, err := gitFetchInstall(t, false)
			if err != nil {
				t.Fatalf("install after the host change: %v\n%s", err, out)
			}
			gitFetchAssertRefetched(t, out, "o/t", "   + o/t #v1.1.0 @"+second[:8]+"\n", "o/t", tc.host, second)
		})
	}
}

func TestInstall_VirtualFilePackageRefetchedWhenHostChanges(t *testing.T) {
	gitFetchProject(t, "    - o/v/prompts/x.prompt.md\n")
	summaryGitRepo(t, "o/v", map[string]string{"prompts/x.prompt.md": "---\ndescription: d\n---\nfirst\n"})
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	writeCompileFile(t, "o/v", "prompts/x.prompt.md", "---\ndescription: d\n---\nsecond\n")
	gitCmd(t, "o/v", "commit", "-am", "second")
	second := gitCmd(t, "o/v", "rev-parse", "HEAD")
	gitFetchMoveHost(t, "o/v/prompts/x.prompt.md", "gitlab.com/o/v/prompts/x.prompt.md")

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install after the host change: %v\n%s", err, out)
	}
	gitFetchAssertRefetched(t, out, "v-x", " @"+second[:8]+"\n", "o/v/prompts/x.prompt.md", "gitlab.com", second)
}

func TestInstall_SubdirectoryPackageRefetchedWhenHostChanges(t *testing.T) {
	gitFetchProject(t, "    - git: o/m\n      path: pkg\n")
	gitFetchMonoRepo(t, "o/m")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("first install: %v\n%s", err, out)
	}
	second := gitFetchAdvance(t, "o/m/pkg", "p", "second")
	gitFetchMoveHost(t, "git: o/m", "git: https://gitlab.com/o/m")

	out, err := gitFetchInstall(t, false)
	if err != nil {
		t.Fatalf("install after the host change: %v\n%s", err, out)
	}
	gitFetchAssertRefetched(t, out, "m-pkg", " #default @"+second[:8]+"\n", "o/m/pkg", "gitlab.com", second)
}

func TestUpdate_GitPackageRefetchedWhenHostChanges(t *testing.T) {
	gitFetchProject(t, "    - o/a#main\n")
	gitFetchRepo(t, "o/a", "a")
	if out, err := gitFetchInstall(t, false); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	marker := gitFetchMarker(t, "o/a")
	second := gitFetchAdvance(t, "o/a", "a", "second")
	gitFetchMoveHost(t, "o/a#main", "https://gitlab.com/o/a#main")

	deps := &installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}
	var err error
	out := captureInstallStdout(t, func() { err = runUpdate(deps, false, false, "", false) })
	if err != nil {
		t.Fatalf("update after the host change: %v\n%s", err, out)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Errorf("update after the host change kept the checkout (marker: %v)\n%s", err, out)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if entry := subdirLockEntry(t, wd, "o/a"); entry.Host != "gitlab.com" || entry.ResolvedCommit != second {
		t.Errorf("lock records o/a at host %q commit %s, want host gitlab.com commit %s", entry.Host, entry.ResolvedCommit, second)
	}
}

func TestRemoteChangeLoader_Changed(t *testing.T) {
	locked := &lockfile.Lockfile{Dependencies: []lockfile.LockedDep{{RepoURL: "o/a", Host: "github.com"}}}
	locked.Reindex()
	for _, tt := range []struct {
		name string
		lock *lockfile.Lockfile
		ref  manifest.DependencyReference
		want bool
	}{
		{"no lock", nil, manifest.DependencyReference{RepoURL: "o/a", Host: "gitlab.com"}, false},
		{"not in the lock", locked, manifest.DependencyReference{RepoURL: "o/b", Host: "gitlab.com"}, false},
		{"the same remote", locked, manifest.DependencyReference{RepoURL: "o/a", Host: "github.com"}, false},
		{"another host", locked, manifest.DependencyReference{RepoURL: "o/a", Host: "gitlab.com"}, true},
		{"through a registry proxy", locked, manifest.DependencyReference{RepoURL: "o/a", Host: "art.example", ArtifactoryPrefix: "artifactory/github"}, false},
	} {
		if got := (remoteChangeLoader{lock: tt.lock}).changed(&tt.ref); got != tt.want {
			t.Errorf("%s: changed = %v, want %v", tt.name, got, tt.want)
		}
	}
}
