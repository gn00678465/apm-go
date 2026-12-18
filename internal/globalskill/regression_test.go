package globalskill

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func setOverride(t *testing.T, env svcEnv, target projector.TargetKey, dir string) {
	t.Helper()
	cfg := env.config(t)
	tc := cfg.Targets[target]
	tc.OverrideSkillsDir = dir
	cfg.Targets[target] = tc
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
}

func readSkill(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		return "unreadable: " + err.Error()
	}
	return string(data)
}

func assertAbsent(t *testing.T, p string) {
	t.Helper()
	if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s exists: %v", p, err)
	}
}

func TestRegression_R1_ReinstallFromAnotherSourceAfterAFailedUninstall(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	env.fail[projector.TargetClaude] = errors.New("injected: busy")
	u, err := env.svc.Uninstall("demo", false)
	if err != nil || len(u.Reconcile.Problems()) != 1 {
		t.Fatalf("Uninstall = %+v, %v", u, err)
	}
	delete(env.fail, projector.TargetClaude)
	if _, err := env.svc.Doctor(true); err != nil {
		t.Fatal(err)
	}
	if _, err := env.svc.GC(0, false); err != nil {
		t.Fatal(err)
	}
	r := env.install(t, Source{Type: SourceLocalCopy, Ref: b}, "demo", projector.TargetClaude)
	if got := readSkill(t, env.target(projector.TargetClaude, "demo")); got != "B" || !r.Skills[0].Fetched {
		t.Errorf("the reinstall from b deployed %q (fetched %v), want B", got, r.Skills[0].Fetched)
	}
}

func TestRegression_R1_AMoveOntoAUserDirectoryKeepsTheOldProjection(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	old := env.target(projector.TargetClaude, "demo")
	other := filepath.Join(env.home, "other")
	setOverride(t, env, projector.TargetClaude, other)
	writeTree(t, filepath.Join(other, "demo"), map[string]string{"SKILL.md": "mine"})
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if p := rep.Problems(); len(p) != 1 || p[0].Outcome != OutcomeConflict {
		t.Errorf("problems = %+v, want one conflict", p)
	}
	rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
	if rec.TargetPath != old || rec.Status != ProjectionConflict || rec.LastError == nil || rec.Pending != nil {
		t.Errorf("record = %+v, want the old place kept as a conflict", rec)
	}
	if got := readSkill(t, old); got != "A" {
		t.Errorf("the old projection holds %q", got)
	}
	if got := readSkill(t, filepath.Join(other, "demo")); got != "mine" {
		t.Errorf("Law 3 (No-Clobber Safety): the user's directory holds %q", got)
	}
}

func TestRegression_R2_AnAliasOfTheSkillsDirectoryIsNoMove(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			env := newSvcEnv(t, true)
			a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
			old := env.target(projector.TargetClaude, "demo")
			alias := filepath.Join(env.home, "alias")
			link(t, filepath.Dir(old), alias)
			setOverride(t, env, projector.TargetClaude, alias)
			rep, err := env.svc.Reconcile(Scope{}, false)
			if err != nil || len(rep.Problems()) != 0 {
				t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
			}
			rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
			if rec.TargetPath != filepath.Join(alias, "demo") || rec.Status != ProjectionOK || rec.Pending != nil {
				t.Errorf("record = %+v", rec)
			}
			if got := readSkill(t, rec.TargetPath); got != "A" {
				t.Errorf("Law 1 (Idempotence): the recorded place holds %q", got)
			}
			if got := readSkill(t, old); got != "A" {
				t.Errorf("the projection was removed through its other name: %q", got)
			}
		})
	}
}

func TestRegression_R2_ANewPlaceBelowTheOldLinkIsRefused(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	rev := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude).Skills[0].Rev
	old := env.target(projector.TargetClaude, "demo")
	setOverride(t, env, projector.TargetClaude, filepath.Join(old, "sub"))
	rep, err := env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 1 {
		t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
	}
	rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
	if rec.TargetPath != old || rec.Status == ProjectionOK || rec.Pending != nil {
		t.Errorf("record = %+v, want the old place kept with an error", rec)
	}
	if got := readSkill(t, old); got != "A" {
		t.Errorf("the old projection holds %q", got)
	}
	assertAbsent(t, filepath.Join(env.svc.Paths.ObjectDir("demo", rev), "sub"))
}

func TestRegression_R2_InstallOfTheConfiguredSourceFetchesIt(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	cfg := env.config(t)
	sk := cfg.Skills["demo"]
	sk.Source.Ref = b
	cfg.Skills["demo"] = sk
	if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	r := env.install(t, sk.Source, "demo", projector.TargetClaude)
	if !r.Skills[0].Fetched {
		t.Error("install of the configured source b reused the object of a")
	}
	if got := readSkill(t, env.target(projector.TargetClaude, "demo")); got != "B" {
		t.Errorf("the projection holds %q, want B", got)
	}
	if st := env.state(t).Skills["demo"]; st.SourceRef != b {
		t.Errorf("the ledger records the source %q, want %q", st.SourceRef, b)
	}
}

func TestRegression_R2_AMoveWhoseRemovalFailsConverges(t *testing.T) {
	for name, upgrade := range map[string]bool{"move": false, "upgrade-and-move": true} {
		t.Run(name, func(t *testing.T) {
			m := startLockedMove(t, upgrade)
			want := map[bool]string{false: "A", true: "B"}[upgrade]
			*m.locked = false
			for i := range 2 {
				rep, err := m.env.svc.Reconcile(Scope{}, false)
				if err != nil || len(rep.Problems()) != 0 {
					t.Fatalf("run %d = %+v, %v", i, rep.Results, err)
				}
			}
			rec := m.env.state(t).Projections[m.key]
			if rec.TargetPath != m.moved || rec.Status != ProjectionOK || rec.Pending != nil {
				t.Errorf("record = %+v", rec)
			}
			if got := readSkill(t, m.moved); got != want {
				t.Errorf("the new place holds %q, want %q", got, want)
			}
			assertAbsent(t, m.old)
		})
	}
}

func TestRegression_R3_ANewSkillsDirectoryBelowAProjectionWritesNoObject(t *testing.T) {
	for _, then := range []string{"upgrade", "rollback", "reinstall-other-source", "enable", "move"} {
		t.Run(then, func(t *testing.T) {
			env := newSvcEnv(t, true)
			a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
			env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
			writeTree(t, a, map[string]string{"SKILL.md": "A2"})
			if _, err := env.svc.Upgrade(UpgradeRequest{All: true}); err != nil {
				t.Fatal(err)
			}
			old := env.target(projector.TargetClaude, "demo")
			objects := homeSnapshot(env.svc.Paths.ObjectsDir())
			setOverride(t, env, projector.TargetClaude, filepath.Join(old, "sub"))
			var err error
			switch then {
			case "upgrade":
				writeTree(t, a, map[string]string{"SKILL.md": "A3"})
				_, err = env.svc.Upgrade(UpgradeRequest{All: true})
				objects = homeSnapshot(env.svc.Paths.ObjectsDir())
			case "rollback":
				_, err = env.svc.Rollback("demo", "")
			case "reinstall-other-source":
				cfg := env.config(t)
				sk := cfg.Skills["demo"]
				sk.Source.Ref = b
				cfg.Skills["demo"] = sk
				if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
					t.Fatal(err)
				}
				_, err = env.svc.Install(InstallRequest{Source: sk.Source, Name: "demo", Targets: []projector.TargetKey{projector.TargetClaude}})
				objects = homeSnapshot(env.svc.Paths.ObjectsDir())
			case "enable":
				_, err = env.svc.Enable("demo", []projector.TargetKey{projector.TargetClaude}, false)
			case "move":
				_, err = env.svc.Reconcile(Scope{}, false)
			}
			if err != nil {
				t.Fatal(err)
			}
			for p, fp := range objects {
				if got := homeSnapshot(env.svc.Paths.ObjectsDir())[p]; got != fp {
					t.Errorf("Law 4 (Immutable Upgrade & Rollback): %s changed: %q -> %q", p, fp, got)
				}
			}
			for p := range homeSnapshot(env.svc.Paths.ObjectsDir()) {
				if strings.Contains(filepath.ToSlash(p), "/sub") {
					t.Errorf("Law 4 (Immutable Upgrade & Rollback): %s was written into an object", p)
				}
			}
			rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
			if rec.TargetPath != old || rec.Status == ProjectionOK {
				t.Errorf("record = %+v, want the old place kept with an error", rec)
			}
		})
	}
}

func TestRegression_R3_APendingMergedWithTheRecordIsDecidedByTheDisk(t *testing.T) {
	m := startLockedMove(t, true)
	*m.locked = false
	if err := os.Rename(filepath.Dir(m.old), filepath.Join(m.env.home, "saved")); err != nil {
		t.Fatal(err)
	}
	symlink(t, filepath.Dir(m.moved), filepath.Dir(m.old))
	for i := range 2 {
		rep, err := m.env.svc.Reconcile(Scope{}, false)
		if err != nil || len(rep.Problems()) != 0 {
			t.Fatalf("run %d = %+v, %v", i, rep.Results, err)
		}
		rec := m.env.state(t).Projections[m.key]
		if rec.Status != ProjectionOK || rec.Pending != nil {
			t.Errorf("run %d: record = %+v", i, rec)
		}
		if got := readSkill(t, m.moved); got != "B" {
			t.Errorf("run %d: the place holds %q, want B", i, got)
		}
	}
	third := filepath.Join(m.env.home, "third")
	setOverride(t, m.env, m.target, third)
	rep, err := m.env.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("the move to a third place = %+v, %v", rep.Results, err)
	}
	if got := readSkill(t, filepath.Join(third, "demo")); got != "B" {
		t.Errorf("the third place holds %q", got)
	}
}

func TestRegression_R3_APendingCopyWithoutAHashIsRefusedBySaveAndMarkedByLoad(t *testing.T) {
	m := startLockedMove(t, true)
	st := m.env.state(t)
	rec := st.Projections[m.key]
	pending := *rec.Pending
	pending.SourceHash = ""
	rec.Pending = &pending
	st.Projections[m.key] = rec
	before, err := os.ReadFile(m.env.svc.Paths.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewStateStore(m.env.svc.Paths).Save(st); err == nil {
		t.Fatal("Save accepted a pending copy with no source_hash")
	}
	if after, _ := os.ReadFile(m.env.svc.Paths.StateFile()); string(after) != string(before) {
		t.Error("the refused Save changed state.json")
	}
	var doc map[string]any
	if err := json.Unmarshal(before, &doc); err != nil {
		t.Fatal(err)
	}
	pend := doc["projections"].(map[string]any)[keyText(t, m.key)].(map[string]any)["pending"].(map[string]any)
	delete(pend, "source_hash")
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.env.svc.Paths.StateFile(), data, 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := NewStateStore(m.env.svc.Paths).Load()
	if err != nil {
		t.Fatalf("Load = %v, want the record marked and the rest loaded", err)
	}
	if rec := got.Projections[m.key]; !rec.degraded() || rec.Pending == nil || rec.Pending.SourceHash != "" {
		t.Errorf("Load gives %+v, want the pending kept without its hash and the record marked unproven", rec)
	}
	if err := NewStateStore(m.env.svc.Paths).Save(got); err != nil {
		t.Errorf("Save of the record Load marked = %v", err)
	}
}

func TestRegression_R3_PendingCleanup(t *testing.T) {
	for _, kind := range []string{"third", "disable", "old-edited", "new-edited-disable"} {
		t.Run(kind, func(t *testing.T) {
			m := startLockedMove(t, true)
			third := filepath.Join(m.env.home, "third")
			if kind == "third" {
				setOverride(t, m.env, m.target, third)
			}
			if kind == "old-edited" {
				writeTree(t, m.old, map[string]string{"SKILL.md": "mine"})
			}
			if kind == "new-edited-disable" {
				writeTree(t, m.moved, map[string]string{"SKILL.md": "mine"})
			}
			if kind == "third" || kind == "disable" {
				var rep ReconcileReport
				var err error
				if kind == "disable" {
					var res DisableResult
					res, err = m.env.svc.Disable("demo", []projector.TargetKey{m.target})
					rep = res.Reconcile
				} else {
					rep, err = m.env.svc.Reconcile(Scope{}, false)
				}
				if err != nil || len(rep.Problems()) != 1 || m.env.state(t).Projections[m.key].Pending == nil {
					t.Fatalf("while the removal fails: %+v, %v, pending %v", rep.Results, err, m.env.state(t).Projections[m.key].Pending)
				}
			}
			*m.locked = false
			var rep ReconcileReport
			var err error
			if kind == "new-edited-disable" {
				var res DisableResult
				res, err = m.env.svc.Disable("demo", []projector.TargetKey{m.target})
				rep = res.Reconcile
			} else {
				rep, err = m.env.svc.Reconcile(Scope{}, false)
			}
			if err != nil || len(rep.Problems()) != 0 {
				t.Fatalf("after the fault: %+v, %v", rep.Results, err)
			}
			for _, p := range []string{m.old, m.moved, filepath.Join(third, "demo")} {
				want := ""
				switch {
				case kind == "old-edited" && p == m.old, kind == "new-edited-disable" && p == m.moved:
					want = "mine"
				case kind == "third" && p != m.old && p != m.moved, kind == "old-edited" && p == m.moved:
					want = "B"
				}
				if want == "" {
					assertAbsent(t, p)
				} else if got := readSkill(t, p); got != want {
					t.Errorf("%s holds %q, want %q", p, got, want)
				}
			}
		})
	}
}

func TestRegression_R3_ALedgerWithoutItsSourceIsFetchedOnce(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	src := Source{Type: SourceLocalCopy, Ref: a}
	env.install(t, src, "demo", projector.TargetClaude)
	st := env.state(t)
	sk := st.Skills["demo"]
	sk.SourceType, sk.SourceRef = "", ""
	st.Skills["demo"] = sk
	if err := NewStateStore(env.svc.Paths).Save(st); err != nil {
		t.Fatal(err)
	}
	for i, want := range []bool{true, false} {
		if r := env.install(t, src, "demo", projector.TargetClaude); r.Skills[0].Fetched != want {
			t.Errorf("install %d fetched %v, want %v", i, r.Skills[0].Fetched, want)
		}
	}
}

type removeHook struct {
	Projector
	before func()
}

func (p removeHook) Remove(req projector.Request) (projector.Result, error) {
	p.before()
	return p.Projector.Remove(req)
}

func TestRegression_R3_AMovePersistsThePendingBeforeItRemoves(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	setOverride(t, env, projector.TargetClaude, filepath.Join(env.home, "other"))
	called := false
	env.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		return removeHook{projector.NewDriver(reg, func() bool { return true }), func() {
			called = true
			if rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]; rec.Pending == nil {
				t.Error("state.json holds no pending entry when the old place is removed")
			}
		}}
	}
	if _, err := env.svc.Reconcile(Scope{}, false); err != nil || !called {
		t.Fatalf("Reconcile = %v, Remove called %v", err, called)
	}
}

func TestRegression_R4_AMoveThroughAnAliasIntoALocalLinkSourceWritesNothingThere(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, form := range []string{"direct", "alias-of-the-skills-directory", "alias-of-the-entry"} {
			t.Run(kind+"/"+form, func(t *testing.T) {
				env := newSvcEnv(t, true)
				a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
				b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
				target := projector.TargetClaude
				env.install(t, Source{Type: SourceLocalLink, Ref: a}, "demo", target)
				old := env.target(target, "demo")
				base := old
				switch form {
				case "alias-of-the-skills-directory":
					alias := filepath.Join(env.home, "alias")
					link(t, filepath.Dir(old), alias)
					base = filepath.Join(alias, "demo")
				case "alias-of-the-entry":
					base = filepath.Join(env.home, "alias")
					link(t, old, base)
				}
				userBefore := homeSnapshot(a)
				setOverride(t, env, target, filepath.Join(base, "sub"))
				cfg := env.config(t)
				sk := cfg.Skills["demo"]
				sk.Source = Source{Type: SourceLocalCopy, Ref: b}
				cfg.Skills["demo"] = sk
				if err := NewConfigStore(env.svc.Paths).Save(cfg); err != nil {
					t.Fatal(err)
				}
				if _, err := env.svc.Install(InstallRequest{Source: sk.Source, Name: "demo", Targets: []projector.TargetKey{target}}); err != nil {
					t.Fatal(err)
				}
				if got := homeSnapshot(a); !reflect.DeepEqual(got, userBefore) {
					t.Errorf("Law 3 (No-Clobber Safety): the local-link source %s changed:\nbefore %v\nafter  %v", a, userBefore, got)
				}
				rec := env.state(t).Projections[ProjectionKey{Target: target, Skill: "demo"}]
				if rec.TargetPath != old || rec.Status == ProjectionOK || rec.LastError == nil {
					t.Errorf("record = %+v, want the old place kept with an error", rec)
				}
				if got := readSkill(t, old); got != "A" {
					t.Errorf("the old projection reads %q", got)
				}
			})
		}
	}
}

func TestRegression_R4_ASkillsDirectoryBelowThePendingKeepsIt(t *testing.T) {
	for _, edited := range []bool{false, true} {
		t.Run(map[bool]string{false: "pending-untouched", true: "pending-edited"}[edited], func(t *testing.T) {
			m := startLockedMove(t, true)
			*m.locked = false
			if edited {
				writeTree(t, m.moved, map[string]string{"SKILL.md": "mine"})
			}
			before := homeSnapshot(m.moved)
			setOverride(t, m.env, m.target, filepath.Join(m.moved, "sub"))
			rep, err := m.env.svc.Reconcile(Scope{}, false)
			if err != nil || len(rep.Problems()) != 1 {
				t.Fatalf("Reconcile = %+v, %v", rep.Results, err)
			}
			if got := homeSnapshot(m.moved); !reflect.DeepEqual(got, before) {
				t.Errorf("Law 3 (No-Clobber Safety): the pending entry %s changed:\nbefore %v\nafter  %v", m.moved, before, got)
			}
			rec := m.env.state(t).Projections[m.key]
			if rec.Pending == nil || rec.Pending.TargetPath != m.moved || rec.TargetPath != m.old || rec.Status == ProjectionOK {
				t.Errorf("record = %+v, pending %+v, want both places kept", rec, rec.Pending)
			}
			setOverride(t, m.env, m.target, filepath.Dir(m.moved))
			rep, err = m.env.svc.Reconcile(Scope{}, false)
			if err != nil {
				t.Fatal(err)
			}
			rec = m.env.state(t).Projections[m.key]
			if edited {
				if p := rep.Problems(); len(p) != 1 || p[0].Outcome != OutcomeConflict || rec.Pending != nil || rec.TargetPath != m.old {
					t.Errorf("back at the pending place: %+v, record %+v", rep.Results, rec)
				}
				if got := readSkill(t, m.moved); got != "mine" {
					t.Errorf("Law 3 (No-Clobber Safety): the user's copy holds %q", got)
				}
				return
			}
			if len(rep.Problems()) != 0 || rec.TargetPath != m.moved || rec.Pending != nil || rec.Status != ProjectionOK {
				t.Errorf("back at the pending place: %+v, record %+v", rep.Results, rec)
			}
			if got := readSkill(t, m.moved); got != "B" {
				t.Errorf("the pending place holds %q", got)
			}
			assertAbsent(t, m.old)
		})
	}
}

func TestRegression_R4_AnUnrelatedRecordThatLoopsBlocksNoOtherTarget(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) { unrelatedLoop(t, link) })
	}
}

func unrelatedLoop(t *testing.T, link func(t *testing.T, target, link string)) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	b := env.skillDir(t, "b", map[string]string{"SKILL.md": "B"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	prev := filepath.Dir(env.target(projector.TargetClaude, "demo"))
	setOverride(t, env, projector.TargetClaude, filepath.Join(env.home, "new"))
	if err := os.Rename(prev, prev+".saved"); err != nil {
		t.Fatal(err)
	}
	link(t, prev, prev)
	r, err := env.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: b}, Name: "other", Targets: []projector.TargetKey{projector.TargetCodex}})
	if err != nil || len(r.Reconcile.Problems()) != 0 {
		t.Fatalf("install on codex = %+v, %v", r.Reconcile.Results, err)
	}
	codexEntry := env.target(projector.TargetCodex, "other")
	if got := readSkill(t, codexEntry); got != "B" {
		t.Errorf("codex holds %q", got)
	}
	setOverride(t, env, projector.TargetCodex, filepath.Join(env.home, "codex-elsewhere"))
	res, err := env.svc.Disable("other", []projector.TargetKey{projector.TargetCodex})
	rep := res.Reconcile
	if err != nil || len(rep.Problems()) != 0 {
		t.Fatalf("disable on codex, whose record is in its old directory = %+v, %v", rep.Results, err)
	}
	assertAbsent(t, codexEntry)
}

func TestRegression_R4_ADestinationIntoTheStoreIsRefused(t *testing.T) {
	cases := []string{"two-links", "similar-name", "dotdot"}
	if runtime.GOOS == "windows" {
		cases = append(cases, "case")
	}
	for _, c := range cases {
		t.Run(c, func(t *testing.T) {
			env := newSvcEnv(t, true)
			a := env.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			rev := env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude).Skills[0].Rev
			root := env.svc.Paths.Root()
			obj := env.svc.Paths.ObjectDir("demo", rev)
			alias := filepath.Join(env.home, "alias")
			symlink(t, obj, alias)
			alias2 := filepath.Join(env.home, "alias2")
			symlink(t, alias, alias2)
			dir := filepath.Join(alias2, "sub")
			switch c {
			case "similar-name":
				dir = root + "-other"
			case "case":
				dir = filepath.Join(strings.ToUpper(root), "SUB")
			case "dotdot":
				dir = alias2 + string(filepath.Separator) + "child" + string(filepath.Separator) + ".." + string(filepath.Separator) + "sub"
			}
			before := homeSnapshot(root)
			setOverride(t, env, projector.TargetClaude, dir)
			writeTree(t, a, map[string]string{"SKILL.md": "B"})
			if _, err := env.svc.Upgrade(UpgradeRequest{All: true}); err != nil {
				t.Fatal(err)
			}
			rec := env.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
			if (rec.Status == ProjectionOK) != (c == "similar-name") {
				t.Errorf("record = %+v", rec)
			}
			after := homeSnapshot(root)
			for p, fp := range before {
				if strings.Contains(p, "objects") && after[p] != fp {
					t.Errorf("Law 4 (Immutable Upgrade & Rollback): %s changed", p)
				}
			}
			assertAbsent(t, filepath.Join(obj, "sub"))
			assertAbsent(t, filepath.Join(root, "SUB"))
		})
	}
}

func keyText(t *testing.T, k ProjectionKey) string {
	t.Helper()
	b, err := k.MarshalText()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
