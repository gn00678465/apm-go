package globalskill

import (
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestReconcile_ASkillsDirectoryNamedThroughALinkIsNoMove(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, canLink := range []bool{true, false} {
			t.Run(kind+map[bool]string{true: ", projection", false: ", copy deploy"}[canLink], func(t *testing.T) {
				env := newSvcEnv(t, canLink)
				a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
				env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
				old := env.target(projector.TargetClaude, "demo")
				alias := filepath.Join(env.home, "alias")
				link(t, filepath.Dir(old), alias)
				before := homeSnapshot(filepath.Dir(old))
				moveClaude(t, env, alias)
				rep, err := env.svc.Reconcile(Scope{}, false)
				if err != nil || len(rep.Problems()) != 0 {
					t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
				}
				if got := homeSnapshot(filepath.Dir(old)); !maps.Equal(got, before) {
					t.Errorf("the skills directory changed although only the name of its path did:\nbefore %v\nafter  %v", before, got)
				}
				rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
				if rec.TargetPath != filepath.Join(alias, "demo") || rec.Status != ProjectionOK {
					t.Errorf("record = %+v, want the path through the link with status ok", rec)
				}
				if data, err := os.ReadFile(filepath.Join(rec.TargetPath, "SKILL.md")); err != nil || string(data) != "A" {
					t.Errorf("Law 1 (Idempotence): the recorded path holds %q, %v", data, err)
				}
				saves := 0
				env.svc.stateSaves = &saves
				if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
					t.Fatal(err)
				}
				if saves != 0 {
					t.Errorf("Law 1 (Idempotence): the second reconcile wrote state.json %d times", saves)
				}
			})
		}
	}
}

func TestReconcile_ANewPlaceBelowTheOldLinkIsStillRefused(t *testing.T) {
	env := newSvcEnv(t, true)
	if !canMakeSymlinks(env.home) {
		t.Skip("this account cannot make symbolic links")
	}
	a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
	rev := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude).Skills[0].Rev
	old := env.target(projector.TargetClaude, "demo")
	object := homeSnapshot(env.svc.Paths.ObjectDir("demo", rev))
	moveClaude(t, env, filepath.Join(old, "sub"))
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if p := rep.Problems(); len(p) != 1 {
		t.Fatalf("problems = %+v", p)
	}
	rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
	if rec.TargetPath != old || rec.Status == ProjectionOK {
		t.Errorf("record = %+v, want the old record with an error", rec)
	}
	if data, err := os.ReadFile(filepath.Join(old, "SKILL.md")); err != nil || string(data) != "A" {
		t.Errorf("the old projection holds %q, %v", data, err)
	}
	if got := homeSnapshot(env.svc.Paths.ObjectDir("demo", rev)); !maps.Equal(got, object) {
		t.Error("Law 4 (Immutable Upgrade & Rollback): the object changed")
	}
}

func TestDoctor_AProjectionRecordedThroughAnotherNameOfItsDirectoryIsManaged(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			env := newSvcEnv(t, true)
			a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
			env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
			alias := filepath.Join(env.home, "alias")
			link(t, filepath.Dir(env.target(projector.TargetClaude, "demo")), alias)
			moveClaude(t, env, alias)
			rep, err := env.svc.Doctor(false)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Discovered) != 0 {
				t.Errorf("doctor takes the recorded projection for an unmanaged skill: %+v", rep.Discovered)
			}
		})
	}
}

func TestGC_KeepsAnObjectAProjectionNamesThroughAnotherPath(t *testing.T) {
	env := newSvcEnv(t, true)
	if !canMakeSymlinks(env.home) {
		t.Skip("this account cannot make symbolic links")
	}
	src := env.skillDir(t, "demo", map[string]string{"SKILL.md": "v1\n"})
	r1 := env.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	env.fail[projector.TargetClaude] = errInjected
	upgradeTo(t, env, src, "v2\n")
	upgradeTo(t, env, src, "v3\n")
	delete(env.fail, projector.TargetClaude)
	alias := filepath.Join(env.home, "store")
	symlink(t, env.svc.Paths.Root(), alias)
	st := env.state(t)
	key := ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}
	rec := st.Projections[key]
	rec.SourcePath = filepath.Join(alias, "objects", "demo", string(r1))
	st.Projections[key] = rec
	if err := NewStateStore(env.svc.Paths).Save(st); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.GC(0, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(env.svc.Paths.ObjectDir("demo", r1), "SKILL.md")); err != nil {
		t.Errorf("Law 6 (GC Reachability Safety): GC deleted the object a projection refers to: %v", err)
	}
}
