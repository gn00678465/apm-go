package globalskill

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func constrain(t *testing.T, e svcEnv, version string, edit func(*Config)) Source {
	t.Helper()
	cfg := e.config(t)
	sc := cfg.Skills["demo"]
	sc.Source.Version = version
	cfg.Skills["demo"] = sc
	if edit != nil {
		edit(&cfg)
	}
	if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	return sc.Source
}

func fileBytes(t *testing.T, p string) string {
	t.Helper()
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRegression_A2R3_EveryDeployPathKeepsTheVersion(t *testing.T) {
	for _, op := range []string{"enable", "add", "doctor", "install", "rollback"} {
		t.Run(op, func(t *testing.T) {
			e := newSvcEnv(t, false)
			reg := newFakeRegistry(t)
			reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
			a, b := projector.TargetAntigravity, projector.TargetClaude
			e.install(t, Source{Type: SourceRegistry, Ref: reg.ref(), Version: "1.0.0"}, "demo", a)
			one := e.state(t).Skills["demo"].ActiveRev
			if op == "rollback" {
				reg.publish(t, "2.0.0", map[string]string{"SKILL.md": "two"})
			}
			version := "^3.0.0"
			if op == "rollback" {
				version = "2.0.0"
			}
			src := constrain(t, e, version, func(c *Config) {
				if op == "add" {
					c.Targets[b] = TargetConfig{Enabled: true, Skills: []SkillID{"demo"}}
				}
			})
			if op == "doctor" || op == "rollback" {
				b = a
			}
			if op == "doctor" {
				if err := os.RemoveAll(e.target(a, "demo")); err != nil {
					t.Fatal(err)
				}
			}
			if op == "rollback" {
				if _, err := e.svc.Install(InstallRequest{Source: src, Name: "demo", Targets: []projector.TargetKey{a}}); err != nil {
					t.Fatal(err)
				}
				if got := readSkill(t, e.target(a, "demo")); got != "two" {
					t.Fatalf("before the rollback antigravity holds %q, want two", got)
				}
			}
			var err error
			var doctor DoctorReport
			switch op {
			case "enable":
				_, err = e.svc.Enable("demo", []projector.TargetKey{b}, false)
			case "add":
				_, err = e.svc.Reconcile(Scope{}, false)
			case "doctor":
				doctor, err = e.svc.Doctor(true)
			case "install":
				_, err = e.svc.Install(InstallRequest{Source: src, Name: "demo", Targets: []projector.TargetKey{b}})
			case "rollback":
				_, err = e.svc.Rollback("demo", one)
			}
			got := readSkill(t, e.target(b, "demo"))
			if op == "rollback" {
				if err != nil || got != "one" {
					t.Errorf("Rollback to the revision the user named = %v, %q; want it deployed whatever source.version says", err, got)
				}
				return
			}
			if got == "one" {
				t.Errorf("%s deployed 1.0.0 outside ^3.0.0 (err %v)", op, err)
			}
			var mismatch *VersionMismatchError
			var none *NoMatchingVersionError
			switch op {
			case "enable":
				if !errors.As(err, &mismatch) {
					t.Errorf("Enable = %v; want a VersionMismatchError", err)
				}
			case "install":
				if !errors.As(err, &none) {
					t.Errorf("Install = %v; want a NoMatchingVersionError", err)
				}
			case "add":
				if err != nil {
					t.Fatalf("Reconcile = %v", err)
				}
				rec, ok := e.state(t).Projections[ProjectionKey{Target: projector.TargetClaude, Skill: "demo"}]
				if ok {
					t.Errorf("the refused key has a record %+v", rec)
				}
			case "doctor":
				if err != nil {
					t.Fatalf("Doctor = %v", err)
				}
				if !slices.ContainsFunc(doctor.Findings, func(f Finding) bool {
					return f.Kind == FindingVersionMismatch && f.Key == ProjectionKey{Target: a, Skill: "demo"} && !f.Kind.Fixable()
				}) {
					t.Errorf("Doctor reports %+v; want a version-mismatch finding it cannot fix", doctor.Findings)
				}
				if doctor.Fixed != nil {
					t.Errorf("Doctor fixed %+v; want no reconcile of a key whose version does not match", doctor.Fixed.Results)
				}
			}
		})
	}
}

func TestRegression_A2R3_AnEnableOutsideTheVersionChangesNoFile(t *testing.T) {
	e := newSvcEnv(t, false)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	e.install(t, Source{Type: SourceRegistry, Ref: reg.ref()}, "demo", projector.TargetAntigravity)
	constrain(t, e, "^3.0.0", nil)
	configBefore := fileBytes(t, e.svc.Paths.ConfigFile())
	stateBefore := fileBytes(t, e.svc.Paths.StateFile())
	homeBefore := homeSnapshot(e.home)
	_, err := e.svc.Enable("demo", []projector.TargetKey{projector.TargetClaude, projector.TargetCodex}, false)
	var mismatch *VersionMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("Enable = %v; want a VersionMismatchError", err)
	}
	if !strings.Contains(err.Error(), "upgrade") || !strings.Contains(err.Error(), "install") {
		t.Errorf("the error %q does not point at upgrade or install", err)
	}
	if got := fileBytes(t, e.svc.Paths.ConfigFile()); got != configBefore {
		t.Errorf("config.yaml changed:\n%s\nwant:\n%s", got, configBefore)
	}
	if got := fileBytes(t, e.svc.Paths.StateFile()); got != stateBefore {
		t.Error("state.json changed")
	}
	if got := homeSnapshot(e.home); !mapsEqual(got, homeBefore) {
		t.Errorf("HOME changed: %v", diffKeys(got, homeBefore))
	}
}

func TestRegression_A2R3_AReconcileOutsideTheVersionKeepsTheDeploymentAndConverges(t *testing.T) {
	e := newSvcEnv(t, false)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	a, b := projector.TargetAntigravity, projector.TargetClaude
	e.install(t, Source{Type: SourceRegistry, Ref: reg.ref()}, "demo", a)
	other := e.skillDir(t, "other", map[string]string{"SKILL.md": "O"})
	e.install(t, Source{Type: SourceLocalCopy, Ref: other}, "other", b)
	oldPath := e.target(a, "demo")
	moved := filepath.Join(e.home, "moved")
	constrain(t, e, "^3.0.0", func(c *Config) {
		tc := c.Targets[a]
		tc.OverrideSkillsDir = moved
		c.Targets[a] = tc
		tb := c.Targets[b]
		tb.Skills = append(tb.Skills, "demo")
		c.Targets[b] = tb
		c.Targets[projector.TargetCodex] = TargetConfig{Enabled: true, Skills: []SkillID{"other"}}
	})
	rep, err := e.svc.Reconcile(Scope{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := readSkill(t, oldPath); got != "one" {
		t.Errorf("the deployment at %s holds %q; want it kept", oldPath, got)
	}
	assertAbsent(t, filepath.Join(moved, "demo"))
	assertAbsent(t, e.target(b, "demo"))
	if got := readSkill(t, e.target(projector.TargetCodex, "other")); got != "O" {
		t.Errorf("the other skill on codex holds %q; want it deployed", got)
	}
	st := e.state(t)
	rec := st.Projections[ProjectionKey{Target: a, Skill: "demo"}]
	if rec.TargetPath != oldPath || rec.Status != ProjectionError || !strings.Contains(textOf(rec.LastError), "source.version") {
		t.Errorf("the antigravity record = %+v (%s); want it at %s, marked error with the version", rec, textOf(rec.LastError), oldPath)
	}
	var mismatch *VersionMismatchError
	failed := 0
	for _, r := range rep.Results {
		if r.Key.Skill == "demo" {
			failed++
			if r.Outcome != OutcomeFailed || !errors.As(r.Err, &mismatch) {
				t.Errorf("result %+v; want a failure with a VersionMismatchError", r)
			}
		}
	}
	if failed != 2 {
		t.Errorf("%d results for demo, want 2", failed)
	}
	again := homeSnapshot(e.home)
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	if got := homeSnapshot(e.home); !mapsEqual(got, again) {
		t.Errorf("a second reconcile changed HOME: %v", diffKeys(got, again))
	}
	constrain(t, e, "1.0.0", nil)
	if _, err := e.svc.Reconcile(Scope{}, false); err != nil {
		t.Fatal(err)
	}
	assertAbsent(t, oldPath)
	for _, p := range []string{filepath.Join(moved, "demo"), e.target(b, "demo")} {
		if got := readSkill(t, p); got != "one" {
			t.Errorf("%s holds %q after the version was put back; want one", p, got)
		}
	}
	for k, r := range e.state(t).Projections {
		if r.Status != ProjectionOK || r.Pending != nil {
			t.Errorf("%v = %+v; want ok", k, r)
		}
	}
}

func TestRegression_A2R3_ARollbackToAnEarlierRevisionOutsideTheVersionChangesNothing(t *testing.T) {
	e := newSvcEnv(t, false)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	a := projector.TargetAntigravity
	e.install(t, Source{Type: SourceRegistry, Ref: reg.ref()}, "demo", a)
	reg.publish(t, "2.0.0", map[string]string{"SKILL.md": "two"})
	if _, err := e.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}}); err != nil {
		t.Fatal(err)
	}
	constrain(t, e, "2.0.0", nil)
	configBefore := fileBytes(t, e.svc.Paths.ConfigFile())
	stateBefore := fileBytes(t, e.svc.Paths.StateFile())
	_, err := e.svc.Rollback("demo", "")
	var mismatch *VersionMismatchError
	if !errors.As(err, &mismatch) {
		t.Fatalf("Rollback with no revision = %v; want a VersionMismatchError", err)
	}
	if got := readSkill(t, e.target(a, "demo")); got != "two" {
		t.Errorf("antigravity holds %q, want two", got)
	}
	if fileBytes(t, e.svc.Paths.ConfigFile()) != configBefore || fileBytes(t, e.svc.Paths.StateFile()) != stateBefore {
		t.Error("the refused rollback changed config.yaml or state.json")
	}
}

func TestRegression_A2R3_SaveComparesTheWholeLoadedRecord(t *testing.T) {
	for _, pending := range []bool{true, false} {
		m := startLockedMove(t, true)
		*m.locked = false
		e, k := m.env, m.key
		dropSourceHash(t, e, k, pending)
		st := e.state(t)
		r := st.Projections[k]
		if pending {
			r.Pending.TargetPath = filepath.Join(e.home, "elsewhere", "demo")
		} else {
			r.Status, r.LastError = ProjectionOK, nil
		}
		st.Projections[k] = r
		if err := NewStateStore(e.svc.Paths).Save(st); err == nil {
			t.Errorf("Save took a changed hashless record (pending %v)", pending)
		}
		if err := NewStateStore(e.svc.Paths).Save(e.state(t)); err != nil {
			t.Errorf("Save refused the record as it was loaded (pending %v): %v", pending, err)
		}
	}
}
