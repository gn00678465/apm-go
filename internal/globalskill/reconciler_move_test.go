package globalskill

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func moveClaude(t *testing.T, env svcEnv, dir string) {
	t.Helper()
	cfg := env.config(t)
	tc := cfg.Targets[projector.TargetClaude]
	tc.OverrideSkillsDir = dir
	cfg.Targets[projector.TargetClaude] = tc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
}

func TestReconcile_AMoveThatCannotProjectKeepsTheOldProjection(t *testing.T) {
	cases := map[string]func(env svcEnv, moved string){
		"the user has a directory there": func(env svcEnv, moved string) {
			writeTree(t, moved, map[string]string{"SKILL.md": "mine"})
		},
		"the target fails": func(env svcEnv, moved string) {
			env.fail[projector.TargetClaude] = errors.New("injected: busy")
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			env := newSvcEnv(t, true)
			a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
			env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
			old := env.target(projector.TargetClaude, "demo")
			key := ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}
			recBefore := env.state(t).Projections[key]
			oldBefore := homeSnapshot(filepath.Dir(old))
			other := filepath.Join(env.home, "other")
			moved := filepath.Join(other, "demo")
			moveClaude(t, env, other)
			setup(env, moved)
			userBefore := homeSnapshot(other)
			*env.requests = nil
			rep, err := env.svc.Reconcile(Scope{}, false)
			if err != nil {
				t.Fatal(err)
			}
			if p := rep.Problems(); len(p) != 1 {
				t.Fatalf("problems = %+v", p)
			}
			for _, req := range *env.requests {
				if _, isRemove := req.Policy.(projector.Recorded); isRemove {
					t.Errorf("the old projection was removed before the new one was in place: %+v", req)
				}
			}
			if got := homeSnapshot(filepath.Dir(old)); !maps.Equal(got, oldBefore) {
				t.Error("the old projection changed although the move failed")
			}
			if got := homeSnapshot(other); !maps.Equal(got, userBefore) {
				t.Error("Law 3 (No-Clobber Safety): the new place changed although the move failed")
			}
			rec, ok := env.state(t).Projections[key]
			if !ok || rec.TargetPath != recBefore.TargetPath || rec.SourcePath != recBefore.SourcePath || rec.Status == ProjectionOK || rec.LastError == nil {
				t.Errorf("record = %+v, %v; want the old record kept with an error", rec, ok)
			}
			delete(env.fail, projector.TargetClaude)
			if err := removeEntry(moved); err != nil {
				t.Fatal(err)
			}
			rep, err = env.svc.Reconcile(Scope{}, false)
			if err != nil || len(rep.Problems()) != 0 {
				t.Fatalf("rerun = %+v, %v", rep.Problems(), err)
			}
			if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the old projection is still there after the move: %v", err)
			}
			if data, err := os.ReadFile(filepath.Join(moved, "SKILL.md")); err != nil || string(data) != "A" {
				t.Errorf("the moved projection holds %q, %v", data, err)
			}
			if rec := env.state(t).Projections[key]; rec.TargetPath != moved || rec.Status != ProjectionOK {
				t.Errorf("record after the move = %+v", rec)
			}
		})
	}
}

func TestReconcile_AMoveUsesNoClobberAtTheNewPlace(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	moveClaude(t, env, filepath.Join(env.home, "other"))
	*env.requests = nil
	if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	reqs := *env.requests
	if len(reqs) != 2 {
		t.Fatalf("requests = %+v", reqs)
	}
	if _, ok := reqs[0].Policy.(projector.NoClobber); !ok {
		t.Errorf("the first request is %+v, want a projection at the new place under NoClobber", reqs[0])
	}
	if _, ok := reqs[1].Policy.(projector.Recorded); !ok {
		t.Errorf("the second request is %+v, want the removal of the old place under Recorded", reqs[1])
	}
}

func TestReconcile_ASecondRunWritesTheStateZeroTimes(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude, projector.TargetCodex, projector.TargetAntigravity)
	saves := 0
	env.svc.stateSaves = &saves
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Results) != 3 {
		t.Fatalf("results = %+v", rep.Results)
	}
	if saves != 0 {
		t.Errorf("Law 1 (Idempotence): a reconcile with nothing to do wrote state.json %d times", saves)
	}
}

type removeFails struct {
	Projector
	fail bool
}

func (r removeFails) Remove(req projector.Request) (projector.Result, error) {
	if r.fail {
		return projector.Result{}, errors.New("injected: the old place is locked")
	}
	return r.Projector.Remove(req)
}

func TestReconcile_AMoveWhoseOldPlaceCannotBeRemovedKeepsTheNewOneAsPending(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	old := env.target(projector.TargetClaude, "demo")
	key := ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}
	recBefore := env.state(t).Projections[key]
	oldBefore := homeSnapshot(filepath.Dir(old))
	other := filepath.Join(env.home, "other")
	moved := filepath.Join(other, "demo")
	moveClaude(t, env, other)
	link := canMakeSymlinks(env.home)
	locked := true
	env.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		dir, _ := reg.SkillsDir(projector.TargetClaude)
		return removeFails{projector.NewDriver(reg, func() bool { return link }), locked && samePath(dir, filepath.Dir(old))}
	}
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if p := rep.Problems(); len(p) != 1 || p[0].Outcome != OutcomeFailed {
		t.Fatalf("problems = %+v", p)
	}
	if data, err := os.ReadFile(filepath.Join(moved, "SKILL.md")); err != nil || string(data) != "A" {
		t.Errorf("the new place holds %q, %v", data, err)
	}
	if got := homeSnapshot(filepath.Dir(old)); !maps.Equal(got, oldBefore) {
		t.Error("the old projection changed although it could not be removed")
	}
	rec := env.state(t).Projections[key]
	if rec.TargetPath != recBefore.TargetPath || rec.Status != ProjectionError || rec.LastError == nil {
		t.Errorf("record = %+v; want the old record with the error", rec)
	}
	if rec.Pending == nil || rec.Pending.TargetPath != moved {
		t.Errorf("record.Pending = %+v, want the entry apm-go wrote at %s", rec.Pending, moved)
	}
	before := homeSnapshot(env.home)
	saves := 0
	env.svc.stateSaves = &saves
	if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	if after := homeSnapshot(env.home); saves != 0 || !maps.Equal(after, before) {
		t.Errorf("Law 1 (Idempotence): a rerun while the old place stays locked wrote state.json %d times or changed the disk", saves)
	}
	locked = false
	rep, err = env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("rerun = %+v, %v", rep.Problems(), err)
	}
	if rec := env.state(t).Projections[key]; rec.TargetPath != moved || rec.Status != ProjectionOK || rec.Pending != nil {
		t.Errorf("record after the rerun = %+v", rec)
	}
	if _, err := os.Lstat(old); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the old projection is still there: %v", err)
	}
}
