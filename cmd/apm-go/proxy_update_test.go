package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/lockfile"
	"github.com/apm-go/apm/internal/manifest"
)

func newProxyTestRepo(t *testing.T, dir, name, body string) string {
	t.Helper()
	commit := subdirGitRepo(t, dir, map[string]string{
		"apm.yml":                           "name: " + name + "\nversion: 1.0.0\n",
		".apm/agents/" + name + ".agent.md": summaryAgentFile(name, body),
	})
	gitCmd(t, dir, "branch", "-M", "main")
	return commit
}

func advanceProxyTestRepo(t *testing.T, dir, name, body string) string {
	t.Helper()
	writeTestFile(t, filepath.Join(dir, ".apm", "agents", name+".agent.md"), summaryAgentFile(name, body))
	gitCmd(t, dir, "add", "-A")
	gitCmd(t, dir, "commit", "-m", body)
	return gitCmd(t, dir, "rev-parse", "HEAD")
}

func proxyTestLockEntry(t *testing.T, dir, key string) (host, prefix, commit string) {
	t.Helper()
	entry := subdirLockEntry(t, dir, key)
	return entry.Host, entry.RegistryPrefix, entry.ResolvedCommit
}

func TestProxyPackage_UpdateAndDryRunReportSkipped(t *testing.T) {
	p := newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
	})
	repo := filepath.Join(p.dir, "o", "a")
	first := newProxyTestRepo(t, repo, "a", "content v1")
	p.install()
	advanceProxyTestRepo(t, repo, "a", "content v2")

	wantWarn := " ! [o/a] Skipped registry proxy package (art.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
	wantSummary := " i No updates applied (1 registry proxy package skipped)"

	for _, args := range [][]string{{"update", "--dry-run"}, {"update"}} {
		res := p.run(args...)
		if res.code != 0 {
			t.Fatalf("%v exit = %d\n%s", args, res.code, res.text())
		}
		out := res.stdout
		if !strings.Contains(out, wantWarn) {
			t.Errorf("%v missing warning %q\n%s", args, wantWarn, out)
		}
		if !strings.Contains(out, wantSummary) {
			t.Errorf("%v missing summary %q\n%s", args, wantSummary, out)
		}
		if strings.Contains(out, "Already up to date") {
			t.Errorf("%v must not print Already up to date\n%s", args, out)
		}
		if got := p.file(".claude/agents/a.md"); !strings.Contains(got, "content v1") {
			t.Errorf("%v deployed content = %q, want content v1", args, got)
		}
		host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a")
		if host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("%v lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", args, host, prefix, commit, first)
		}
	}
}

func TestProxyPackage_HostChangeKeepsSourceAndWarns(t *testing.T) {
	p := newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
	})
	repo := filepath.Join(p.dir, "o", "a")
	first := newProxyTestRepo(t, repo, "a", "content v1")
	p.install()

	p.write(map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - new.corp/artifactory/github/o/a#main\n",
	})

	installRes := p.run("install")
	if installRes.code != 0 {
		t.Fatalf("install exit = %d\n%s", installRes.code, installRes.text())
	}
	wantInstallWarn := "[o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remove apm_modules/o/a and rerun 'apm-go install' to refetch"
	if !strings.Contains(installRes.stdout, wantInstallWarn) {
		t.Errorf("install missing warning %q\n%s", wantInstallWarn, installRes.stdout)
	}
	if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
		t.Errorf("after install lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
	}

	frozenRes := p.run("install", "--frozen")
	if frozenRes.code != 0 {
		t.Fatalf("install --frozen exit = %d\n%s", frozenRes.code, frozenRes.text())
	}

	wantUpdateWarn := " ! [o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
	wantSummary := " i No updates applied (1 registry proxy package skipped)"
	for _, args := range [][]string{{"update", "--dry-run"}, {"update"}} {
		res := p.run(args...)
		if res.code != 0 {
			t.Fatalf("%v exit = %d\n%s", args, res.code, res.text())
		}
		if !strings.Contains(res.stdout, wantUpdateWarn) {
			t.Errorf("%v missing warning %q\n%s", args, wantUpdateWarn, res.stdout)
		}
		if !strings.Contains(res.stdout, wantSummary) {
			t.Errorf("%v missing summary %q\n%s", args, wantSummary, res.stdout)
		}
		if strings.Contains(res.stdout, "Already up to date") {
			t.Errorf("%v must not print Already up to date\n%s", args, res.stdout)
		}
		if strings.Contains(res.stdout, "apm.lock.yaml (would be updated)") {
			t.Errorf("%v must not report lock update when old source is kept\n%s", args, res.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after %v lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", args, host, prefix, commit, first)
		}
	}

	second := advanceProxyTestRepo(t, repo, "a", "content v2")
	if err := os.RemoveAll(filepath.Join(p.dir, "apm_modules")); err != nil {
		t.Fatal(err)
	}
	refetchRes := p.run("update")
	if refetchRes.code != 0 {
		t.Fatalf("update after deleting apm_modules exit = %d\n%s", refetchRes.code, refetchRes.text())
	}
	if strings.Contains(refetchRes.stdout, "Skipped registry proxy") || strings.Contains(refetchRes.stdout, "Kept checkout") {
		t.Errorf("update after refetch must not warn\n%s", refetchRes.stdout)
	}
	if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "new.corp" || prefix != "artifactory/github" || commit != second {
		t.Errorf("after refetch lock = (%q, %q, %q), want (new.corp, artifactory/github, %q)", host, prefix, commit, second)
	}
	if got := p.file(".claude/agents/a.md"); !strings.Contains(got, "content v2") {
		t.Errorf("after refetch deployed content = %q, want content v2", got)
	}
}

func TestProxyPackage_AddedPrefixKeepsOriginalSource(t *testing.T) {
	p := newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - o/a#main\n",
	})
	repo := filepath.Join(p.dir, "o", "a")
	first := newProxyTestRepo(t, repo, "a", "content v1")
	p.install()

	p.write(map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
	})

	installRes := p.run("install")
	if installRes.code != 0 {
		t.Fatalf("install exit = %d\n%s", installRes.code, installRes.text())
	}
	if !strings.Contains(installRes.stdout, "[o/a] Kept checkout from github.com (apm.yml now names art.corp/artifactory/github)") {
		t.Errorf("install missing kept-checkout warning\n%s", installRes.stdout)
	}
	if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "github.com" || prefix != "" || commit != first {
		t.Errorf("after install lock = (%q, %q, %q), want (github.com, \"\", %q)", host, prefix, commit, first)
	}

	updateRes := p.run("update")
	if updateRes.code != 0 {
		t.Fatalf("update exit = %d\n%s", updateRes.code, updateRes.text())
	}
	if !strings.Contains(updateRes.stdout, "[o/a] Kept checkout from github.com (apm.yml now names art.corp/artifactory/github)") {
		t.Errorf("update missing kept-checkout warning\n%s", updateRes.stdout)
	}
	if strings.Contains(updateRes.stdout, "Already up to date") {
		t.Errorf("update must not print Already up to date\n%s", updateRes.stdout)
	}
	if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "github.com" || prefix != "" || commit != first {
		t.Errorf("after update lock = (%q, %q, %q), want (github.com, \"\", %q)", host, prefix, commit, first)
	}
}

func TestProxyPackage_ScopedUpdateAndOtherChanges(t *testing.T) {
	p := newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/p#main\n    - o/a#main\n",
	})
	newProxyTestRepo(t, filepath.Join(p.dir, "o", "p"), "p", "proxy v1")
	repoA := filepath.Join(p.dir, "o", "a")
	newProxyTestRepo(t, repoA, "a", "direct v1")
	p.install()

	scopedDirect := p.run("update", "o/a")
	if scopedDirect.code != 0 {
		t.Fatalf("update o/a exit = %d\n%s", scopedDirect.code, scopedDirect.text())
	}
	if strings.Contains(scopedDirect.stdout, "Skipped registry proxy") {
		t.Errorf("update o/a must not report out-of-scope proxy package as skipped\n%s", scopedDirect.stdout)
	}
	if !strings.Contains(scopedDirect.stdout, " i Already up to date") {
		t.Errorf("update o/a should report Already up to date\n%s", scopedDirect.stdout)
	}

	scopedProxy := p.run("update", "o/p")
	if scopedProxy.code != 0 {
		t.Fatalf("update o/p exit = %d\n%s", scopedProxy.code, scopedProxy.text())
	}
	if !strings.Contains(scopedProxy.stdout, "[o/p] Skipped registry proxy package (art.corp/artifactory/github)") {
		t.Errorf("update o/p missing skipped proxy warning\n%s", scopedProxy.stdout)
	}
	if strings.Contains(scopedProxy.stdout, "Already up to date") {
		t.Errorf("update o/p must not print Already up to date\n%s", scopedProxy.stdout)
	}

	advanceProxyTestRepo(t, filepath.Join(p.dir, "o", "p"), "p", "proxy v2")
	advanceProxyTestRepo(t, repoA, "a", "direct v2")
	fullRes := p.run("update")
	if fullRes.code != 0 {
		t.Fatalf("update exit = %d\n%s", fullRes.code, fullRes.text())
	}
	if !strings.Contains(fullRes.stdout, "[o/p] Skipped registry proxy package (art.corp/artifactory/github)") {
		t.Errorf("update with another change must still warn about skipped proxy\n%s", fullRes.stdout)
	}
	if got := p.file(".claude/agents/a.md"); !strings.Contains(got, "direct v2") {
		t.Errorf("direct package content = %q, want direct v2", got)
	}
	if got := p.file(".claude/agents/p.md"); !strings.Contains(got, "proxy v1") {
		t.Errorf("proxy package content = %q, want proxy v1", got)
	}
}

func TestProxyPackage_VirtualHostChangeRefetchesNewHost(t *testing.T) {
	p := newDryRunProject(t, map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a/sub#main\n",
	})
	repo := filepath.Join(p.dir, "o", "a")
	subdirGitRepo(t, repo, map[string]string{
		"sub/apm.yml":                "name: sub\nversion: 1.0.0\n",
		"sub/.apm/agents/s.agent.md": summaryAgentFile("s", "sub v1"),
	})
	gitCmd(t, repo, "branch", "-M", "main")
	p.install()

	writeTestFile(t, filepath.Join(repo, "sub", ".apm", "agents", "s.agent.md"), summaryAgentFile("s", "sub v2"))
	gitCmd(t, repo, "add", "-A")
	gitCmd(t, repo, "commit", "-m", "sub v2")
	second := gitCmd(t, repo, "rev-parse", "HEAD")

	p.write(map[string]string{
		"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - new.corp/artifactory/github/o/a/sub#main\n",
	})

	res := p.run("install")
	if res.code != 0 {
		t.Fatalf("install exit = %d\n%s", res.code, res.text())
	}
	if strings.Contains(res.stdout, "(cached)") {
		t.Errorf("virtual proxy host change must not print (cached)\n%s", res.stdout)
	}
	if !strings.Contains(res.stdout, " > Resolving ") {
		t.Errorf("virtual proxy host change must print Resolving line\n%s", res.stdout)
	}
	if strings.Contains(res.stdout, "Kept checkout") {
		t.Errorf("virtual proxy host change must not warn Kept checkout\n%s", res.stdout)
	}
	if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a/sub"); host != "new.corp" || prefix != "artifactory/github" || commit != second {
		t.Errorf("lock = (%q, %q, %q), want (new.corp, artifactory/github, %q)", host, prefix, commit, second)
	}
	if got := p.file(".claude/agents/s.md"); !strings.Contains(got, "sub v2") {
		t.Errorf("deployed content = %q, want sub v2", got)
	}
}

func TestProxyPackage_NoLockChecksCheckoutOrigin(t *testing.T) {
	setup := func(t *testing.T, setOrigin string) (*dryRunProject, string, string) {
		t.Helper()
		p := newDryRunProject(t, map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
		})
		repo := filepath.Join(p.dir, "o", "a")
		first := newProxyTestRepo(t, repo, "a", "content v1")
		p.install()
		checkout := filepath.Join(p.dir, "apm_modules", "o", "a")
		if setOrigin == "" {
			gitCmd(t, checkout, "remote", "remove", "origin")
		} else {
			gitCmd(t, checkout, "remote", "set-url", "origin", setOrigin)
		}
		if err := os.Remove(filepath.Join(p.dir, "apm.lock.yaml")); err != nil {
			t.Fatal(err)
		}
		p.write(map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - new.corp/artifactory/github/o/a#main\n",
		})
		return p, repo, first
	}

	t.Run("install", func(t *testing.T) {
		p, _, first := setup(t, "https://art.corp/artifactory/github/o/a.git")
		res := p.run("install")
		if res.code != 0 {
			t.Fatalf("install exit = %d\n%s", res.code, res.text())
		}
		wantWarn := "[o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remove apm_modules/o/a and rerun 'apm-go install' to refetch"
		if !strings.Contains(res.stdout, wantWarn) {
			t.Errorf("install missing warning %q\n%s", wantWarn, res.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after install lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
		}
		if got := gitCmd(t, filepath.Join(p.dir, "apm_modules", "o", "a"), "config", "--local", "--get", "remote.origin.url"); got != "https://art.corp/artifactory/github/o/a.git" {
			t.Errorf("origin = %q, want original art.corp URL", got)
		}
		if got := p.file(".claude/agents/a.md"); !strings.Contains(got, "content v1") {
			t.Errorf("deployed content = %q, want content v1", got)
		}
	})

	t.Run("update --dry-run", func(t *testing.T) {
		p, _, _ := setup(t, "https://art.corp/artifactory/github/o/a.git")
		res := p.run("update", "--dry-run")
		if res.code != 0 {
			t.Fatalf("update --dry-run exit = %d\n%s", res.code, res.text())
		}
		wantWarn := " ! [o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
		if !strings.Contains(res.stdout, wantWarn) {
			t.Errorf("update --dry-run missing warning %q\n%s", wantWarn, res.stdout)
		}
		if strings.Contains(res.stdout, "Already up to date") {
			t.Errorf("update --dry-run must not print Already up to date\n%s", res.stdout)
		}
		if _, err := os.Stat(filepath.Join(p.dir, "apm.lock.yaml")); !os.IsNotExist(err) {
			t.Errorf("update --dry-run must not create apm.lock.yaml")
		}
		if got := gitCmd(t, filepath.Join(p.dir, "apm_modules", "o", "a"), "config", "--local", "--get", "remote.origin.url"); got != "https://art.corp/artifactory/github/o/a.git" {
			t.Errorf("origin = %q, want original art.corp URL", got)
		}
	})

	t.Run("update", func(t *testing.T) {
		p, _, first := setup(t, "https://art.corp/artifactory/github/o/a.git")
		res := p.run("update")
		if res.code != 0 {
			t.Fatalf("update exit = %d\n%s", res.code, res.text())
		}
		wantWarn := " ! [o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
		if !strings.Contains(res.stdout, wantWarn) {
			t.Errorf("update missing warning %q\n%s", wantWarn, res.stdout)
		}
		if strings.Contains(res.stdout, "Already up to date") {
			t.Errorf("update must not print Already up to date\n%s", res.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after update lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
		}
		if got := gitCmd(t, filepath.Join(p.dir, "apm_modules", "o", "a"), "config", "--local", "--get", "remote.origin.url"); got != "https://art.corp/artifactory/github/o/a.git" {
			t.Errorf("origin = %q, want original art.corp URL", got)
		}
		if got := p.file(".claude/agents/a.md"); !strings.Contains(got, "content v1") {
			t.Errorf("deployed content = %q, want content v1", got)
		}
	})

	t.Run("matching origin without lock reuses without kept warning", func(t *testing.T) {
		p, _, first := setup(t, "https://art.corp/artifactory/github/o/a.git")
		p.write(map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
		})
		res := p.run("install")
		if res.code != 0 {
			t.Fatalf("install exit = %d\n%s", res.code, res.text())
		}
		if strings.Contains(res.stdout, "Kept checkout") {
			t.Errorf("install must not warn Kept checkout when origin matches\n%s", res.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after install lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
		}
	})

	t.Run("partial lock missing proxy entry checks origin", func(t *testing.T) {
		p := newDryRunProject(t, map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n    - o/b#main\n",
		})
		first := newProxyTestRepo(t, filepath.Join(p.dir, "o", "a"), "a", "content v1")
		newProxyTestRepo(t, filepath.Join(p.dir, "o", "b"), "b", "other v1")
		p.install()
		gitCmd(t, filepath.Join(p.dir, "apm_modules", "o", "a"), "remote", "set-url", "origin", "https://art.corp/artifactory/github/o/a.git")

		lockBytes, err := os.ReadFile(filepath.Join(p.dir, "apm.lock.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		var keptLines []string
		skipping := false
		for _, line := range strings.Split(string(lockBytes), "\n") {
			if strings.HasPrefix(line, "  - repo_url: o/a") {
				skipping = true
				continue
			}
			if skipping && strings.HasPrefix(line, "  - ") {
				skipping = false
			}
			if !skipping {
				keptLines = append(keptLines, line)
			}
		}
		p.write(map[string]string{
			"apm.lock.yaml": strings.Join(keptLines, "\n"),
			"apm.yml":       "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - new.corp/artifactory/github/o/a#main\n    - o/b#main\n",
		})

		res := p.run("update")
		if res.code != 0 {
			t.Fatalf("update exit = %d\n%s", res.code, res.text())
		}
		if !strings.Contains(res.stdout, "[o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github)") {
			t.Errorf("update missing kept-checkout warning\n%s", res.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after update lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
		}
	})

	t.Run("missing origin without lock refetches instead of mislabeling", func(t *testing.T) {
		p, repo, _ := setup(t, "")
		second := advanceProxyTestRepo(t, repo, "a", "content v2")
		res := p.run("install")
		if res.code != 0 {
			t.Fatalf("install exit = %d\n%s", res.code, res.text())
		}
		if !strings.Contains(res.stdout, " > Resolving ") {
			t.Errorf("install should refetch unverifiable checkout\n%s", res.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "new.corp" || prefix != "artifactory/github" || commit != second {
			t.Errorf("after install lock = (%q, %q, %q), want (new.corp, artifactory/github, %q)", host, prefix, commit, second)
		}
		if got := p.file("apm_modules/o/a/.apm/agents/a.agent.md"); !strings.Contains(got, "content v2") {
			t.Errorf("refetched checkout content = %q, want content v2", got)
		}

		p2, repo2, _ := setup(t, "")
		second2 := advanceProxyTestRepo(t, repo2, "a", "content v2")
		dryRes := p2.run("update", "--dry-run")
		if dryRes.code != 0 {
			t.Fatalf("update --dry-run exit = %d\n%s", dryRes.code, dryRes.text())
		}
		if strings.Contains(dryRes.stdout, "Skipped registry proxy") || strings.Contains(dryRes.stdout, "Kept checkout") {
			t.Errorf("update --dry-run should refetch unverifiable checkout rather than keep it\n%s", dryRes.stdout)
		}
		updRes := p2.run("update")
		if updRes.code != 0 {
			t.Fatalf("update exit = %d\n%s", updRes.code, updRes.text())
		}
		if strings.Contains(updRes.stdout, "Skipped registry proxy") || strings.Contains(updRes.stdout, "Kept checkout") {
			t.Errorf("update should refetch unverifiable checkout rather than keep it\n%s", updRes.stdout)
		}
		if host, prefix, commit := proxyTestLockEntry(t, p2.dir, "o/a"); host != "new.corp" || prefix != "artifactory/github" || commit != second2 {
			t.Errorf("after update lock = (%q, %q, %q), want (new.corp, artifactory/github, %q)", host, prefix, commit, second2)
		}
		if got := p2.file("apm_modules/o/a/.apm/agents/a.agent.md"); !strings.Contains(got, "content v2") {
			t.Errorf("refetched checkout content = %q, want content v2", got)
		}
	})
}

func TestProxyPackage_CommitSHAReportsSkipped(t *testing.T) {
	t.Run("same host", func(t *testing.T) {
		p := newDryRunProject(t, map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
		})
		first := newProxyTestRepo(t, filepath.Join(p.dir, "o", "a"), "a", "content v1")
		p.install()

		p.write(map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#" + first + "\n",
		})
		p.install()

		wantWarn := " ! [o/a] Skipped registry proxy package (art.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
		wantSummary := " i No updates applied (1 registry proxy package skipped)"
		for _, args := range [][]string{{"update", "--dry-run"}, {"update"}} {
			res := p.run(args...)
			if res.code != 0 {
				t.Fatalf("%v exit = %d\n%s", args, res.code, res.text())
			}
			if !strings.Contains(res.stdout, wantWarn) {
				t.Errorf("%v missing warning %q\n%s", args, wantWarn, res.stdout)
			}
			if !strings.Contains(res.stdout, wantSummary) {
				t.Errorf("%v missing summary %q\n%s", args, wantSummary, res.stdout)
			}
			if strings.Contains(res.stdout, "Already up to date") {
				t.Errorf("%v must not print Already up to date\n%s", args, res.stdout)
			}
			if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
				t.Errorf("%v lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", args, host, prefix, commit, first)
			}
		}
	})

	t.Run("changed host", func(t *testing.T) {
		p := newDryRunProject(t, map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
		})
		first := newProxyTestRepo(t, filepath.Join(p.dir, "o", "a"), "a", "content v1")
		p.install()

		p.write(map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - new.corp/artifactory/github/o/a#" + first + "\n",
		})
		installRes := p.run("install")
		if installRes.code != 0 {
			t.Fatalf("install exit = %d\n%s", installRes.code, installRes.text())
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after install lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
		}

		wantWarn := " ! [o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
		wantSummary := " i No updates applied (1 registry proxy package skipped)"
		for _, args := range [][]string{{"update", "--dry-run"}, {"update"}} {
			res := p.run(args...)
			if res.code != 0 {
				t.Fatalf("%v exit = %d\n%s", args, res.code, res.text())
			}
			if !strings.Contains(res.stdout, wantWarn) {
				t.Errorf("%v missing warning %q\n%s", args, wantWarn, res.stdout)
			}
			if !strings.Contains(res.stdout, wantSummary) {
				t.Errorf("%v missing summary %q\n%s", args, wantSummary, res.stdout)
			}
			if strings.Contains(res.stdout, "Already up to date") {
				t.Errorf("%v must not print Already up to date\n%s", args, res.stdout)
			}
			if strings.Contains(res.stdout, "apm.lock.yaml (would be updated)") {
				t.Errorf("%v must not report lock update when old source is kept\n%s", args, res.stdout)
			}
			if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
				t.Errorf("%v lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", args, host, prefix, commit, first)
			}
		}
	})

	t.Run("changed host without lock", func(t *testing.T) {
		p := newDryRunProject(t, map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - art.corp/artifactory/github/o/a#main\n",
		})
		first := newProxyTestRepo(t, filepath.Join(p.dir, "o", "a"), "a", "content v1")
		p.install()
		gitCmd(t, filepath.Join(p.dir, "apm_modules", "o", "a"), "remote", "set-url", "origin", "https://art.corp/artifactory/github/o/a.git")
		if err := os.Remove(filepath.Join(p.dir, "apm.lock.yaml")); err != nil {
			t.Fatal(err)
		}
		p.write(map[string]string{
			"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - new.corp/artifactory/github/o/a#" + first + "\n",
		})

		wantWarn := " ! [o/a] Kept checkout from art.corp/artifactory/github (apm.yml now names new.corp/artifactory/github); remote was not checked for updates. Remove apm_modules/o/a and rerun 'apm-go update' to refetch."
		for _, args := range [][]string{{"update", "--dry-run"}, {"update"}} {
			res := p.run(args...)
			if res.code != 0 {
				t.Fatalf("%v exit = %d\n%s", args, res.code, res.text())
			}
			if !strings.Contains(res.stdout, wantWarn) {
				t.Errorf("%v missing warning %q\n%s", args, wantWarn, res.stdout)
			}
			if strings.Contains(res.stdout, "Already up to date") {
				t.Errorf("%v must not print Already up to date\n%s", args, res.stdout)
			}
		}
		if host, prefix, commit := proxyTestLockEntry(t, p.dir, "o/a"); host != "art.corp" || prefix != "artifactory/github" || commit != first {
			t.Errorf("after update lock = (%q, %q, %q), want (art.corp, artifactory/github, %q)", host, prefix, commit, first)
		}
	})
}

func TestParseOriginSource(t *testing.T) {
	tests := []struct {
		raw        string
		repo       string
		wantHost   string
		wantPort   int
		wantPrefix string
		wantOK     bool
	}{
		{"https://art.corp/artifactory/github/o/a.git", "o/a", "art.corp", 0, "artifactory/github", true},
		{"https://ART.CORP/artifactory/github/o/a.git/", "o/a", "art.corp", 0, "artifactory/github", true},
		{"https://art.corp:8443/artifactory/github/o/a.git", "o/a", "art.corp", 8443, "artifactory/github", true},
		{"http://art.corp/artifactory/github/o/a.git", "o/a", "art.corp", 0, "artifactory/github", true},
		{"https://user:pass@art.corp/artifactory/github/o/a.git", "o/a", "art.corp", 0, "artifactory/github", true},
		{"https://github.com/o/a.git", "o/a", "github.com", 0, "", true},
		{"https://art.corp/artifactory/other/o/a", "O/A", "art.corp", 0, "artifactory/other", true},
		{"ssh://git@art.corp:2222/artifactory/github/o/a.git", "o/a", "art.corp", 2222, "artifactory/github", true},
		{"git@art.corp:artifactory/github/o/a.git", "o/a", "art.corp", 0, "artifactory/github", true},
		{"https://art.corp/artifactory/github/o/other.git", "o/a", "art.corp", 0, "artifactory/github/o/other", true},
		{"file:///tmp/o/a", "o/a", "", 0, "", false},
		{"/tmp/o/a", "o/a", "", 0, "", false},
		{`C:\repos\o\a`, "o/a", "", 0, "", false},
		{"C:/repos/o/a", "o/a", "", 0, "", false},
		{"ext::sh -c echo", "o/a", "", 0, "", false},
		{"", "o/a", "", 0, "", false},
	}
	for _, tc := range tests {
		host, port, prefix, ok := parseOriginSource(tc.raw, tc.repo)
		if host != tc.wantHost || port != tc.wantPort || prefix != tc.wantPrefix || ok != tc.wantOK {
			t.Errorf("parseOriginSource(%q, %q) = (%q, %d, %q, %v), want (%q, %d, %q, %v)",
				tc.raw, tc.repo, host, port, prefix, ok, tc.wantHost, tc.wantPort, tc.wantPrefix, tc.wantOK)
		}
	}
}

func TestProxyPackage_FetchedDirsLoaderVirtualWithoutCommit(t *testing.T) {
	t.Chdir(t.TempDir())
	dir := filepath.Join("apm_modules", "owner", "repo", "sub")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hash, err := lockfile.ComputePackageHash(dir)
	if err != nil {
		t.Fatal(err)
	}

	makeLock := func(host, ref, contentHash string) *lockfile.Lockfile {
		lock := &lockfile.Lockfile{
			Dependencies: []lockfile.LockedDep{{
				RepoURL:        "owner/repo",
				Host:           host,
				RegistryPrefix: "artifactory/github",
				VirtualPath:    "sub",
				IsVirtual:      true,
				ResolvedRef:    ref,
				ContentHash:    contentHash,
			}},
		}
		lock.Reindex()
		return lock
	}

	ref := &manifest.DependencyReference{
		RepoURL:           "owner/repo",
		Host:              "art.corp",
		ArtifactoryPrefix: "artifactory/github",
		VirtualPath:       "sub",
		Reference:         "main",
	}

	for _, tc := range []struct {
		name string
		lock *lockfile.Lockfile
		pin  bool
		want bool
	}{
		{"same remote and ref with matching hash stays cached without pin", makeLock("art.corp", "main", hash), false, false},
		{"same remote and ref with matching hash refetches with pin", makeLock("art.corp", "main", hash), true, true},
		{"mismatched hash refetches", makeLock("art.corp", "main", "sha256:different"), false, true},
		{"empty hash refetches", makeLock("art.corp", "main", ""), false, true},
		{"changed host refetches", makeLock("old.corp", "main", hash), false, true},
		{"changed ref refetches", makeLock("art.corp", "dev", hash), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := &fetchedDirsLoader{lock: tc.lock, proxy: newProxyTracker()}
			if tc.pin {
				l.pin = func(string, gitops.Pin) {}
			}
			got := l.fetches(ref, "main", "owner/repo/sub", dir)
			if got != tc.want {
				t.Errorf("fetches() = %v, want %v", got, tc.want)
			}
		})
	}
}

type noPinSubdirLoader struct {
	inner *gitops.RealPackageLoader
}

func (l noPinSubdirLoader) LoadPackage(ref *manifest.DependencyReference, resolvedRef string) (*manifest.Manifest, error) {
	local := *ref
	local.Owner, local.Repo = "", ""
	return l.inner.LoadPackage(&local, resolvedRef)
}

func (l noPinSubdirLoader) SubdirCommit(dir string) string {
	return l.inner.SubdirCommit(dir)
}

func TestProxyPackage_VirtualWithoutCommitRealLoaderRefetchOutput(t *testing.T) {
	for _, tc := range []struct {
		name         string
		dep          string
		remoteFile   string
		deployedFile string
		initialBody  string
		updatedBody  string
		updateRemote bool
		noPinWrapper bool
		wantHeader   string
		wantResolve  string
	}{
		{
			name:         "subdirectory updated remote",
			dep:          "art.corp/artifactory/github/o/a/sub#main",
			remoteFile:   "sub/.apm/agents/demo.agent.md",
			deployedFile: ".claude/agents/demo.md",
			initialBody:  summaryAgentFile("demo", "first"),
			updatedBody:  summaryAgentFile("demo", "second"),
			updateRemote: true,
			wantHeader:   "   + art.corp/artifactory/github/o/a/sub#main #main @",
			wantResolve:  " > Resolving a-sub...",
		},
		{
			name:         "subdirectory unchanged remote",
			dep:          "art.corp/artifactory/github/o/a/sub#main",
			remoteFile:   "sub/.apm/agents/demo.agent.md",
			deployedFile: ".claude/agents/demo.md",
			initialBody:  summaryAgentFile("demo", "first"),
			updateRemote: false,
			wantHeader:   "   + art.corp/artifactory/github/o/a/sub#main #main @",
			wantResolve:  " > Resolving a-sub...",
		},
		{
			name:         "subdirectory updated remote without pin interface",
			dep:          "art.corp/artifactory/github/o/a/sub#main",
			remoteFile:   "sub/.apm/agents/demo.agent.md",
			deployedFile: ".claude/agents/demo.md",
			initialBody:  summaryAgentFile("demo", "first"),
			updatedBody:  summaryAgentFile("demo", "second"),
			updateRemote: true,
			noPinWrapper: true,
			wantHeader:   "   + art.corp/artifactory/github/o/a/sub#main #main @",
			wantResolve:  " > Resolving a-sub...",
		},
		{
			name:         "virtual file updated remote",
			dep:          "art.corp/artifactory/github/o/a/sub.prompt.md#main",
			remoteFile:   "sub.prompt.md",
			deployedFile: ".claude/commands/sub.md",
			initialBody:  "---\nname: sub\ndescription: d\n---\nfirst\n",
			updatedBody:  "---\nname: sub\ndescription: d\n---\nsecond\n",
			updateRemote: true,
			wantHeader:   "   + art.corp/artifactory/github/o/a/sub.prompt.md#main #main @",
			wantResolve:  " > Resolving a-sub...",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newDryRunProject(t, map[string]string{
				"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - " + tc.dep + "\n",
			})
			repo := filepath.Join(p.dir, "o", "a")
			files := map[string]string{tc.remoteFile: tc.initialBody}
			if strings.HasPrefix(tc.remoteFile, "sub/") {
				files["sub/apm.yml"] = "name: demo\nversion: 1.0.0\n"
			}
			firstSHA := subdirGitRepo(t, repo, files)
			gitCmd(t, repo, "branch", "-M", "main")
			p.install()

			lock := p.file("apm.lock.yaml")
			if !strings.Contains(lock, firstSHA) {
				t.Fatalf("first install lock missing commit %s:\n%s", firstSHA, lock)
			}
			p.write(map[string]string{"apm.lock.yaml": strings.ReplaceAll(lock, firstSHA, "")})

			wantSHA := firstSHA
			wantBody := "first"
			if tc.updateRemote {
				writeTestFile(t, filepath.Join(repo, tc.remoteFile), tc.updatedBody)
				gitCmd(t, repo, "add", "-A")
				gitCmd(t, repo, "commit", "-m", "second")
				wantSHA = gitCmd(t, repo, "rev-parse", "HEAD")
				wantBody = "second"
			}

			var out string
			if tc.noPinWrapper {
				t.Chdir(p.dir)
				deps := &installDeps{
					tags:   subdirPathTagLister{},
					loader: noPinSubdirLoader{inner: &gitops.RealPackageLoader{ModulesDir: "apm_modules"}},
				}
				out = captureInstallStdout(t, func() {
					if err := runInstall(deps, false, true, "claude", nil, nil); err != nil {
						t.Fatalf("runInstall: %v", err)
					}
				})
			} else {
				res := p.run("install")
				if res.code != 0 {
					t.Fatalf("install exit=%d:\n%s", res.code, res.text())
				}
				out = res.text()
			}

			short := wantSHA[:8]
			if !strings.Contains(out, tc.wantResolve) {
				t.Errorf("missing %q in:\n%s", tc.wantResolve, out)
			}
			wantLine := tc.wantHeader + short + "\n"
			if !strings.Contains(out, wantLine) {
				t.Errorf("missing header %q in:\n%s", wantLine, out)
			}
			if strings.Contains(out, "(cached)") {
				t.Errorf("unexpected (cached) in:\n%s", out)
			}
			if strings.Contains(out, "No changes -- install state already up to date") {
				t.Errorf("unexpected No changes in:\n%s", out)
			}
			if deployed := p.file(tc.deployedFile); !strings.Contains(deployed, wantBody) {
				t.Errorf("deployed file %s missing %q:\n%s", tc.deployedFile, wantBody, deployed)
			}
			if newLock := p.file("apm.lock.yaml"); !strings.Contains(newLock, wantSHA) {
				t.Errorf("lockfile missing new commit %s:\n%s", wantSHA, newLock)
			}
		})
	}
}
