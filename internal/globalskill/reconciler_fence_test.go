package globalskill

import (
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func objectSnapshots(t *testing.T, env svcEnv) map[string]map[string]string {
	t.Helper()
	out := map[string]map[string]string{}
	ids, _ := os.ReadDir(env.svc.Paths.ObjectsDir())
	for _, id := range ids {
		revs, _ := os.ReadDir(filepath.Join(env.svc.Paths.ObjectsDir(), id.Name()))
		for _, rev := range revs {
			p := filepath.Join(env.svc.Paths.ObjectsDir(), id.Name(), rev.Name())
			out[p] = homeSnapshot(p)
		}
	}
	return out
}

func TestReconcile_ANewPlaceBelowAnEntryWritesIntoNoObject(t *testing.T) {
	type step func(t *testing.T, env svcEnv, a string)
	cases := map[string]struct{ before, op step }{
		"a move": {},
		"an upgrade": {op: func(t *testing.T, env svcEnv, a string) {
			writeTree(t, a, map[string]string{"SKILL.md": "B"})
			if _, err := env.svc.Upgrade(UpgradeRequest{All: true}); err != nil {
				t.Fatal(err)
			}
		}},
		"a rollback": {
			before: func(t *testing.T, env svcEnv, a string) { upgradeTo(t, env, a, "B") },
			op: func(t *testing.T, env svcEnv, a string) {
				if _, err := env.svc.Rollback("demo", ""); err != nil {
					t.Fatal(err)
				}
			},
		},
		"a reinstall from another source": {op: func(t *testing.T, env svcEnv, a string) {
			b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
			cfg := env.config(t)
			sc := cfg.Skills["demo"]
			sc.Source = Source{Type: SourceLocalCopy, Ref: b}
			cfg.Skills["demo"] = sc
			if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
				t.Fatal(err)
			}
			if _, err := env.svc.Install(InstallRequest{Source: sc.Source, Name: "demo", Targets: []projector.TargetKey{projector.TargetClaude}}); err != nil {
				t.Fatal(err)
			}
		}},
		"another skill enabled": {
			before: func(t *testing.T, env svcEnv, a string) {
				o := env.skillDir(t, "other", map[string]string{"SKILL.md": "O"})
				env.install(t, Source{Type: SourceLocalCopy, Ref: o}, "other", projector.TargetCodex)
			},
			op: func(t *testing.T, env svcEnv, a string) {
				if _, err := env.svc.Enable("other", []projector.TargetKey{projector.TargetClaude}, false); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			env := newSvcEnv(t, true)
			if !canMakeSymlinks(env.home) {
				t.Skip("this account cannot make symbolic links")
			}
			a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
			if c.before != nil {
				c.before(t, env, a)
			}
			old := env.target(projector.TargetClaude, "demo")
			wantOld, err := os.ReadFile(filepath.Join(old, "SKILL.md"))
			if err != nil {
				t.Fatal(err)
			}
			objects := objectSnapshots(t, env)
			moveClaude(t, env, filepath.Join(old, "sub"))
			if c.op != nil {
				c.op(t, env, a)
			}
			if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
				t.Fatal(err)
			}
			for p, before := range objects {
				if got := homeSnapshot(p); !maps.Equal(got, before) {
					t.Errorf("Law 4 (Immutable Upgrade & Rollback): object %s changed:\nbefore %v\nafter  %v", p, before, got)
				}
			}
			if _, err := os.Lstat(filepath.Join(old, "sub")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("something was written below the old projection: %v", err)
			}
			rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
			if rec.TargetPath != old || rec.Status == ProjectionOK || rec.LastError == nil {
				t.Errorf("record = %+v, want the old place kept with an error", rec)
			}
			if data, err := os.ReadFile(filepath.Join(old, "SKILL.md")); err != nil || string(data) != string(wantOld) {
				t.Errorf("Law 1 (Idempotence): the old projection holds %q, %v, want %q", data, err, wantOld)
			}
			if _, has := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "other"}]; has {
				t.Error("a projection below the old entry was recorded")
			}
			moveClaude(t, env, "")
			rep, err := env.svc.Reconcile(Scope{}, false)
			if err != nil || len(rep.Problems()) != 0 {
				t.Fatalf("the reconcile after the skills directory came back = %+v, %v", rep.Results, err)
			}
			if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]; rec.Status != ProjectionOK || rec.TargetPath != old {
				t.Errorf("record after the skills directory came back = %+v", rec)
			}
		})
	}
}

func TestReconcile_ANewPlaceBelowACopyIsRefused(t *testing.T) {
	env := newSvcEnv(t, false)
	target := projector.TargetAntigravity
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	o := env.skillDir(t, "other", map[string]string{"SKILL.md": "O"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
	env.install(t, Source{Type: SourceLocalCopy, Ref: o}, "other", target)
	copied := env.target(target, "demo")
	before := homeSnapshot(copied)
	cfg := env.config(t)
	tc := cfg.Targets[target]
	tc.OverrideSkillsDir = filepath.Join(copied, "sub")
	cfg.Targets[target] = tc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	if got := homeSnapshot(copied); !maps.Equal(got, before) {
		t.Errorf("the copy of demo changed:\nbefore %v\nafter  %v", before, got)
	}
	for _, s := range []SkillID{"demo", "other"} {
		rec := env.state(t).Projections[ProjectionKey{Target: target, Skill: s}]
		if rec.TargetPath != env.target(target, string(s)) || rec.Status == ProjectionOK || rec.LastError == nil {
			t.Errorf("record of %s = %+v, want the old place kept with an error", s, rec)
		}
	}
}

func mergeInto(t *testing.T, from, into string) {
	t.Helper()
	if err := os.Rename(from, from+".saved"); err != nil {
		t.Fatal(err)
	}
	symlink(t, into, from)
}

func TestReconcile_APendingAtTheRecordsPlaceIsDecidedByTheDisk(t *testing.T) {
	cases := map[string]struct {
		merge   func(m lockedMove)
		edit    bool
		want    string
		outcome Outcome
		path    func(m lockedMove) string
	}{
		"the new copy is there": {
			merge:   func(m lockedMove) {},
			want:    "B",
			outcome: OutcomeUnchanged,
			path:    func(m lockedMove) string { return m.moved },
		},
		"the old copy is there": {
			merge:   func(m lockedMove) {},
			want:    "B",
			outcome: OutcomeProjected,
			path:    func(m lockedMove) string { return m.moved },
		},
		"the user changed it": {
			merge:   func(m lockedMove) {},
			edit:    true,
			want:    "mine",
			outcome: OutcomeConflict,
			path:    func(m lockedMove) string { return m.old },
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := startLockedMove(t, true)
			if !canMakeSymlinks(m.env.home) {
				t.Skip("this account cannot make symbolic links")
			}
			*m.locked = false
			if name == "the old copy is there" {
				mergeInto(t, filepath.Dir(m.moved), filepath.Dir(m.old))
			} else {
				mergeInto(t, filepath.Dir(m.old), filepath.Dir(m.moved))
			}
			if c.edit {
				writeTree(t, m.moved, map[string]string{"SKILL.md": "mine"})
			}
			for i := range 2 {
				saves := 0
				m.env.svc.stateSaves = &saves
				rep, err := m.env.svc.Reconcile(Scope{}, false)
				if err != nil || len(rep.Results) != 1 {
					t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
				}
				want := c.outcome
				if i == 1 && want == OutcomeProjected {
					want = OutcomeUnchanged
				}
				if rep.Results[0].Outcome != want {
					t.Errorf("run %d: outcome = %+v, want %s", i, rep.Results[0], want)
				}
				if i == 1 && saves != 0 {
					t.Errorf("Law 1 (Idempotence): the second reconcile wrote state.json %d times", saves)
				}
				rec := m.env.state(t).Projections[m.key]
				data, err := os.ReadFile(filepath.Join(m.moved, "SKILL.md"))
				if err != nil || string(data) != c.want {
					t.Errorf("run %d: the disk holds %q, %v, want %q", i, data, err, c.want)
				}
				if c.outcome == OutcomeConflict {
					if rec.Status != ProjectionConflict || rec.Pending == nil {
						t.Errorf("run %d: record = %+v, want a conflict that keeps both records", i, rec)
					}
					continue
				}
				if rec.Status != ProjectionOK || rec.Pending != nil || rec.TargetPath != c.path(m) {
					t.Errorf("run %d: record = %+v, want an ok record at %s", i, rec, c.path(m))
				}
			}
		})
	}
}

func TestReconcile_APendingAtTheRecordsPlaceMovesOnToAThirdPlace(t *testing.T) {
	m := startLockedMove(t, true)
	if !canMakeSymlinks(m.env.home) {
		t.Skip("this account cannot make symbolic links")
	}
	*m.locked = false
	mergeInto(t, filepath.Dir(m.old), filepath.Dir(m.moved))
	third := filepath.Join(m.env.home, "third")
	cfg := m.env.config(t)
	tc := cfg.Targets[m.target]
	tc.OverrideSkillsDir = third
	cfg.Targets[m.target] = tc
	if err := NewConfigStore(m.env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	rep, err := m.env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
	}
	if data, err := os.ReadFile(filepath.Join(third, "demo", "SKILL.md")); err != nil || string(data) != "B" {
		t.Errorf("the third place holds %q, %v", data, err)
	}
	if _, err := os.Lstat(m.moved); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the copy apm-go made at %s is still there after the move: %v", m.moved, err)
	}
	rec := m.env.state(t).Projections[m.key]
	if rec.Status != ProjectionOK || rec.Pending != nil || rec.TargetPath != filepath.Join(third, "demo") {
		t.Errorf("record = %+v", rec)
	}
}

func TestDoctor_LeavesAStagingDirectoryInsideTheStore(t *testing.T) {
	env := newSvcEnv(t, true)
	if !canMakeSymlinks(env.home) {
		t.Skip("this account cannot make symbolic links")
	}
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	rev := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude).Skills[0].Rev
	old := env.target(projector.TargetClaude, "demo")
	stage := filepath.Join(env.svc.Paths.ObjectDir("demo", rev), "sub", projector.StagePrefix+"123")
	writeTree(t, stage, map[string]string{projector.StageMarker: projector.StageContents})
	moveClaude(t, env, filepath.Join(old, "sub"))
	before := homeSnapshot(env.svc.Paths.ObjectDir("demo", rev))
	rep, err := env.svc.Doctor(true)
	if err != nil {
		t.Fatal(err)
	}
	if got := homeSnapshot(env.svc.Paths.ObjectDir("demo", rev)); !maps.Equal(got, before) {
		t.Errorf("Law 4 (Immutable Upgrade & Rollback): doctor --fix changed the object:\nbefore %v\nafter  %v", before, got)
	}
	if want := filepath.Join(old, "sub", projector.StagePrefix+"123"); !slices.Contains(rep.Unowned, want) || slices.Contains(rep.Leftovers, want) {
		t.Errorf("leftovers = %v, unowned = %v, want %s unowned", rep.Leftovers, rep.Unowned, want)
	}
}
