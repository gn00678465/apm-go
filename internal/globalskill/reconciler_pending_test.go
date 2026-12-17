package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type lockedMove struct {
	env    svcEnv
	target projector.TargetKey
	key    ProjectionKey
	old    string
	moved  string
	locked *bool
}

func startLockedMove(t *testing.T, upgrade bool) lockedMove {
	t.Helper()
	env := newSvcEnv(t, false)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	target := projector.TargetAntigravity
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
	other := filepath.Join(env.home, "other")
	cfg := env.config(t)
	tc := cfg.Targets[target]
	tc.OverrideSkillsDir = other
	cfg.Targets[target] = tc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	locked := true
	env.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		return removeFails{projector.NewDriver(reg, func() bool { return false }), locked}
	}
	m := lockedMove{env: env, target: target, key: ProjectionKey{Target: target, Skill: "demo"}, old: env.target(target, "demo"), moved: filepath.Join(other, "demo"), locked: &locked}
	if upgrade {
		writeTree(t, a, map[string]string{"SKILL.md": "B"})
		if _, err := env.svc.Upgrade(UpgradeRequest{All: true}); err != nil {
			t.Fatal(err)
		}
	} else if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestReconcile_AMoveWhoseRemovalsFailConvergesOnceTheFaultIsGone(t *testing.T) {
	for name, upgrade := range map[string]bool{"a move": false, "an upgrade with a move": true} {
		t.Run(name, func(t *testing.T) {
			m := startLockedMove(t, upgrade)
			want := map[bool]string{false: "A", true: "B"}[upgrade]
			rec := m.env.state(t).Projections[m.key]
			if rec.TargetPath != m.old || rec.Status != ProjectionError || rec.LastError == nil {
				t.Errorf("Law 4 (Immutable Upgrade & Rollback): record = %+v, want the old place kept with the error", rec)
			}
			if rec.Pending == nil || rec.Pending.TargetPath != m.moved || rec.Pending.Mode != projector.ModeCopy {
				t.Errorf("record.Pending = %+v, want the copy apm-go wrote at %s", rec.Pending, m.moved)
			}
			saves := 0
			m.env.svc.stateSaves = &saves
			if _, err := m.env.svc.Reconcile(Scope{}, false); err != nil {
				t.Fatal(err)
			}
			if saves != 0 {
				t.Errorf("Law 1 (Idempotence): a rerun while the fault lasts wrote state.json %d times", saves)
			}
			*m.locked = false
			rep, err := m.env.svc.Reconcile(Scope{}, false)
			if err != nil || len(rep.Problems()) != 0 {
				t.Fatalf("Law 4 (Immutable Upgrade & Rollback): the rerun after the fault = %+v, %v", rep.Results, err)
			}
			rec = m.env.state(t).Projections[m.key]
			if rec.TargetPath != m.moved || rec.Status != ProjectionOK || rec.Pending != nil {
				t.Errorf("record after the rerun = %+v", rec)
			}
			if data, err := os.ReadFile(filepath.Join(m.moved, "SKILL.md")); err != nil || string(data) != want {
				t.Errorf("the new place holds %q, %v, want %q", data, err, want)
			}
			if _, err := os.Lstat(m.old); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("the old place is still there: %v", err)
			}
		})
	}
}

func TestReconcile_AFailedMoveDoesNotOverwriteWhatTheUserChangedAtTheNewPlace(t *testing.T) {
	m := startLockedMove(t, false)
	writeTree(t, m.moved, map[string]string{"SKILL.md": "mine"})
	*m.locked = false
	for range 2 {
		rep, err := m.env.svc.Reconcile(Scope{}, false)
		if err != nil {
			t.Fatal(err)
		}
		if p := rep.Problems(); len(p) != 1 || p[0].Outcome != OutcomeConflict {
			t.Fatalf("problems = %+v, want one conflict", p)
		}
		if data, err := os.ReadFile(filepath.Join(m.moved, "SKILL.md")); err != nil || string(data) != "mine" {
			t.Errorf("Law 3 (No-Clobber Safety): the user's copy holds %q, %v", data, err)
		}
		rec := m.env.state(t).Projections[m.key]
		if rec.TargetPath != m.old || rec.Pending != nil {
			t.Errorf("record = %+v, want the old place with no pending entry", rec)
		}
		if data, err := os.ReadFile(filepath.Join(m.old, "SKILL.md")); err != nil || string(data) != "A" {
			t.Errorf("the old place holds %q, %v", data, err)
		}
	}
}

func TestDisable_RemovesTheEntryAFailedMoveLeft(t *testing.T) {
	m := startLockedMove(t, false)
	*m.locked = false
	res, err := m.env.svc.Disable("demo", []projector.TargetKey{m.target})
	rep := res.Reconcile
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("Disable = %+v, %v", rep.Results, err)
	}
	for _, p := range []string{m.old, m.moved} {
		if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", p, err)
		}
	}
	if _, ok := m.env.state(t).Projections[m.key]; ok {
		t.Error("the record is still there")
	}
}

func TestReconcile_MovingBackDropsTheEntryAFailedMoveLeft(t *testing.T) {
	m := startLockedMove(t, false)
	*m.locked = false
	cfg := m.env.config(t)
	tc := cfg.Targets[m.target]
	tc.OverrideSkillsDir = ""
	cfg.Targets[m.target] = tc
	if err := NewConfigStore(m.env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	rep, err := m.env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
	}
	if _, err := os.Lstat(m.moved); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the entry the failed move left is still there: %v", err)
	}
	rec := m.env.state(t).Projections[m.key]
	if rec.TargetPath != m.old || rec.Status != ProjectionOK || rec.Pending != nil {
		t.Errorf("record = %+v", rec)
	}
}

func TestDoctor_TheEntryAFailedMoveLeftIsManaged(t *testing.T) {
	m := startLockedMove(t, false)
	rep, err := m.env.svc.Doctor(false)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Discovered) != 0 {
		t.Errorf("doctor takes the entry a failed move left for an unmanaged skill: %+v", rep.Discovered)
	}
}
