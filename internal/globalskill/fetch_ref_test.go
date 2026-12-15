package globalskill

import (
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestUpgradeCheck_ComparesTheFullRefNotATailOfIt(t *testing.T) {
	env := newSvcEnv(t, true)
	dir := filepath.Join(env.src, "demo")
	gitRepo(t, dir, map[string]string{"SKILL.md": "v1"})
	gitT(t, dir, "branch", "feature/next")
	gitT(t, dir, "checkout", "-q", "-b", "next")
	next := gitCommit(t, dir, map[string]string{"SKILL.md": "v2"})
	env.install(t, Source{Type: SourceGit, Ref: dir, Branch: "next"}, "demo", projector.TargetClaude)
	r, err := env.svc.Upgrade(UpgradeRequest{All: true, Check: true})
	if err != nil {
		t.Fatal(err)
	}
	sk := env.state(t).Skills["demo"]
	if sk.RemoteRevision != next || sk.UpdateStatus != UpdateUpToDate {
		t.Errorf("next=%s installed=%s check=%s status=%v err=%v", next, sk.SourceRevision, sk.RemoteRevision, sk.UpdateStatus, r.Skills[0].Err)
	}
}

func TestGitFetcher_CheckReadsATagAsItsCommit(t *testing.T) {
	env := newSvcEnv(t, true)
	dir := filepath.Join(env.src, "demo")
	first := gitRepo(t, dir, map[string]string{"SKILL.md": "v1"})
	gitT(t, dir, "tag", "-a", "-m", "release", "v1")
	gitT(t, dir, "branch", "release/v1")
	gitCommit(t, dir, map[string]string{"SKILL.md": "v2"})
	gitT(t, dir, "branch", "-f", "release/v1")
	res, err := (GitFetcher{}).Fetch(Source{Type: SourceGit, Ref: dir, Branch: "v1"}, t.TempDir())
	if err != nil || res.Commit != first {
		t.Fatalf("Fetch(v1) = %+v, %v; want %s", res, err, first)
	}
	got, err := (GitFetcher{}).Check(Source{Type: SourceGit, Ref: dir, Branch: "v1"})
	if err != nil || got != first {
		t.Errorf("Check(v1) = %q, %v; want the tagged commit %s", got, err, first)
	}
}
