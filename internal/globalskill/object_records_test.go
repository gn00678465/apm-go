package globalskill

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

const tOther = projector.TargetAntigravity

var (
	demoClaude = ProjectionKey{Target: tClaude, Skill: "demo"}
	demoOther  = ProjectionKey{Target: tOther, Skill: "demo"}
)

func twoTargets(t *testing.T, link bool) (svcEnv, Source, string) {
	t.Helper()
	env, src, object := damagedEnv(t, link)
	env.install(t, src, "", tClaude, tOther)
	return env, src, object
}

func deployedLink(env svcEnv, t *testing.T, k ProjectionKey) bool {
	t.Helper()
	return env.state(t).Projections[k].Mode != projector.ModeCopy
}

func wantRecords(t *testing.T, when string, env svcEnv, want map[ProjectionKey]ProjectionStatus) {
	t.Helper()
	got := map[ProjectionKey]ProjectionStatus{}
	for k, rec := range env.state(t).Projections {
		if got[k] = rec.Status; (rec.Status == ProjectionOK) != (rec.LastError == nil) {
			t.Errorf("%s: %s has status %s and last_error %v", when, k, rec.Status, textOf(rec.LastError))
		}
	}
	if !maps.Equal(got, want) {
		t.Errorf("%s: the records are %v, want %v", when, got, want)
	}
}

func outcomes(rep ReconcileReport) map[ProjectionKey]Outcome {
	out := map[ProjectionKey]Outcome{}
	for _, r := range rep.Results {
		out[r.Key] = r.Outcome
	}
	return out
}

func (e svcEnv) skillsDirs(t *testing.T) map[string]string {
	t.Helper()
	out := homeSnapshot(filepath.Dir(e.target(tClaude, "demo")))
	maps.Copy(out, homeSnapshot(filepath.Dir(e.target(tOther, "demo"))))
	return out
}

func TestDoctorFix_MarksEachDeploymentOfDamagedContent(t *testing.T) {
	both := func(s ProjectionStatus) map[ProjectionKey]ProjectionStatus {
		return map[ProjectionKey]ProjectionStatus{demoClaude: s, demoOther: s}
	}
	cases := damages()
	cases["content that cannot be read"] = damage{fault: ObjectUnreadable}
	for name, d := range cases {
		for _, link := range []bool{true, false} {
			t.Run(name+map[bool]string{true: "/links", false: "/copies"}[link], func(t *testing.T) {
				t.Parallel()
				env, src, object := twoTargets(t, link)
				release := func() error { return nil }
				if d.fault == ObjectUnreadable {
					if !canHoldUnreadable(env.home) {
						t.Skip("this user can read everything")
					}
					var err error
					if release, err = holdUnreadable(filepath.Join(object, "notes", "detail.txt")); err != nil {
						t.Fatal(err)
					}
					defer func() { release() }()
				} else {
					d.do(t, object)
				}
				state := fingerprint(env.svc.Paths.StateFile())
				stored, deployed := homeSnapshot(object), env.skillsDirs(t)
				objectFindings(t, env, false)
				if got := fingerprint(env.svc.Paths.StateFile()); got != state {
					t.Errorf("doctor with no --fix wrote state.json: %s", got)
				}
				for range 2 {
					objectFindings(t, env, true)
					wantRecords(t, "after doctor --fix", env, both(ProjectionError))
					for k, rec := range env.state(t).Projections {
						if !strings.Contains(textOf(rec.LastError), filepath.Base(object)) {
							t.Errorf("last_error of %s = %q, want it to name the content", k, textOf(rec.LastError))
						}
					}
				}
				state = fingerprint(env.svc.Paths.StateFile())
				en, err := env.svc.Enable("demo", on(tClaude, tOther), false)
				if err != nil || len(en.Reconcile.Problems()) != 2 {
					t.Fatalf("enable = %+v, %v, want both refused", en.Reconcile, err)
				}
				if got := fingerprint(env.svc.Paths.StateFile()); got != state {
					t.Errorf("doctor --fix and enable record the same fault in two ways:\n%s\n%s", state, got)
				}
				if got := homeSnapshot(object); !reflect.DeepEqual(got, stored) {
					t.Errorf("the stored content changed: %v -> %v", stored, got)
				}
				if got := env.skillsDirs(t); !reflect.DeepEqual(got, deployed) {
					t.Errorf("the deployments changed: %v -> %v", deployed, got)
				}

				if err := release(); err != nil {
					t.Fatal(err)
				}
				release = func() error { return nil }
				if d.fault == ObjectUnreadable {
					objectFindings(t, env, true)
					wantRecords(t, "after a doctor --fix that can read it", env, both(ProjectionOK))
					return
				}
				env.install(t, src, "", tClaude)
				wantRecords(t, "after an install on claude", env, both(ProjectionOK))
			})
		}
	}
}

func TestDoctorFix_MarksOnlyWhatStillUsesTheDamagedContent(t *testing.T) {
	for _, link := range []bool{true, false} {
		for name, tc := range map[string]struct {
			setup func(t *testing.T, env svcEnv)
			want  map[ProjectionKey]ProjectionStatus
		}{
			"an orphan is removed": {
				func(t *testing.T, env svcEnv) {
					env.edit(t, func(c *Config) { c.Targets[tOther] = TargetConfig{Enabled: true} })
				},
				map[ProjectionKey]ProjectionStatus{demoClaude: ProjectionError},
			},
			"the user took the place": {
				func(t *testing.T, env svcEnv) {
					if err := os.RemoveAll(env.target(tOther, "demo")); err != nil {
						t.Fatal(err)
					}
					writeTree(t, env.target(tOther, "demo"), map[string]string{"SKILL.md": "mine"})
				},
				map[ProjectionKey]ProjectionStatus{demoClaude: ProjectionError, demoOther: ProjectionOK},
			},
		} {
			t.Run(name+map[bool]string{true: "/links", false: "/copies"}[link], func(t *testing.T) {
				env, _, object := twoTargets(t, link)
				tc.setup(t, env)
				writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
				objectFindings(t, env, true)
				wantRecords(t, "after doctor --fix", env, tc.want)
			})
		}
	}
}

func TestDoctorFix_KeepsThePendingEntryOfDamagedContent(t *testing.T) {
	m := startLockedMove(t, false)
	before := m.env.state(t).Projections[m.key]
	src := Source{Type: SourceLocalCopy, Ref: filepath.Join(m.env.src, "a")}
	writeTree(t, before.SourcePath, map[string]string{"SKILL.md": "the user's edit"})
	places := map[string]string{m.old: fingerprint(m.old), m.moved: fingerprint(m.moved)}
	objectFindings(t, m.env, true)
	got := m.env.state(t).Projections[m.key]
	if got.Status != ProjectionError || !strings.Contains(textOf(got.LastError), filepath.Base(before.SourcePath)) {
		t.Errorf("record = %s %q, want the damaged content as its error", got.Status, textOf(got.LastError))
	}
	if got.LastError = before.LastError; !sameRecord(got, before) {
		t.Errorf("record = %+v, want it to differ from %+v in last_error alone", got, before)
	}
	*m.locked = false
	res := m.env.install(t, src, "demo", tClaude)
	got = m.env.state(t).Projections[m.key]
	if got.Status != ProjectionError || got.Pending == nil || strings.Contains(textOf(got.LastError), filepath.Base(before.SourcePath)) {
		t.Errorf("record once the content is back = %s %q %+v, want the unfinished move as its error", got.Status, textOf(got.LastError), got.Pending)
	}
	for p, want := range places {
		if now := fingerprint(p); now != want {
			t.Errorf("%s changed: %q -> %q", p, want, now)
		}
	}
	if o := outcomes(res.Reconcile); len(o) != 1 {
		t.Errorf("results = %v, want claude alone", o)
	}
	rep, err := m.env.svc.Reconcile(Scope{}, false)
	clean(t, "reconcile", rep, err)
	wantRecords(t, "after a reconcile", m.env, map[ProjectionKey]ProjectionStatus{m.key: ProjectionOK, demoClaude: ProjectionOK})
}

func TestDoctorFix_LeavesARecordWhoseVersionDoesNotMatch(t *testing.T) {
	e := newSvcEnv(t, true)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	res := e.install(t, Source{Type: SourceRegistry, Ref: reg.ref(), Version: "1.0.0"}, "demo", tClaude)
	constrain(t, e, "^3.0.0", func(*Config) {})
	writeTree(t, e.svc.Paths.ObjectDir("demo", res.Skills[0].Rev), map[string]string{"SKILL.md": "the user's edit"})
	before := fingerprint(e.svc.Paths.StateFile())
	if found, _ := objectFindings(t, e, true); len(found) != 1 {
		t.Errorf("findings = %+v", found)
	}
	if got := fingerprint(e.svc.Paths.StateFile()); got != before {
		t.Errorf("state.json changed:\n%s\n%s", before, got)
	}
}

func TestInstall_RefreshesEachDeploymentOfTheContentItPutBack(t *testing.T) {
	mine := func(t *testing.T, p string) {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
		writeTree(t, p, map[string]string{"SKILL.md": "mine"})
	}
	for name, tc := range map[string]struct {
		copies  bool
		marked  bool
		setup   func(t *testing.T, env svcEnv)
		others  bool
		want    ProjectionStatus
		keepErr bool
	}{
		"a link":                             {others: true, want: ProjectionOK},
		"a link that doctor --fix marked":    {marked: true, others: true, want: ProjectionOK},
		"a copy":                             {copies: true, others: true, want: ProjectionOK},
		"a copy that doctor --fix marked":    {copies: true, marked: true, others: true, want: ProjectionOK},
		"a place the user took":              {setup: func(t *testing.T, env svcEnv) { mine(t, env.target(tOther, "demo")) }, want: ProjectionOK, keepErr: true},
		"a place the user took after doctor": {marked: true, setup: func(t *testing.T, env svcEnv) { mine(t, env.target(tOther, "demo")) }, want: ProjectionError, keepErr: true},
		"a link with another error": {setup: func(t *testing.T, env svcEnv) {
			st := env.state(t)
			rec := st.Projections[demoOther]
			st.Projections[demoOther] = rec.marked(ProjectionError, errors.New("another fault"))
			if err := NewStateStore(env.svc.Paths).Save(st); err != nil {
				t.Fatal(err)
			}
		}, others: true, want: ProjectionError, keepErr: true},
	} {
		t.Run(name, func(t *testing.T) {
			env, src, object := twoTargets(t, !tc.copies)
			linked := deployedLink(env, t, demoClaude)
			writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
			if tc.marked {
				objectFindings(t, env, true)
			}
			if tc.setup != nil {
				tc.setup(t, env)
			}
			before := env.state(t).Projections[demoOther]
			place := fingerprint(env.target(tOther, "demo"))
			res := env.install(t, src, "", tClaude)
			got := outcomes(res.Reconcile)
			want := map[ProjectionKey]Outcome{demoClaude: OutcomeUnchanged}
			if linked {
				want[demoClaude] = OutcomeRefreshed
			}
			if tc.others && deployedLink(env, t, demoOther) {
				want[demoOther] = OutcomeRefreshed
			}
			if len(res.Reconcile.Results) != len(want) || !maps.Equal(got, want) {
				t.Errorf("results = %v, want %v", got, want)
			}
			wantRecords(t, "after the install", env, map[ProjectionKey]ProjectionStatus{demoClaude: ProjectionOK, demoOther: tc.want})
			if rec := env.state(t).Projections[demoOther]; tc.keepErr && !sameRecord(rec, before) {
				t.Errorf("the record of other changed: %+v -> %+v", before, rec)
			}
			if now := fingerprint(env.target(tOther, "demo")); now != place {
				t.Errorf("the entry of other changed: %q -> %q", place, now)
			}
			if found, _ := objectFindings(t, env, false); len(found) != 0 {
				t.Errorf("findings = %+v", found)
			}
			if again := outcomes(env.install(t, src, "", tClaude).Reconcile); !maps.Equal(again, map[ProjectionKey]Outcome{demoClaude: OutcomeUnchanged}) {
				t.Errorf("results of a second install = %v", again)
			}
		})
	}
}

func TestInstall_RefreshesTheOtherTargetsOfAGroupAndOfABatch(t *testing.T) {
	for _, group := range []bool{false, true} {
		t.Run(map[bool]string{false: "several skills", true: "a group"}[group], func(t *testing.T) {
			env, all, object := batchEnv(t)
			req := all
			if group {
				if err := env.svc.CreateGroup("g", nil); err != nil {
					t.Fatal(err)
				}
				if _, err := env.svc.EnableGroup("g", on(tClaude), false); err != nil {
					t.Fatal(err)
				}
				req.Targets, req.Group = nil, "g"
			}
			other := all
			other.Targets = on(tOther)
			res, err := env.svc.Install(other)
			clean(t, "install on other", res.Reconcile, err)
			writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
			objectFindings(t, env, true)
			secondClaude, secondOther := ProjectionKey{Target: tClaude, Skill: "other"}, ProjectionKey{Target: tOther, Skill: "other"}
			wantRecords(t, "after doctor --fix", env, map[ProjectionKey]ProjectionStatus{demoClaude: ProjectionError, demoOther: ProjectionError, secondClaude: ProjectionOK, secondOther: ProjectionOK})
			res, err = env.svc.Install(req)
			clean(t, "install", res.Reconcile, err)
			want := map[ProjectionKey]Outcome{demoClaude: OutcomeRefreshed, demoOther: OutcomeRefreshed, secondClaude: OutcomeUnchanged}
			for _, k := range []ProjectionKey{demoClaude, demoOther} {
				if !deployedLink(env, t, k) {
					delete(want, k)
				}
			}
			if got := outcomes(res.Reconcile); !maps.Equal(got, want) {
				t.Errorf("results = %v, want %v", got, want)
			}
			wantRecords(t, "after the install", env, map[ProjectionKey]ProjectionStatus{demoClaude: ProjectionOK, demoOther: ProjectionOK, secondClaude: ProjectionOK, secondOther: ProjectionOK})
		})
	}
}
