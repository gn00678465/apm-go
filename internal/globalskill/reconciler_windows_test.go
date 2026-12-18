//go:build windows

package globalskill

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestReconcile_ACopyHeldOpenKeepsTheOldRecordAndARerunConverges(t *testing.T) {
	env := newSvcEnv(t, false)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude, projector.TargetAntigravity).Skills[0].Rev
	if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetAntigravity, Skill: "demo"}]; rec.Mode != projector.ModeCopy {
		t.Fatalf("antigravity mode = %s, want a copy", rec.Mode)
	}
	reader, err := os.Open(filepath.Join(env.target(projector.TargetAntigravity, "demo"), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, src, map[string]string{"SKILL.md": "v2\n"})
	up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	r2 := up.Skills[0].To
	problems := up.Skills[0].Reconcile.Problems()
	if len(problems) != 1 || problems[0].Key.Target != projector.TargetAntigravity || problems[0].Outcome != OutcomeFailed {
		t.Fatalf("problems = %+v", problems)
	}
	st := env.state(t)
	rec := st.Projections[ProjectionKey{Target: projector.TargetAntigravity, Skill: "demo"}]
	if rec.SourcePath != env.svc.Paths.ObjectDir("demo", r1) || rec.Status != ProjectionError || rec.SourceHash != r1 {
		t.Errorf("the held-open projection's record = %+v, want the old revision with the error", rec)
	}
	if data, _ := os.ReadFile(filepath.Join(env.target(projector.TargetAntigravity, "demo"), "SKILL.md")); string(data) != "v1\n" {
		t.Errorf("antigravity holds %q, want the whole old copy", data)
	}
	if rec := st.Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]; rec.SourcePath != env.svc.Paths.ObjectDir("demo", r2) {
		t.Errorf("claude was rolled back: %+v", rec)
	}
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("rerun = %+v, %v", rep.Problems(), err)
	}
	if data, _ := os.ReadFile(filepath.Join(env.target(projector.TargetAntigravity, "demo"), "SKILL.md")); string(data) != "v2\n" {
		t.Errorf("after the rerun antigravity holds %q", data)
	}
	doc, err := env.svc.Doctor(true)
	if err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(env.target(projector.TargetAntigravity, "demo")))
	for _, e := range entries {
		if e.Name() != "demo" {
			t.Errorf("after doctor --fix the skills directory holds %s (cleaned %v)", e.Name(), doc.Cleaned)
		}
	}
}

func TestGC_AnObjectHeldOpenIsReportedNotFatal(t *testing.T) {
	env := newSvcEnv(t, true)
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	upgradeTo(t, env, src, "v2\n")
	reader, err := os.Open(filepath.Join(env.svc.Paths.ObjectDir("demo", r1), "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	res, err := env.svc.Uninstall("demo", false)
	if err != nil {
		t.Fatalf("Uninstall with an object held open = %v", err)
	}
	if len(res.Warnings) == 0 {
		t.Error("the held-open object gave no warning")
	}
	if _, ok := env.config(t).Skills["demo"]; ok {
		t.Error("the config still has the skill")
	}
}
