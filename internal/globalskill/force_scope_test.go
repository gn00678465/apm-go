package globalskill

import (
	"errors"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

type forceEntry struct {
	run      func(t *testing.T, e svcEnv, force bool) (ReconcileReport, []HeldEntry, error)
	restores bool
}

func forceEntries() map[string]forceEntry {
	group := func(res GroupResult, err error) (ReconcileReport, []HeldEntry, error) {
		return res.Reconcile, res.Held, err
	}
	install := func(res InstallResult, err error) (ReconcileReport, []HeldEntry, error) {
		return res.Reconcile, res.Held, err
	}
	return map[string]forceEntry{
		"EnableGroup": {run: func(t *testing.T, e svcEnv, force bool) (ReconcileReport, []HeldEntry, error) {
			return group(e.svc.EnableGroup("g", on(tClaude), force))
		}},
		"AddGroupSkills": {run: func(t *testing.T, e svcEnv, force bool) (ReconcileReport, []HeldEntry, error) {
			return group(e.svc.AddGroupSkills("g", ids("x"), force))
		}},
		"Install into a group": {run: func(t *testing.T, e svcEnv, force bool) (ReconcileReport, []HeldEntry, error) {
			return install(e.svc.Install(InstallRequest{Source: e.config(t).Skills["x"].Source, Name: "x", Group: "g", Force: force}))
		}},
		"Enable": {restores: true, run: func(t *testing.T, e svcEnv, force bool) (ReconcileReport, []HeldEntry, error) {
			res, err := e.svc.Enable("x", on(tClaude), force)
			return res.Reconcile, res.Held, err
		}},
		"Install": {restores: true, run: func(t *testing.T, e svcEnv, force bool) (ReconcileReport, []HeldEntry, error) {
			return install(e.svc.Install(InstallRequest{Source: e.config(t).Skills["x"].Source, Name: "x", Targets: on(tClaude), Force: force}))
		}},
	}
}

func exclude(c *Config) {
	tc := c.Targets[tClaude]
	tc.Exclude = ids("x")
	c.Targets[tClaude] = tc
}

type heldWhy struct{ excluded, target, skill bool }

func (w heldWhy) apply(c *Config) {
	if w.excluded {
		exclude(c)
	}
	setTargetEnabled(tClaude, !w.target)(c)
	setSkillEnabled("x", !w.skill)(c)
}

func takenOver(t *testing.T, w heldWhy) (svcEnv, string) {
	t.Helper()
	e := newSvcEnv(t, false)
	e.register(t, "x")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("x")}
		c.Targets[tClaude] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	p := e.target(tClaude, "x")
	if err := removeEntry2(p); err != nil {
		t.Fatal(err)
	}
	writeTree(t, p, map[string]string{"SKILL.md": "private", "notes/keep.txt": "mine"})
	e.edit(t, w.apply)
	return e, p
}

func TestForce_LeavesWhatIsNotToBeDeployed(t *testing.T) {
	t.Parallel()
	for entry, c := range forceEntries() {
		for name, why := range map[string]heldWhy{
			"excluded": {excluded: true}, "target disabled": {target: true}, "skill disabled": {skill: true},
		} {
			if c.restores && why.excluded {
				continue
			}
			t.Run(entry+", "+name, func(t *testing.T) {
				t.Parallel()
				e, p := takenOver(t, why)
				before := homeSnapshot(p)
				rep, held, err := c.run(t, e, true)
				if err != nil || len(rep.Results) != 1 || rep.Results[0].Outcome != OutcomeReleased {
					t.Fatalf("with force: %+v, %v; want the record released", rep.Results, err)
				}
				if len(held) != 1 || held[0].Result.Path != p || held[0].Result.Err == nil {
					t.Errorf("held = %+v, want %s with the reason", held, p)
				} else if got := (heldWhy{held[0].Excluded, held[0].TargetDisabled, held[0].SkillDisabled}); got != why {
					t.Errorf("held because of %+v, want %+v", got, why)
				}
				if got := homeSnapshot(p); !mapsEqual(got, before) {
					t.Errorf("the user's directory changed: %v", diffKeys(got, before))
				}
				if _, has := e.state(t).Projections[pk(tClaude, "x")]; has {
					t.Error("the released record is still there")
				}
				config := fileBytes(t, e.svc.Paths.ConfigFile())
				rep, held, err = c.run(t, e, true)
				if err != nil || len(rep.Results) != 0 || len(held) != 0 {
					t.Errorf("the rerun = %+v, %+v, %v; want nothing left to do", rep.Results, held, err)
				}
				if got := homeSnapshot(p); !mapsEqual(got, before) || fileBytes(t, e.svc.Paths.ConfigFile()) != config {
					t.Error("the rerun changed the user's directory or config.yaml")
				}
			})
		}
		t.Run(entry+", deployed", func(t *testing.T) {
			t.Parallel()
			e, p := takenOver(t, heldWhy{})
			before := homeSnapshot(p)
			rep, held, err := c.run(t, e, false)
			if err != nil || len(rep.Problems()) != 1 || rep.Results[0].Outcome != OutcomeConflict || len(held) != 0 {
				t.Fatalf("without force: %+v, %+v, %v; want a conflict that force settles", rep.Results, held, err)
			}
			if got := homeSnapshot(p); !mapsEqual(got, before) {
				t.Errorf("without force the user's directory changed: %v", diffKeys(got, before))
			}
			config := fileBytes(t, e.svc.Paths.ConfigFile())
			rep, held, err = c.run(t, e, true)
			clean(t, "the same command with force", rep, err)
			if got := readSkill(t, p); got != "x one" || len(held) != 0 {
				t.Errorf("with force claude holds %q, held %+v", got, held)
			}
			if got := fileBytes(t, e.svc.Paths.ConfigFile()); got != config {
				t.Errorf("the rerun with force changed config.yaml:\n%s", got)
			}
		})
	}
}

func unprovenCopy(t *testing.T, w heldWhy) (svcEnv, string) {
	t.Helper()
	e := newSvcEnv(t, false)
	e.register(t, "x")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("x")}
		c.Targets[tAntigravity] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	if rec := e.state(t).Projections[pk(tAntigravity, "x")]; rec.Mode != projector.ModeCopy {
		t.Fatalf("antigravity has %+v, want a copy", rec)
	}
	dropSourceHash(t, e, pk(tAntigravity, "x"), false)
	p := e.target(tAntigravity, "x")
	writeTree(t, p, map[string]string{"notes/keep.txt": "mine"})
	e.edit(t, func(c *Config) {
		if w.excluded {
			tc := c.Targets[tAntigravity]
			tc.Exclude = ids("x")
			c.Targets[tAntigravity] = tc
		}
		setTargetEnabled(tAntigravity, !w.target)(c)
		setSkillEnabled("x", !w.skill)(c)
	})
	return e, p
}

func TestForce_ACopyWithoutItsHashStaysAConflictWithEveryReason(t *testing.T) {
	t.Parallel()
	for name, why := range map[string]heldWhy{
		"excluded":                  {excluded: true},
		"target disabled":           {target: true},
		"skill disabled":            {skill: true},
		"excluded, target disabled": {excluded: true, target: true},
		"excluded, skill disabled":  {excluded: true, skill: true},
		"all three":                 {true, true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, p := unprovenCopy(t, why)
			before := homeSnapshot(p)
			for range 2 {
				res, err := e.svc.EnableGroup("g", on(tAntigravity), true)
				if err != nil || len(res.Reconcile.Results) != 1 || res.Reconcile.Results[0].Outcome != OutcomeConflict {
					t.Fatalf("EnableGroup with force = %+v, %v; want a conflict", res.Reconcile.Results, err)
				}
				if len(res.Held) != 1 {
					t.Fatalf("held = %+v", res.Held)
				}
				h := res.Held[0]
				if got := (heldWhy{h.Excluded, h.TargetDisabled, h.SkillDisabled}); got != why {
					t.Errorf("held because of %+v, want %+v", got, why)
				}
				if h.Result.Path != p || h.Result.Key != pk(tAntigravity, "x") || !errors.Is(h.Result.Err, errUnproven) {
					t.Errorf("held = %+v, want %s and why apm-go cannot prove it made it", h.Result, p)
				}
				if got := homeSnapshot(p); !mapsEqual(got, before) {
					t.Errorf("the copy changed: %v", diffKeys(got, before))
				}
			}
		})
	}
}

func TestForce_WaysOutOfACopyWithoutItsHash(t *testing.T) {
	t.Parallel()
	deployed := func(t *testing.T, e svcEnv, p string) {
		t.Helper()
		if got := homeSnapshot(p); len(got) != 2 || readSkill(t, p) != "x one" {
			t.Errorf("antigravity holds %v, want a fresh copy of x", got)
		}
		if rec := e.state(t).Projections[pk(tAntigravity, "x")]; rec.Status != ProjectionOK || rec.SourceHash == "" {
			t.Errorf("record = %+v", rec)
		}
	}
	t.Run("excluded: enable the skill with force", func(t *testing.T) {
		t.Parallel()
		e, p := unprovenCopy(t, heldWhy{excluded: true})
		res, err := e.svc.Enable("x", on(tAntigravity), true)
		clean(t, "Enable with force", res.Reconcile, err)
		deployed(t, e, p)
	})
	for name, c := range map[string]struct {
		why  heldWhy
		turn func(*Config)
	}{
		"target disabled":           {heldWhy{target: true}, setTargetEnabled(tAntigravity, true)},
		"skill disabled":            {heldWhy{skill: true}, setSkillEnabled("x", true)},
		"excluded, target disabled": {heldWhy{excluded: true, target: true}, setTargetEnabled(tAntigravity, true)},
		"excluded, skill disabled":  {heldWhy{excluded: true, skill: true}, setSkillEnabled("x", true)},
	} {
		t.Run(name+": enable with force alone keeps it", func(t *testing.T) {
			t.Parallel()
			e, p := unprovenCopy(t, c.why)
			before := homeSnapshot(p)
			for range 2 {
				res, err := e.svc.Enable("x", on(tAntigravity), true)
				if err != nil || len(res.Reconcile.Problems()) != 1 || res.Reconcile.Results[0].Outcome != OutcomeConflict || len(res.Held) != 1 {
					t.Fatalf("Enable with force = %+v, %v; want the conflict to stay", res, err)
				}
			}
			if got := homeSnapshot(p); !mapsEqual(got, before) {
				t.Errorf("the copy changed: %v", diffKeys(got, before))
			}
			e.edit(t, c.turn)
			res, err := e.svc.Enable("x", on(tAntigravity), true)
			clean(t, "Enable with force once enabled is true again", res.Reconcile, err)
			deployed(t, e, p)
		})
		t.Run(name+": uninstall with force", func(t *testing.T) {
			t.Parallel()
			e, p := unprovenCopy(t, c.why)
			res, err := e.svc.Uninstall("x", true)
			clean(t, "Uninstall with force", res.Reconcile, err)
			assertAbsent(t, p)
			if st := e.state(t); len(st.Projections) != 0 || len(st.Skills) != 0 {
				t.Errorf("state after the uninstall = %+v", st)
			}
		})
	}
}

func splitEnv(t *testing.T) svcEnv {
	t.Helper()
	e := newSvcEnv(t, false)
	e.register(t, "a", "b", "c", "d")
	e.edit(t, func(c *Config) {
		c.Groups["g"] = GroupConfig{Skills: ids("a", "b", "c", "d")}
		c.Targets[tAntigravity] = TargetConfig{Enabled: true, Groups: []GroupID{"g"}}
	})
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"a", "c"} {
		p := e.target(tAntigravity, s)
		if err := removeEntry2(p); err != nil {
			t.Fatal(err)
		}
		writeTree(t, p, map[string]string{"SKILL.md": "private " + s})
	}
	e.edit(t, func(c *Config) {
		tc := c.Targets[tAntigravity]
		tc.Exclude = ids("a", "b")
		c.Targets[tAntigravity] = tc
	})
	return e
}

func wantOnePerKey(t *testing.T, rep ReconcileReport, want map[ProjectionKey]Outcome) {
	t.Helper()
	got := map[ProjectionKey]Outcome{}
	for _, r := range rep.Results {
		if _, dup := got[r.Key]; dup {
			t.Errorf("%s is reported twice: %+v", r.Key, rep.Results)
		}
		got[r.Key] = r.Outcome
	}
	if len(got) != len(want) {
		t.Errorf("results = %v, want %v", got, want)
	}
	for k, o := range want {
		if got[k] != o {
			t.Errorf("%s = %q, want %q", k, got[k], o)
		}
	}
}

func TestForce_BothPassesRunAndReportEachKeyOnce(t *testing.T) {
	t.Parallel()
	key := func(id SkillID) ProjectionKey { return pk(tAntigravity, id) }
	t.Run("a released record", func(t *testing.T) {
		t.Parallel()
		e := splitEnv(t)
		res, err := e.svc.EnableGroup("g", on(tAntigravity), true)
		if err != nil {
			t.Fatal(err)
		}
		wantOnePerKey(t, res.Reconcile, map[ProjectionKey]Outcome{
			key("a"): OutcomeReleased, key("b"): OutcomeRemoved, key("c"): OutcomeProjected, key("d"): OutcomeProjected,
		})
		if a, c := readSkill(t, e.target(tAntigravity, "a")), readSkill(t, e.target(tAntigravity, "c")); a != "private a" || c != "c one" {
			t.Errorf("a holds %q, c holds %q", a, c)
		}
	})
	t.Run("a conflict in the first pass", func(t *testing.T) {
		t.Parallel()
		e := splitEnv(t)
		dropSourceHash(t, e, key("a"), false)
		res, err := e.svc.EnableGroup("g", on(tAntigravity), true)
		if err != nil {
			t.Fatal(err)
		}
		wantOnePerKey(t, res.Reconcile, map[ProjectionKey]Outcome{
			key("a"): OutcomeConflict, key("b"): OutcomeRemoved, key("c"): OutcomeProjected, key("d"): OutcomeProjected,
		})
	})
	t.Run("a failure in the first pass", func(t *testing.T) {
		t.Parallel()
		e := splitEnv(t)
		inner := e.svc.NewProjector
		e.svc.NewProjector = func(reg projector.TargetRegistry) Projector { return removeFails{inner(reg), true} }
		res, err := e.svc.EnableGroup("g", on(tAntigravity), true)
		if err != nil {
			t.Fatal(err)
		}
		wantOnePerKey(t, res.Reconcile, map[ProjectionKey]Outcome{
			key("a"): OutcomeFailed, key("b"): OutcomeFailed, key("c"): OutcomeProjected, key("d"): OutcomeProjected,
		})
	})
}

func TestForce_AFailedStateWriteKeepsWhatWasDoneAndARerunConverges(t *testing.T) {
	t.Parallel()
	boom := errors.New("injected: state.json cannot be written")
	for n := 1; n <= 4; n++ {
		e := splitEnv(t)
		if n > 2 {
			if err := removeEntry2(e.target(tAntigravity, "d")); err != nil {
				t.Fatal(err)
			}
		}
		calls := 0
		e.svc.commitFault = func() error {
			if calls++; calls == n {
				return boom
			}
			return nil
		}
		*e.requests = nil
		_, err := e.svc.EnableGroup("g", on(tAntigravity), true)
		if !errors.Is(err, boom) {
			t.Fatalf("commit %d fails: EnableGroup = %v", n, err)
		}
		second := slices.ContainsFunc(*e.requests, func(r projector.Request) bool { return r.Name == "c" || r.Name == "d" })
		if second != (n > 2) {
			t.Errorf("commit %d fails: the pass with force ran: %v", n, second)
		}
		recs := e.state(t).Projections
		if _, has := recs[pk(tAntigravity, "a")]; has != (n == 1) {
			t.Errorf("commit %d fails: state.json has a: %v", n, has)
		}
		if _, has := recs[pk(tAntigravity, "b")]; has != (n <= 2) {
			t.Errorf("commit %d fails: state.json has b: %v", n, has)
		}
		e.svc.commitFault = nil
		res, err := e.svc.EnableGroup("g", on(tAntigravity), true)
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range res.Reconcile.Problems() {
			if r.Outcome != OutcomeReleased {
				t.Errorf("commit %d failed: the rerun leaves %+v", n, r)
			}
		}
		recs = e.state(t).Projections
		for id, want := range map[SkillID]string{"a": "private a", "c": "c one", "d": "d one"} {
			if got := readSkill(t, e.target(tAntigravity, string(id))); got != want {
				t.Errorf("commit %d failed: after the rerun %s holds %q, want %q", n, id, got, want)
			}
			if _, has := recs[pk(tAntigravity, id)]; has != (id != "a") {
				t.Errorf("commit %d failed: after the rerun state.json has %s: %v", n, id, has)
			}
		}
		assertAbsent(t, e.target(tAntigravity, "b"))
		again, err := e.svc.EnableGroup("g", on(tAntigravity), false)
		clean(t, "a run without force after it", again.Reconcile, err)
	}
}
