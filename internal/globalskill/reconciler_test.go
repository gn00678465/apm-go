package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/gitops"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestReconcile_OneFailedTargetKeepsItsOldRecordAndARerunConverges(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetCodex, projector.TargetAntigravity).Skills[0].Rev
	writeTree(t, src, map[string]string{"SKILL.md": "v2\n"})
	env.fail[projector.TargetCodex] = errors.New("injected: codex skills directory is busy")
	up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	r2 := up.Skills[0].To
	problems := up.Skills[0].Reconcile.Problems()
	if len(problems) != 1 || problems[0].Key.Target != projector.TargetCodex || problems[0].Outcome != OutcomeFailed {
		t.Fatalf("problems = %+v", problems)
	}
	st := env.state(t)
	for _, tk := range []projector.TargetKey{projector.TargetClaude, projector.TargetAntigravity} {
		if rec := st.Projections[ProjectionKey{Target: tk, Skill: "demo"}]; rec.SourcePath != env.svc.Paths.ObjectDir("demo", r2) || rec.Status != ProjectionOK {
			t.Errorf("%s was rolled back or not written: %+v", tk, rec)
		}
	}
	codex := st.Projections[ProjectionKey{Target: projector.TargetCodex, Skill: "demo"}]
	if codex.SourcePath != env.svc.Paths.ObjectDir("demo", r1) || codex.Status != ProjectionError || codex.LastError == nil || !strings.Contains(*codex.LastError, "busy") {
		t.Errorf("Law 4 (Immutable Upgrade & Rollback): the failed codex record = %+v, want the old revision with the error", codex)
	}
	if data, _ := os.ReadFile(filepath.Join(env.target(projector.TargetCodex, "demo"), "SKILL.md")); string(data) != "v1\n" {
		t.Errorf("codex holds %q", data)
	}
	delete(env.fail, projector.TargetCodex)
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("rerun = %+v, %v", rep, err)
	}
	if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetCodex, Skill: "demo"}]; rec.SourcePath != env.svc.Paths.ObjectDir("demo", r2) || rec.Status != ProjectionOK || rec.LastError != nil {
		t.Errorf("the rerun did not converge: %+v", rec)
	}
	before := homeSnapshot(env.home)
	*env.requests = nil
	rep, err = env.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rep.Results {
		if r.Outcome != OutcomeUnchanged {
			t.Errorf("Law 1 (Idempotence): third run %+v", r)
		}
	}
	if !reflect.DeepEqual(homeSnapshot(env.home), before) {
		t.Error("Law 1 (Idempotence): a reconcile with nothing to do wrote to the home")
	}
}

func TestReconcile_PoliciesComeFromTheLedgerAndForceAlone(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	user := env.target(projector.TargetCodex, "demo")
	writeTree(t, user, map[string]string{"SKILL.md": "the user's own"})
	res, err := env.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: src}, Targets: []projector.TargetKey{projector.TargetClaude, projector.TargetCodex}})
	if err != nil {
		t.Fatal(err)
	}
	policies := map[projector.TargetKey]projector.ReplacePolicy{}
	for _, req := range *env.requests {
		policies[req.Target] = req.Policy
	}
	if _, ok := policies[projector.TargetCodex].(projector.NoClobber); !ok {
		t.Errorf("a first projection used %T, want NoClobber", policies[projector.TargetCodex])
	}
	if p := res.Reconcile.Problems(); len(p) != 1 || p[0].Outcome != OutcomeConflict {
		t.Fatalf("problems = %+v", p)
	}
	if got := readTree(t, user); got["SKILL.md"] != "the user's own" {
		t.Errorf("Law 3 (No-Clobber Safety): the user's directory became %v", got)
	}
	*env.requests = nil
	writeTree(t, src, map[string]string{"SKILL.md": "y"})
	if _, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}}); err != nil {
		t.Fatal(err)
	}
	for _, req := range *env.requests {
		if req.Target != projector.TargetClaude {
			continue
		}
		rec, ok := req.Policy.(projector.Recorded)
		if !ok || rec.SourcePath == "" {
			t.Errorf("an upgrade of a recorded projection used %#v, want Recorded from the ledger", req.Policy)
		}
	}
	if _, err := env.svc.Enable("demo", []projector.TargetKey{projector.TargetCodex}, true); err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, user); got["SKILL.md"] != "y" {
		t.Errorf("enable --force did not replace the directory: %v", got)
	}
}

func TestReconcile_UserEntryOverARecordedLinkIsReleasedNotDeleted(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude)
	p := env.target(projector.TargetClaude, "demo")
	if err := removeEntry(p); err != nil {
		t.Fatal(err)
	}
	writeTree(t, p, map[string]string{"SKILL.md": "mine"})
	res, err := env.svc.Disable("demo", []projector.TargetKey{projector.TargetClaude})
	rep := res.Reconcile
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 1 || rep.Results[0].Outcome != OutcomeReleased {
		t.Fatalf("results = %+v", rep.Results)
	}
	if got := readTree(t, p); got["SKILL.md"] != "mine" {
		t.Errorf("Law 3 (No-Clobber Safety): the user's directory became %v", got)
	}
	if _, ok := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]; ok {
		t.Error("the released projection is still in the ledger")
	}
}

func TestGitFetcher_ChecksURLRewritesBeforeCloning(t *testing.T) {
	env := newSvcEnv(t, true)
	repo := filepath.Join(env.src, "demo")
	gitRepo(t, repo, map[string]string{"SKILL.md": "x"})
	restore := gitops.SetConfigProbeForTest(gitops.FailingGitConfigProbe)
	defer restore()
	scratch := t.TempDir()
	if _, err := (GitFetcher{}).Fetch(Source{Type: SourceGit, Ref: repo}, scratch); err == nil || !strings.Contains(err.Error(), "Git config probe failed") {
		t.Fatalf("Fetch under a git config that cannot be read = %v", err)
	}
	if entries, _ := os.ReadDir(scratch); len(entries) != 0 {
		t.Errorf("the clone ran before the check: %v", entries)
	}
	if _, err := (GitFetcher{}).Check(Source{Type: SourceGit, Ref: repo}); err == nil {
		t.Error("Check ran under a git config that cannot be read")
	}
}

func TestGitFetcher_CheckReadsTheBranchTip(t *testing.T) {
	env := newSvcEnv(t, true)
	repo := filepath.Join(env.src, "demo")
	gitRepo(t, repo, map[string]string{"SKILL.md": "x"})
	gitT(t, repo, "checkout", "-q", "-b", "next")
	next := gitCommit(t, repo, map[string]string{"SKILL.md": "y"})
	gitT(t, repo, "checkout", "-q", "main")
	got, err := (GitFetcher{}).Check(Source{Type: SourceGit, Ref: repo, Branch: "next"})
	if err != nil || got != next {
		t.Errorf("Check(next) = %q, %v, want %q", got, err, next)
	}
	res, err := (GitFetcher{}).Fetch(Source{Type: SourceGit, Ref: repo, Branch: "next"}, t.TempDir())
	if err != nil || res.Commit != next {
		t.Fatalf("Fetch(next) = %+v, %v", res, err)
	}
	if _, err := os.Stat(filepath.Join(res.Dir, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the fetched tree still has .git: %v", err)
	}
}

func TestLocalCopyFetcher_RefusesASubpathOutOfTheSource(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	for _, sub := range []string{"../demo", "a/../../x", "/abs"} {
		if _, err := (LocalCopyFetcher{Home: env.home}).Fetch(Source{Type: SourceLocalCopy, Ref: src, Subpath: sub}, ""); err == nil {
			t.Errorf("Fetch with subpath %q succeeded", sub)
		}
	}
}

func TestReconcile_AChangedSkillsDirectoryMovesTheProjection(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude)
	old := env.target(projector.TargetClaude, "demo")
	cfg := env.config(t)
	tc := cfg.Targets[projector.TargetClaude]
	tc.OverrideSkillsDir = "~/elsewhere/skills"
	cfg.Targets[projector.TargetClaude] = tc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("reconcile = %+v, %v", rep.Problems(), err)
	}
	moved := filepath.Join(env.home, "elsewhere", "skills", "demo")
	if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old projection is still there: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(moved, "SKILL.md")); err != nil || string(data) != "x" {
		t.Errorf("the moved projection holds %q, %v", data, err)
	}
	if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]; rec.TargetPath != moved {
		t.Errorf("target_path = %s, want %s", rec.TargetPath, moved)
	}
}
