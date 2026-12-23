package main

import (
	"maps"
	"os"
	"path/filepath"
	"testing"
)

func (p *dryRunProject) hideRemote(rel string) (restore func()) {
	p.t.Helper()
	dir := filepath.Join(p.dir, filepath.FromSlash(rel))
	if err := os.Rename(dir, dir+"-gone"); err != nil {
		p.t.Fatal(err)
	}
	return func() {
		if err := os.Rename(dir+"-gone", dir); err != nil {
			p.t.Fatal(err)
		}
	}
}

func (p *dryRunProject) sameContents(what string, before map[string]string) {
	p.t.Helper()
	if after := contentsOf(p.state()); !maps.Equal(before, after) {
		p.t.Errorf("%s changed the project:\n  before %v\n  after  %v", what, before, after)
	}
}

func (p *dryRunProject) update(args ...string) {
	p.t.Helper()
	if res := p.run(append([]string{"update"}, args...)...); res.code != 0 {
		p.t.Fatalf("update %v exit = %d\n%s", args, res.code, res.text())
	}
}

func (p *dryRunProject) locked(key string) string {
	p.t.Helper()
	return subdirLockEntry(p.t, p.dir, key).ResolvedCommit
}

func movedRow(name, from, to string) string {
	return " ~ " + name + " (" + from[:8] + " -> " + to[:8] + ")"
}

func TestUpdate_MovedTag(t *testing.T) {
	t.Parallel()
	p, remote, first := gitDryRunProject(t, "    - acme/remote#stable\n")
	gitCmd(t, remote, "tag", "stable")
	p.install()
	second := commitChange(t, remote, "docs/guide.md", "changed\n")
	p.dryRun(0, dryRunUpToDate)
	gitCmd(t, remote, "tag", "-f", "stable")
	p.install()
	if got := p.locked("acme/remote"); got != first {
		t.Errorf("install locked %s, want %s: only update asks the remote", got, first)
	}
	p.dryRun(0, dryRunPlan(movedRow("acme/remote#stable", first, second)))
	p.update()
	if got := p.locked("acme/remote"); got != second {
		t.Errorf("update locked %s, want %s", got, second)
	}
	p.updateChangesNothing()
}

func transitiveProject(t *testing.T, ref string) (p *dryRunProject, remote, other, first, otherFirst string) {
	t.Helper()
	p, remote, first = gitDryRunProject(t, "    - acme/top#main\n    - acme/other\n")
	gitCmd(t, remote, "tag", "v1.0.0")
	top := filepath.Join(p.dir, "acme", "top")
	subdirGitRepo(t, top, map[string]string{"apm.yml": "name: top\nversion: 1.0.0\ndependencies:\n  apm:\n    - acme/remote#" + ref + "\n"})
	gitCmd(t, top, "branch", "-M", "main")
	other = filepath.Join(p.dir, "acme", "other")
	otherFirst = subdirGitRepo(t, other, map[string]string{"apm.yml": "name: other\nversion: 1.0.0\n"})
	return p, remote, other, first, otherFirst
}

func TestUpdate_TransitivePackages(t *testing.T) {
	t.Parallel()
	p, remote, other, first, otherFirst := transitiveProject(t, "main")
	p.install()
	second := commitChange(t, remote, "docs/guide.md", "changed\n")
	otherSecond := commitChange(t, other, "apm.yml", "name: other\nversion: 2.0.0\n")

	restore := p.hideRemote("acme/other")
	p.dryRun(0, dryRunPlan(movedRow("acme/remote#main", first, second)), "acme/top")
	p.update("acme/top")
	if got := p.locked("acme/remote"); got != second {
		t.Errorf("update acme/top locked acme/remote at %s, want %s", got, second)
	}
	if got := p.locked("acme/other"); got != otherFirst {
		t.Errorf("update acme/top moved acme/other to %s", got)
	}
	if got := gitCmd(t, filepath.Join(p.dir, "apm_modules", "acme", "other"), "rev-parse", "HEAD"); got != otherFirst {
		t.Errorf("update acme/top moved the checkout of acme/other to %s", got)
	}
	restore()
	p.dryRun(0, dryRunPlan(movedRow("acme/other", otherFirst, otherSecond)))
}

func TestUpdate_TransitiveSemverTagMoved(t *testing.T) {
	useLocalGitRemotes(t)
	p, remote, _, first, _ := transitiveProject(t, "~1.0.0")
	t.Chdir(p.dir)
	update := func(dryRun bool) string {
		return captureUninstallStdout(t, func() {
			if err := runUpdate(&installDeps{tags: subdirPathTagLister{}, loader: subdirPathLoader{subdirRealLoader()}}, false, false, "", dryRun); err != nil {
				t.Fatal(err)
			}
		})
	}
	update(false)
	if got := p.locked("acme/remote"); got != first {
		t.Fatalf("locked %s, want %s", got, first)
	}
	second := commitChange(t, remote, "docs/guide.md", "changed\n")
	gitCmd(t, remote, "tag", "-f", "v1.0.0")
	if got, want := update(true), dryRunPlan(movedRow("acme/remote#v1.0.0", first, second)); got != want {
		t.Errorf("update --dry-run printed:\n%s\nwant:\n%s", got, want)
	}
	update(false)
	if got := p.locked("acme/remote"); got != second {
		t.Errorf("update locked %s, want the commit the tag has now, %s", got, second)
	}
}

func TestUpdate_RemoteCannotBeAsked(t *testing.T) {
	t.Parallel()
	for _, ref := range []string{"#main", ""} {
		t.Run("ref"+ref, func(t *testing.T) {
			t.Parallel()
			p, _, _ := gitDryRunProject(t, "    - acme/remote"+ref+"\n")
			p.install()
			p.hideRemote("acme/remote")
			before := contentsOf(p.state())
			for _, args := range [][]string{{"install"}, {"install", "--frozen"}} {
				if res := p.run(args...); res.code != 0 {
					t.Errorf("%v without the remote: exit = %d\n%s", args, res.code, res.text())
				}
			}
			p.sameContents("install without the remote", before)
			reason := "loading package acme/remote: cannot check acme/remote for a newer commit: 'acme/remote' does not appear to be a git repository\n"
			p.dryRun(1, " x update --dry-run: "+reason)
			if res := p.run("update"); res.code != 1 || res.stdout != " x update: "+reason {
				t.Errorf("update: exit = %d\n%s", res.code, res.text())
			}
			p.sameContents("update without the remote", before)
		})
	}
}

func TestUpdate_CommitIsNotAskedFor(t *testing.T) {
	t.Parallel()
	p, _, first := gitDryRunProject(t, "    - acme/remote#main\n")
	p.write(map[string]string{"apm.yml": "name: proj\nversion: 1.0.0\ntargets: [claude]\ndependencies:\n  apm:\n    - acme/remote#" + first + "\n"})
	p.install()
	p.hideRemote("acme/remote")
	p.dryRun(0, dryRunUpToDate)
	p.updateChangesNothing()
}

func TestUpdate_WithoutALock(t *testing.T) {
	t.Parallel()
	p, remote, _ := gitDryRunProject(t, "    - acme/remote#main\n")
	p.install()
	second := commitChange(t, remote, "docs/guide.md", "changed\n")
	if err := os.Remove(filepath.Join(p.dir, "apm.lock.yaml")); err != nil {
		t.Fatal(err)
	}
	p.update()
	if got := p.locked("acme/remote"); got != second {
		t.Errorf("update with no lock locked %s, want the remote's %s", got, second)
	}
}
