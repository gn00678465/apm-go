package globalskill

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func lockSkillFile(t *testing.T, dir string) func() {
	t.Helper()
	release, err := holdUnreadable(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	done := false
	t.Cleanup(func() {
		if !done {
			release()
		}
	})
	return func() {
		done = true
		if err := release(); err != nil {
			t.Fatal(err)
		}
	}
}

func reconcileClean(t *testing.T, e svcEnv, times int) {
	t.Helper()
	for i := 1; i <= times; i++ {
		rep, err := e.svc.Reconcile(Scope{}, false)
		if err != nil || len(rep.Problems()) != 0 {
			t.Fatalf("reconcile %d after the fault = %+v, %v", i, rep.Results, err)
		}
	}
}

func TestRegression_A2R1_AnEntryThatCannotBeReadKeepsItsRecords(t *testing.T) {
	for _, op := range []string{"disable", "uninstall", "move", "pending", "doctor"} {
		t.Run(op, func(t *testing.T) {
			target := projector.TargetAntigravity
			key := ProjectionKey{Target: target, Skill: "demo"}
			var e svcEnv
			var dir, old string
			if op == "pending" {
				m := startLockedMove(t, true)
				*m.locked = false
				e, dir, old = m.env, m.moved, m.old
			} else {
				e = newSvcEnv(t, false)
				a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
				e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
				dir = e.target(target, "demo")
				old = dir
			}
			switch op {
			case "move":
				setOverride(t, e, target, filepath.Join(e.home, "other"))
			case "doctor":
				cfg := e.config(t)
				tc := cfg.Targets[target]
				tc.Skills = nil
				cfg.Targets[target] = tc
				if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
					t.Fatal(err)
				}
			}
			before := e.state(t).Projections[key]
			release := lockSkillFile(t, dir)
			var results []ProjectionResult
			var err error
			switch op {
			case "disable":
				var res DisableResult
				res, err = e.svc.Disable("demo", []projector.TargetKey{target})
				results = res.Reconcile.Results
			case "uninstall":
				var res UninstallResult
				res, err = e.svc.Uninstall("demo", false)
				results = res.Reconcile.Results
			case "doctor":
				var rep DoctorReport
				rep, err = e.svc.Doctor(true)
				if rep.Fixed != nil {
					results = rep.Fixed.Results
				}
			default:
				var rep ReconcileReport
				rep, err = e.svc.Reconcile(Scope{}, false)
				results = rep.Results
			}
			if err != nil {
				t.Fatalf("%s while the content cannot be read: %v", op, err)
			}
			if !slices.ContainsFunc(results, func(r ProjectionResult) bool {
				var unreadable *projector.UnreadableError
				return r.Key == key && r.Outcome == OutcomeFailed && errors.As(r.Err, &unreadable)
			}) {
				t.Errorf("%s results = %+v, want %s failed on the unreadable content", op, results, key)
			}
			rec, ok := e.state(t).Projections[key]
			if !ok || rec.Status != ProjectionError || rec.TargetPath != before.TargetPath || (before.Pending == nil) != (rec.Pending == nil) && op != "move" {
				t.Errorf("record after %s = %+v (kept %v), want the record of before %+v marked error", op, rec, ok, before)
			}
			if op == "move" && (rec.Pending == nil || rec.Pending.TargetPath != filepath.Join(e.home, "other", "demo")) {
				t.Errorf("record after the move = %+v, want the new place as its pending", rec)
			}
			release()
			if op == "doctor" {
				for i := 1; i <= 2; i++ {
					rep, err := e.svc.Doctor(true)
					if err != nil || rep.Fixed != nil && len(rep.Fixed.Problems()) != 0 {
						t.Fatalf("doctor --fix %d after the fault = %+v, %v", i, rep.Fixed, err)
					}
				}
			} else {
				reconcileClean(t, e, 2)
			}
			switch op {
			case "pending":
				if got := readSkill(t, dir); got != "B" {
					t.Errorf("the moved place holds %q", got)
				}
				assertAbsent(t, old)
			case "move":
				if got := readSkill(t, filepath.Join(e.home, "other", "demo")); got != "A" {
					t.Errorf("the new place holds %q", got)
				}
				assertAbsent(t, old)
			default:
				assertAbsent(t, old)
				if _, ok := e.state(t).Projections[key]; ok {
					t.Errorf("%s left a record once the content could be read", op)
				}
			}
		})
	}
}

func TestRegression_A2R1_ACommitThatFailsBeforeTheSwapWritesNothing(t *testing.T) {
	for _, move := range []bool{true, false} {
		name := map[bool]string{true: "move", false: "upgrade"}[move]
		t.Run(name, func(t *testing.T) {
			e := newSvcEnv(t, false)
			target := projector.TargetAntigravity
			key := ProjectionKey{Target: target, Skill: "demo"}
			a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
			dst, want := e.target(target, "demo"), "A"
			if move {
				dst = filepath.Join(e.home, "other", "demo")
				setOverride(t, e, target, filepath.Dir(dst))
			} else {
				want = "B"
				writeTree(t, a, map[string]string{"SKILL.md": "B"})
				e.fail[target] = errors.New("busy")
				if _, err := e.svc.Upgrade(UpgradeRequest{All: true}); err != nil {
					t.Fatal(err)
				}
				delete(e.fail, target)
			}
			fault := errors.New("state save failed")
			err := e.svc.locked(func(ss *session) error {
				r, err := ss.reconciler()
				if err != nil {
					return err
				}
				r.Commit = func(State) error { return fault }
				_, _, err = r.Apply(ss.cfg, ss.st, Scope{}, false)
				return err
			})
			if !errors.Is(err, fault) {
				t.Fatalf("Apply with a failing commit = %v", err)
			}
			if move {
				assertAbsent(t, dst)
			} else if got := readSkill(t, dst); got != "A" {
				t.Errorf("the copy holds %q after the failed commit, want A untouched", got)
			}
			if rec := e.state(t).Projections[key]; rec.Pending != nil {
				t.Errorf("state.json records %+v after the failed commit", rec)
			}
			reconcileClean(t, e, 2)
			if got := readSkill(t, dst); got != want {
				t.Errorf("%s holds %q, want %q", dst, got, want)
			}
		})
	}
}

func TestRegression_A2R1_ACommitThatFailsAfterTheSwapIsResumed(t *testing.T) {
	for _, op := range []string{"move", "install", "upgrade"} {
		for _, edited := range []bool{false, true} {
			name := op
			if edited {
				name += "/the user edits it before the retry"
			}
			t.Run(name, func(t *testing.T) {
				e := newSvcEnv(t, false)
				target := projector.TargetAntigravity
				key := ProjectionKey{Target: target, Skill: "demo"}
				a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
				dst, want := e.target(target, "demo"), "A"
				switch op {
				case "move":
					e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
					dst = filepath.Join(e.home, "other", "demo")
					setOverride(t, e, target, filepath.Dir(dst))
				case "upgrade":
					e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
					writeTree(t, a, map[string]string{"SKILL.md": "B"})
					want = "B"
				}
				commits := 0
				e.svc.commitFault = func() error {
					commits++
					if commits == 2 {
						return errors.New("state save failed")
					}
					return nil
				}
				var err error
				switch op {
				case "move":
					_, err = e.svc.Reconcile(Scope{}, false)
				case "install":
					_, err = e.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: a}, Name: "demo", Targets: []projector.TargetKey{target}})
				case "upgrade":
					_, err = e.svc.Upgrade(UpgradeRequest{All: true})
				}
				e.svc.commitFault = nil
				if err == nil || commits != 2 {
					t.Fatalf("%s with the second commit failing = %v after %d commits", op, err, commits)
				}
				if got := readSkill(t, dst); got != want {
					t.Fatalf("%s holds %q after the swap, want %q", dst, got, want)
				}
				if !edited {
					reconcileClean(t, e, 2)
					if got := readSkill(t, dst); got != want {
						t.Errorf("%s holds %q, want %q", dst, got, want)
					}
					if rec := e.state(t).Projections[key]; rec.Status != ProjectionOK || rec.Pending != nil || rec.TargetPath != dst {
						t.Errorf("record = %+v", rec)
					}
					return
				}
				writeTree(t, dst, map[string]string{"SKILL.md": "user"})
				for i := 1; i <= 2; i++ {
					rep, err := e.svc.Reconcile(Scope{}, false)
					if err != nil {
						t.Fatal(err)
					}
					if !slices.ContainsFunc(rep.Results, func(r ProjectionResult) bool { return r.Key == key && r.Outcome == OutcomeConflict }) {
						t.Errorf("retry %d = %+v, want a conflict on the edited entry", i, rep.Results)
					}
				}
				if got := readSkill(t, dst); got != "user" {
					t.Errorf("Law 3 (No-Clobber Safety): the retry overwrote the user's edit: %q", got)
				}
			})
		}
	}
}

func TestRegression_A2R1_DoctorSavesWhatItDiscoveredBeforeItCleans(t *testing.T) {
	for _, saveFails := range []bool{true, false} {
		t.Run(map[bool]string{true: "the save fails", false: "nothing new"}[saveFails], func(t *testing.T) {
			e := newSvcEnv(t, false)
			target := projector.TargetAntigravity
			a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
			dir := filepath.Dir(e.target(target, "demo"))
			stage := filepath.Join(dir, projector.StagePrefix+"123")
			writeTree(t, stage, map[string]string{projector.StageMarker: projector.StageContents})
			if saveFails {
				writeTree(t, filepath.Join(dir, "extra"), map[string]string{"SKILL.md": "E"})
				release := blockStateSave(t, e)
				rep, err := e.svc.Doctor(true)
				release()
				if err == nil {
					t.Fatal("Doctor --fix with state.json blocked = nil error")
				}
				if len(rep.Cleaned) != 0 {
					t.Errorf("doctor cleaned %v before the discovery was saved", rep.Cleaned)
				}
				if _, err := os.Stat(stage); err != nil {
					t.Errorf("the staging directory is gone after a failed save: %v", err)
				}
				if n := len(e.state(t).Discovered); n != 0 {
					t.Errorf("state.json holds %d discovered entries after the failed save", n)
				}
			}
			rep, err := e.svc.Doctor(true)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Cleaned) != 1 {
				t.Errorf("doctor cleaned %v, want the staging directory", rep.Cleaned)
			}
			assertAbsent(t, stage)
			if want := map[bool]int{true: 1, false: 0}[saveFails]; len(e.state(t).Discovered) != want {
				t.Errorf("state.json discovered %+v, want %d entries", e.state(t).Discovered, want)
			}
		})
	}
}

func dropSourceHash(t *testing.T, e svcEnv, key ProjectionKey, pending bool) {
	t.Helper()
	data, err := os.ReadFile(e.svc.Paths.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	rec := doc["projections"].(map[string]any)[keyText(t, key)].(map[string]any)
	if pending {
		rec = rec["pending"].(map[string]any)
	}
	if _, ok := rec["source_hash"]; !ok {
		t.Fatalf("%s has no source_hash to drop", key)
	}
	delete(rec, "source_hash")
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.svc.Paths.StateFile(), out, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestRegression_A2R1_ACopyWithoutItsHashIsLeftAloneAndTheRestWorks(t *testing.T) {
	e := newSvcEnv(t, false)
	target := projector.TargetAntigravity
	bad := ProjectionKey{Target: target, Skill: "demo"}
	good := ProjectionKey{Target: target, Skill: "keep"}
	a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
	k := e.skillDir(t, "k", map[string]string{"SKILL.md": "K1"})
	e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
	e.install(t, Source{Type: SourceLocalCopy, Ref: k}, "keep", target)
	dropSourceHash(t, e, bad, false)
	st, err := NewStateStore(e.svc.Paths).Load()
	if err != nil {
		t.Fatalf("Load of a state.json with one copy that lacks its source_hash = %v", err)
	}
	if rec := st.Projections[bad]; !rec.degraded() || rec.SourceHash != "" {
		t.Errorf("the record without its hash loads as %+v, want it marked unproven", rec)
	}
	if rec := st.Projections[good]; rec.Status != ProjectionOK || rec.SourceHash == "" {
		t.Errorf("the other record loads as %+v", rec)
	}
	dir := e.target(target, "demo")
	before := homeSnapshot(dir)
	writeTree(t, k, map[string]string{"SKILL.md": "K2"})
	up, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"keep"}})
	if err != nil || len(up.Skills) != 1 || len(up.Skills[0].Reconcile.Problems()) != 0 {
		t.Fatalf("upgrade of the other skill = %+v, %v", up, err)
	}
	if got := readSkill(t, e.target(target, "keep")); got != "K2" {
		t.Errorf("the other skill holds %q after its upgrade", got)
	}
	writeTree(t, a, map[string]string{"SKILL.md": "A2"})
	if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}}); err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Disable("demo", []projector.TargetKey{target})
	rep := res.Reconcile
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(rep.Results, func(r ProjectionResult) bool { return r.Key == bad && errors.Is(r.Err, errUnproven) }) {
		t.Errorf("disable results = %+v, want the unproven record refused", rep.Results)
	}
	if _, err := e.svc.Disable("keep", []projector.TargetKey{target}); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, e.target(target, "keep"))
	if after := homeSnapshot(dir); !mapsEqual(before, after) {
		t.Errorf("Law 3 (No-Clobber Safety): the copy without its hash changed with no --force: %v -> %v", before, after)
	}
	data, err := os.ReadFile(e.svc.Paths.StateFile())
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Projections map[string]map[string]any `json:"projections"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	saved := doc.Projections[keyText(t, bad)]
	if _, has := saved["source_hash"]; has || saved["status"] != string(ProjectionConflict) || saved["last_error"] != unprovenText {
		t.Errorf("state.json holds %v for the record without its hash, want it kept as it was and marked", saved)
	}
	dr, err := e.svc.Doctor(false)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(dr.Findings, func(f Finding) bool { return f.Kind == FindingUnprovenCopy && f.Key == bad }) {
		t.Errorf("doctor findings = %+v, want %s reported", dr.Findings, FindingUnprovenCopy)
	}
	made := e.state(t)
	made.Projections[good] = SkillProjection{SkillID: "keep", Target: target, TargetPath: e.target(target, "keep"), SourcePath: a, Mode: projector.ModeCopy, Status: ProjectionOK}
	if err := NewStateStore(e.svc.Paths).Save(made); err == nil {
		t.Error("Save accepted a copy record the program made without its source_hash")
	}
	if _, err := e.svc.Uninstall("demo", true); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, dir)
	if _, ok := e.state(t).Projections[bad]; ok {
		t.Error("uninstall --force kept the record without its hash")
	}
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func TestRegression_A2R1_ARegistryVersionPicksTheHighestMatch(t *testing.T) {
	reg := newFakeRegistry(t)
	for _, v := range []string{"1.0.0", "1.2.0", "1.10.1", "2.0.0"} {
		reg.publish(t, v, map[string]string{"SKILL.md": "v" + v + "\n"})
	}
	for _, tt := range []struct{ version, want string }{{"", "2.0.0"}, {"1.2.0", "1.2.0"}, {"^1.0.0", "1.10.1"}, {"~1.2", "1.2.0"}, {">=1.2.0 <2.0.0", "1.10.1"}} {
		t.Run("version "+tt.version, func(t *testing.T) {
			e := newSvcEnv(t, true)
			src := Source{Type: SourceRegistry, Ref: reg.ref(), Version: tt.version}
			res := e.install(t, src, "demo", projector.TargetClaude)
			if got := readTree(t, e.svc.Paths.ObjectDir("demo", res.Skills[0].Rev))["SKILL.md"]; got != "v"+tt.want+"\n" {
				t.Errorf("install fetched %q, want v%s", got, tt.want)
			}
			if got := e.config(t).Skills["demo"].Source.Version; got != tt.version {
				t.Errorf("config.yaml records version %q", got)
			}
			up, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}, Check: true})
			if err != nil || up.Skills[0].Remote != tt.want || up.Skills[0].UpdateStatus != UpdateUpToDate {
				t.Errorf("upgrade --check = %+v, %v, want %s up to date", up.Skills, err, tt.want)
			}
		})
	}
	t.Run("no version matches", func(t *testing.T) {
		e := newSvcEnv(t, true)
		_, err := e.svc.Install(InstallRequest{Source: Source{Type: SourceRegistry, Ref: reg.ref(), Version: "^3.0.0"}, Name: "demo", Targets: []projector.TargetKey{projector.TargetClaude}})
		var unmatched *NoMatchingVersionError
		if !errors.As(err, &unmatched) {
			t.Fatalf("install of ^3.0.0 = %v", err)
		}
		if _, err := os.Stat(e.svc.Paths.StateFile()); !os.IsNotExist(err) {
			t.Errorf("the failed install wrote state.json: %v", err)
		}
		if _, err := os.Stat(e.svc.Paths.ConfigFile()); !os.IsNotExist(err) {
			t.Errorf("the failed install wrote config.yaml: %v", err)
		}
		e.install(t, Source{Type: SourceRegistry, Ref: reg.ref(), Version: "^1.0.0"}, "demo", projector.TargetClaude)
		cfg := e.config(t)
		sc := cfg.Skills["demo"]
		sc.Source.Version = "^3.0.0"
		cfg.Skills["demo"] = sc
		if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
			t.Fatal(err)
		}
		before := homeSnapshot(e.home)
		for _, check := range []bool{false, true} {
			if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}, Check: check}); !errors.As(err, &unmatched) {
				t.Errorf("upgrade (check %v) with no matching version = %v", check, err)
			}
		}
		if after := homeSnapshot(e.home); !mapsEqual(before, after) {
			t.Errorf("an upgrade with no matching version changed the home: %v", diffKeys(before, after))
		}
	})
	t.Run("a version on another source", func(t *testing.T) {
		e := newSvcEnv(t, true)
		src := e.skillDir(t, "demo", map[string]string{"SKILL.md": "x"})
		cfg := Config{Skills: map[SkillID]SkillConfig{"demo": {Kind: KindSkill, Name: "demo", Enabled: true, Source: Source{Type: SourceLocalCopy, Ref: src, Version: "1.0.0"}}}, Targets: map[projector.TargetKey]TargetConfig{}}
		err := NewConfigStore(e.svc.Paths).Save(cfg)
		if err == nil {
			t.Fatal("Save accepted a version on a local-copy source")
		}
		if _, err := e.svc.Install(InstallRequest{Source: Source{Type: SourceGit, Ref: src, Version: "1.0.0"}, Name: "demo", Targets: []projector.TargetKey{projector.TargetClaude}}); err == nil {
			t.Error("Install accepted a version on a git source")
		}
		if _, err := os.Stat(e.svc.Paths.ConfigFile()); !os.IsNotExist(err) {
			t.Errorf("the refused install wrote config.yaml: %v", err)
		}
	})
}

func diffKeys(a, b map[string]string) []string {
	var out []string
	for _, k := range unionKeys(a, b) {
		if a[k] != b[k] {
			out = append(out, k)
		}
	}
	return out
}

func TestRegression_A2R1_AStateFileThatCannotBeWrittenStopsBeforeTheSwap(t *testing.T) {
	for _, op := range []string{"move", "install"} {
		t.Run(op, func(t *testing.T) {
			e := newSvcEnv(t, false)
			target := projector.TargetAntigravity
			a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
			dst := e.target(target, "demo")
			if op == "move" {
				dst = filepath.Join(e.home, "other", "demo")
				setOverride(t, e, target, filepath.Dir(dst))
			} else if _, err := e.svc.Disable("demo", []projector.TargetKey{target}); err != nil {
				t.Fatal(err)
			}
			release := failStateCommits(t, &e)
			var err error
			if op == "move" {
				_, err = e.svc.Reconcile(Scope{}, false)
			} else {
				_, err = e.svc.Enable("demo", []projector.TargetKey{target}, false)
			}
			release()
			if err == nil {
				t.Fatal("the state write was not blocked")
			}
			assertAbsent(t, dst)
			reconcileClean(t, e, 2)
			if got := readSkill(t, dst); got != "A" {
				t.Errorf("%s holds %q", dst, got)
			}
		})
	}
}
