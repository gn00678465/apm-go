package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func findingKinds(fs []Finding) map[FindingKind][]string {
	out := map[FindingKind][]string{}
	for _, f := range fs {
		out[f.Kind] = append(out[f.Kind], f.Path)
	}
	return out
}

func TestDoctor_ReportsSixKindsAndFixesOnlyTheFirstThree(t *testing.T) {
	env := newSvcEnv(t, true)
	if !canMakeSymlinks(env.home) {
		t.Skip("this test needs symlinks for the dangling link")
	}
	linked := env.skillDir(t, "linked", map[string]string{"SKILL.md": "l"})
	env.install(t, Source{Type: SourceLocalLink, Ref: linked}, "", projector.TargetClaude)
	copied := env.skillDir(t, "copied", map[string]string{"SKILL.md": "c"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: copied}, "", projector.TargetClaude, projector.TargetCodex)
	env.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		return recordingProjector{projector.NewDriver(reg, func() bool { return false }), env.requests, env.fail}
	}
	env.install(t, Source{Type: SourceLocalCopy, Ref: copied}, "", projector.TargetAntigravity)

	if err := os.RemoveAll(linked); err != nil {
		t.Fatal(err)
	}
	if err := removeEntry(env.target(projector.TargetClaude, "copied")); err != nil {
		t.Fatal(err)
	}
	cfg := env.config(t)
	tc := cfg.Targets[projector.TargetCodex]
	tc.Skills = nil
	cfg.Targets[projector.TargetCodex] = tc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	shared := filepath.Join(env.home, ".agents", "skills")
	writeTree(t, filepath.Join(shared, "copied"), map[string]string{"SKILL.md": "shared"})
	user := env.target(projector.TargetClaude, "mine")
	writeTree(t, user, map[string]string{"SKILL.md": "the user's"})
	notASkill := env.target(projector.TargetClaude, "notes")
	writeTree(t, notASkill, map[string]string{"README.md": "not a skill"})
	outside := filepath.Join(env.src, "outside")
	writeTree(t, outside, map[string]string{"keep.txt": "keep"})
	stage := filepath.Join(filepath.Dir(user), ".apm-stage-123")
	writeTree(t, filepath.Join(stage, "old"), map[string]string{"SKILL.md": "old copy"})
	writeTree(t, stage, map[string]string{projector.StageMarker: "apm-go projector staging directory\n"})
	symlink(t, outside, filepath.Join(stage, "new"))
	storeStage := filepath.Join(env.svc.Paths.StagingDir(), "stage-9")
	writeTree(t, storeStage, map[string]string{"x": "x"})
	userStage := filepath.Join(filepath.Dir(user), ".apm-stage-user")
	writeTree(t, userStage, map[string]string{"SKILL.md": "not ours"})

	sharedBefore := homeSnapshot(shared)
	homeBefore := homeSnapshot(env.home)
	rep, err := env.svc.Doctor(false)
	if err != nil {
		t.Fatal(err)
	}
	kinds := findingKinds(rep.Findings)
	want := map[FindingKind][]string{
		FindingDanglingLink:        {env.target(projector.TargetClaude, "linked")},
		FindingMissingProjection:   {env.target(projector.TargetClaude, "copied")},
		FindingOrphanProjection:    {env.target(projector.TargetCodex, "copied")},
		FindingCrossToolShadow:     {filepath.Join(shared, "copied")},
		FindingDegradedCopy:        {env.target(projector.TargetAntigravity, "copied")},
		FindingDiscoveredUnmanaged: {user},
	}
	if !reflect.DeepEqual(kinds, want) {
		t.Errorf("findings = %v\nwant       %v", kinds, want)
	}
	if !slices.Equal(rep.Leftovers, []string{stage, storeStage}) {
		t.Errorf("leftovers = %v", rep.Leftovers)
	}
	after := homeSnapshot(env.home)
	delete(after, env.svc.Paths.StateFile())
	delete(homeBefore, env.svc.Paths.StateFile())
	if !reflect.DeepEqual(after, homeBefore) {
		t.Error("doctor without --fix changed something other than state.json")
	}
	if got := env.state(t).Discovered; len(got) != 1 || got[0].ID != "claude:mine" || got[0].FoundPath != user || got[0].Fingerprint == "" {
		t.Errorf("discovered = %+v", got)
	}

	rep, err = env.svc.Doctor(true)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Fixed == nil {
		t.Fatal("--fix ran no reconcile")
	}
	st := env.state(t)
	if _, ok := st.Projections[ProjectionKey{Target: projector.TargetCodex, Skill: "copied"}]; ok {
		t.Error("the orphan projection is still recorded")
	}
	if _, err := os.Lstat(env.target(projector.TargetCodex, "copied")); !os.IsNotExist(err) {
		t.Errorf("the orphan projection is still on disk: %v", err)
	}
	if _, err := os.Stat(filepath.Join(env.target(projector.TargetClaude, "copied"), "SKILL.md")); err != nil {
		t.Errorf("the missing projection was not made again: %v", err)
	}
	if rec := st.Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "linked"}]; rec.Status == ProjectionOK {
		t.Errorf("a dangling link whose source is gone is recorded as ok: %+v", rec)
	}
	if rec := st.Projections[ProjectionKey{Target: projector.TargetAntigravity, Skill: "copied"}]; rec.Mode != projector.ModeCopy {
		t.Errorf("--fix changed the degraded copy: %+v", rec)
	}
	for _, p := range []string{stage, storeStage} {
		if _, err := os.Lstat(p); !os.IsNotExist(err) {
			t.Errorf("leftover %s is still there: %v", p, err)
		}
	}
	if got := readTree(t, outside); got["keep.txt"] != "keep" {
		t.Errorf("cleaning a leftover removed what its link pointed at: %v", got)
	}
	for _, p := range []string{user, notASkill, userStage} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("--fix removed the user's %s: %v", p, err)
		}
	}
	if !reflect.DeepEqual(homeSnapshot(shared), sharedBefore) {
		t.Error("Law 2 (Target Isolation): doctor wrote into ~/.agents/skills")
	}
	again, err := env.svc.Doctor(false)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range again.Findings {
		if f.Kind == FindingMissingProjection || f.Kind == FindingOrphanProjection {
			t.Errorf("after --fix: %+v", f)
		}
	}
}

func TestDoctor_FixRelinksADanglingRecordedLink(t *testing.T) {
	env := newSvcEnv(t, true)
	if !canMakeSymlinks(env.home) {
		t.Skip("needs symlinks")
	}
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	env.fail[projector.TargetClaude] = errors.New("injected")
	upgradeTo(t, env, src, "v2")
	delete(env.fail, projector.TargetClaude)
	if err := os.RemoveAll(env.svc.Paths.ObjectDir("demo", r1)); err != nil {
		t.Fatal(err)
	}
	rep, err := env.svc.Doctor(false)
	if err != nil {
		t.Fatal(err)
	}
	if kinds := findingKinds(rep.Findings); !reflect.DeepEqual(kinds[FindingDanglingLink], []string{env.target(projector.TargetClaude, "demo")}) {
		t.Fatalf("findings = %v", kinds)
	}
	if _, err := env.svc.Doctor(true); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(env.target(projector.TargetClaude, "demo"), "SKILL.md")); err != nil || string(data) != "v2" {
		t.Errorf("after --fix the projection holds %q, %v", data, err)
	}
	if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]; rec.Status != ProjectionOK {
		t.Errorf("record = %+v", rec)
	}
}

func TestDoctor_LeavesAForeignDanglingLink(t *testing.T) {
	env := newSvcEnv(t, true)
	if !canMakeSymlinks(env.home) {
		t.Skip("needs symlinks")
	}
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude)
	p := env.target(projector.TargetClaude, "demo")
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(env.src, "nowhere")
	symlink(t, foreign, p)
	rep, err := env.svc.Doctor(true)
	if err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(p); err != nil || target != foreign {
		t.Errorf("Law 3 (No-Clobber Safety): the user's link now points at %q, %v", target, err)
	}
	if rep.Fixed == nil || len(rep.Fixed.Problems()) != 1 || rep.Fixed.Problems()[0].Outcome != OutcomeConflict {
		t.Errorf("fix = %+v", rep.Fixed)
	}
}
