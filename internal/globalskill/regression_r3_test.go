package globalskill

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func reservedAliases(t *testing.T, root, p string) map[string]string {
	t.Helper()
	aliases := map[string]string{"dot": p + string(filepath.Separator) + "fake" + string(filepath.Separator) + "..", "slash": p + "/"}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, filepath.Join(root, "relative")); err == nil {
		aliases["relative"] = filepath.Join(root, "relative")
	} else {
		t.Logf("no relative symlink: %v", err)
	}
	if err := makeDirLink(p, filepath.Join(root, "double2"), false); err == nil {
		if err := makeDirLink(filepath.Join(root, "double2"), filepath.Join(root, "double"), false); err == nil {
			aliases["double"] = filepath.Join(root, "double")
		}
	}
	for k, a := range platformAliases(t, root, p) {
		aliases[k] = a
	}
	return aliases
}

func TestRegression_A2R2_EverySpellingOfAReservedPlaceIsFenced(t *testing.T) {
	for _, z := range []string{"store", "object", "record", "pending", "local"} {
		t.Run(z, func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join(root, "ProtectedDirectoryLongName")
			f := projector.Fence{}
			switch z {
			case "store":
				f.Store = p
			case "object":
				f.Store = p
				p = filepath.Join(p, "objects", "demo", "revisionLongName")
			case "record":
				f.Entries = []string{p}
			case "pending":
				f.Own = []string{filepath.Join(root, "old"), p}
			case "local":
				f.Sources = []string{p}
			}
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			aliases := reservedAliases(t, root, p)
			for _, k := range slices.Sorted(maps.Keys(aliases)) {
				a := aliases[k]
				dst := filepath.Join(a, "sub", "demo")
				if k == "slash" || k == "back" || k == "dot" {
					dst = a + string(filepath.Separator) + "sub" + string(filepath.Separator) + "demo"
				}
				_, stat := os.Stat(a)
				err := f.Check(dst)
				t.Logf("%s %s: stat %v, check %v", k, a, stat, err)
				if err == nil && stat == nil {
					t.Errorf("Law 3 (No-Clobber Safety): the fence of the %s lets %s through by its %s spelling %s", z, dst, k, a)
				}
				if link := slices.Contains([]string{"relative", "double", "js", "sj"}, k); stat == nil && !link && !projector.SameLocation(a, p) {
					t.Errorf("SameLocation(%s, %s) = false for the %s spelling", a, p, k)
				}
			}
			for _, bad := range unreliableSpellings(p) {
				if err := f.Check(filepath.Join(bad, "demo")); err == nil {
					t.Errorf("the fence of the %s accepts %s, a spelling apm-go cannot compare", z, bad)
				}
			}
		})
	}
}

type commitAbort struct {
	Projector
	aborted *bool
}

func (c commitAbort) Project(req projector.Request) (projector.Result, error) {
	hook := req.BeforeSwap
	req.BeforeSwap = func(res projector.Result) error {
		if hook != nil {
			if err := hook(res); err != nil {
				return err
			}
		}
		*c.aborted = true
		return errors.New("the process ended before the rename")
	}
	return c.Projector.Project(req)
}

func TestRegression_A2R2_AnEmptyPendingPlaceIsWrittenBeforeTheOldOneGoes(t *testing.T) {
	m := startLockedMove(t, true)
	*m.locked = false
	e := m.env
	before := e.state(t).Projections[m.key]
	if before.Pending == nil || before.TargetPath != m.old {
		t.Fatalf("record after the locked move = %+v", before)
	}
	if err := os.RemoveAll(m.moved); err != nil {
		t.Fatal(err)
	}
	e.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		return reviewNoProject{projector.NewDriver(reg, func() bool { return false })}
	}
	rep, err := e.svc.Reconcile(Scope{}, false)
	if err != nil || len(rep.Problems()) == 0 {
		t.Fatalf("Reconcile with the write failing = %+v, %v; want the failure reported", rep.Results, err)
	}
	if got := readSkill(t, m.old); got != "A" {
		t.Errorf("the old place holds %q after the write failed, want the deployment A kept", got)
	}
	rec := e.state(t).Projections[m.key]
	if rec.TargetPath != m.old || rec.Pending == nil || rec.Status != ProjectionError {
		t.Errorf("record = %+v, want the old place with its pending and an error", rec)
	}
	e.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
		return projector.NewDriver(reg, func() bool { return false })
	}
	reconcileClean(t, e, 2)
	assertAbsent(t, m.old)
	if got := readSkill(t, m.moved); got != "B" {
		t.Errorf("%s holds %q, want B", m.moved, got)
	}
	if rec := e.state(t).Projections[m.key]; rec.Status != ProjectionOK || rec.Pending != nil || rec.TargetPath != m.moved {
		t.Errorf("record = %+v", rec)
	}
}

type reviewNoProject struct{ Projector }

func (reviewNoProject) Project(projector.Request) (projector.Result, error) {
	return projector.Result{}, os.ErrPermission
}

func TestRegression_A2R2_AnAbortBetweenTheClaimAndTheRenameLeavesAValidDeployment(t *testing.T) {
	for _, op := range []string{"move", "install", "upgrade", "pending emptied"} {
		t.Run(op, func(t *testing.T) {
			e := newSvcEnv(t, false)
			target := projector.TargetAntigravity
			key := ProjectionKey{Target: target, Skill: "demo"}
			a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			old, dst, want := e.target(target, "demo"), e.target(target, "demo"), "A"
			if op == "pending emptied" {
				m := startLockedMove(t, true)
				*m.locked = false
				e, old, dst, want = m.env, m.old, m.moved, "B"
				if err := os.RemoveAll(m.moved); err != nil {
					t.Fatal(err)
				}
			} else if op != "install" {
				e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
			}
			switch op {
			case "move":
				dst = filepath.Join(e.home, "other", "demo")
				setOverride(t, e, target, filepath.Dir(dst))
			case "upgrade":
				writeTree(t, a, map[string]string{"SKILL.md": "B"})
				want = "B"
			}
			inner := e.svc.NewProjector
			aborted := false
			e.svc.NewProjector = func(reg projector.TargetRegistry) Projector { return commitAbort{inner(reg), &aborted} }
			e.svc.commitFault = func() error {
				if aborted {
					return errors.New("the process ended before this write")
				}
				return nil
			}
			var err error
			switch op {
			case "move", "pending emptied":
				_, err = e.svc.Reconcile(Scope{}, false)
			case "install":
				_, err = e.svc.Install(InstallRequest{Source: Source{Type: SourceLocalCopy, Ref: a}, Name: "demo", Targets: []projector.TargetKey{target}})
			case "upgrade":
				_, err = e.svc.Upgrade(UpgradeRequest{All: true})
			}
			e.svc.commitFault, e.svc.NewProjector = nil, inner
			if err == nil || !aborted {
				t.Fatalf("%s aborted after its claim = %v, aborted %v", op, err, aborted)
			}
			claim := e.state(t).Projections[key]
			if !slices.ContainsFunc(claim.entries(), func(p string) bool { return samePath(p, dst) }) {
				t.Errorf("state.json after the abort = %+v, want the claim on %s", claim, dst)
			}
			if op != "install" {
				if got := readSkill(t, old); strings.HasPrefix(got, "unreadable") {
					t.Errorf("the old deployment %s is gone after the abort", old)
				}
			}
			reconcileClean(t, e, 2)
			if got := readSkill(t, dst); got != want {
				t.Errorf("%s holds %q after the retry, want %q", dst, got, want)
			}
			if !samePath(old, dst) {
				assertAbsent(t, old)
			}
			if rec := e.state(t).Projections[key]; rec.Status != ProjectionOK || rec.Pending != nil || rec.TargetPath != dst {
				t.Errorf("record = %+v", rec)
			}
		})
	}
}

func TestRegression_A2R2_SaveKeepsOnlyTheHashlessRecordsItLoaded(t *testing.T) {
	for _, op := range []string{"main", "pending"} {
		t.Run(op, func(t *testing.T) {
			e := newSvcEnv(t, false)
			target := projector.TargetAntigravity
			k := ProjectionKey{Skill: "demo", Target: target}
			a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
			st := e.state(t)
			r := st.Projections[k]
			r.Status, r.LastError = ProjectionConflict, errText(unprovenText)
			if op == "main" {
				r.SourceHash = ""
			} else {
				r.Pending = &PendingProjection{Mode: r.Mode, SourcePath: r.SourcePath, TargetPath: r.TargetPath}
			}
			st.Projections[k] = r
			if err := NewStateStore(e.svc.Paths).Save(st); err == nil {
				t.Errorf("Save accepted a %s copy without its source_hash that no Load degraded", op)
			}
			dropSourceHash(t, e, k, false)
			loaded := e.state(t)
			if err := NewStateStore(e.svc.Paths).Save(loaded); err != nil {
				t.Errorf("Save of the record Load degraded = %v", err)
			}
			moved := loaded.clone()
			rec := moved.Projections[k]
			rec.TargetPath = filepath.Join(e.home, "elsewhere", "demo")
			moved.Projections[k] = rec
			if err := NewStateStore(e.svc.Paths).Save(moved); err == nil {
				t.Error("Save accepted a degraded record the program moved to another place")
			}
		})
	}
}

func TestRegression_A2R2_AnInstallReusesNoRevisionOutsideTheVersion(t *testing.T) {
	e := newSvcEnv(t, false)
	reg := newFakeRegistry(t)
	reg.publish(t, "1.0.0", map[string]string{"SKILL.md": "one"})
	src := Source{Type: SourceRegistry, Ref: reg.ref(), Version: "1.0.0"}
	e.install(t, src, "demo", projector.TargetAntigravity)
	cfg := e.config(t)
	sc := cfg.Skills["demo"]
	sc.Source.Version = "^3.0.0"
	cfg.Skills["demo"] = sc
	if err := NewConfigStore(e.svc.Paths).Save(cfg); err != nil {
		t.Fatal(err)
	}
	stateBefore, _ := os.ReadFile(e.svc.Paths.StateFile())
	configBefore, _ := os.ReadFile(e.svc.Paths.ConfigFile())
	objectsBefore := homeSnapshot(filepath.Join(e.home, ".apm", "global", "objects"))
	res, err := e.svc.Install(InstallRequest{Source: sc.Source, Name: "demo", Targets: []projector.TargetKey{projector.TargetClaude}})
	var none *NoMatchingVersionError
	if !errors.As(err, &none) {
		t.Fatalf("Install under a version no revision matches = %+v, %v; want a NoMatchingVersionError", res, err)
	}
	assertAbsent(t, e.target(projector.TargetClaude, "demo"))
	if after, _ := os.ReadFile(e.svc.Paths.StateFile()); string(after) != string(stateBefore) {
		t.Error("the failed install changed state.json")
	}
	if after, _ := os.ReadFile(e.svc.Paths.ConfigFile()); string(after) != string(configBefore) {
		t.Error("the failed install changed config.yaml")
	}
	if after := homeSnapshot(filepath.Join(e.home, ".apm", "global", "objects")); !reflect.DeepEqual(after, objectsBefore) {
		t.Error("the failed install changed objects/")
	}
	reg.publish(t, "3.1.0", map[string]string{"SKILL.md": "three"})
	if _, err := e.svc.Install(InstallRequest{Source: sc.Source, Name: "demo", Targets: []projector.TargetKey{projector.TargetClaude}}); err != nil {
		t.Fatal(err)
	}
	if got := readSkill(t, e.target(projector.TargetClaude, "demo")); got != "three" {
		t.Errorf("claude holds %q, want the 3.1.0 that matches ^3.0.0", got)
	}
}

func TestRegression_A2R2_ForceRepairsADegradedRecord(t *testing.T) {
	for _, op := range []string{"main", "main and pending at one place"} {
		t.Run(op, func(t *testing.T) {
			e := newSvcEnv(t, false)
			target := projector.TargetAntigravity
			k := ProjectionKey{Skill: "demo", Target: target}
			a := e.skillDir(t, "a", map[string]string{"SKILL.md": "A"})
			e.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", target)
			st := e.state(t)
			r := st.Projections[k]
			if op != "main" {
				r.Pending = &PendingProjection{Mode: r.Mode, SourcePath: r.SourcePath, TargetPath: r.TargetPath, SourceHash: r.SourceHash}
				st.Projections[k] = r
				if err := NewStateStore(e.svc.Paths).Save(st); err != nil {
					t.Fatal(err)
				}
			}
			dropSourceHash(t, e, k, false)
			writeTree(t, r.TargetPath, map[string]string{"SKILL.md": "user"})
			rep, err := e.svc.Reconcile(Scope{}, false)
			if err != nil {
				t.Fatal(err)
			}
			if got := readSkill(t, r.TargetPath); got != "user" || !e.state(t).Projections[k].unproven() {
				t.Errorf("without --force: disk %q, record %+v, report %+v", got, e.state(t).Projections[k], rep.Results)
			}
			rep, err = e.svc.Reconcile(Scope{}, true)
			if err != nil || len(rep.Problems()) != 0 {
				t.Fatalf("Reconcile --force = %+v, %v", rep.Results, err)
			}
			rec := e.state(t).Projections[k]
			if rec.unproven() || rec.Status != ProjectionOK || rec.Pending != nil {
				t.Errorf("record after --force = %+v", rec)
			}
			if got := readSkill(t, r.TargetPath); got != "A" {
				t.Errorf("%s holds %q after --force, want A", r.TargetPath, got)
			}
		})
	}
}

func TestRegression_A2R2_AnEmptyMainPlaceKeepsThePendingUntilTheNewPlaceIsWritten(t *testing.T) {
	for _, op := range []string{"back to the old place", "a third place"} {
		t.Run(op, func(t *testing.T) {
			m := startLockedMove(t, true)
			*m.locked = false
			e := m.env
			if err := os.RemoveAll(m.old); err != nil {
				t.Fatal(err)
			}
			want := m.old
			if op == "a third place" {
				want = filepath.Join(e.home, "third", "demo")
			}
			setOverride(t, e, m.target, filepath.Dir(want))
			e.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
				return reviewNoProject{projector.NewDriver(reg, func() bool { return false })}
			}
			rep, err := e.svc.Reconcile(Scope{}, false)
			if err != nil || len(rep.Problems()) == 0 {
				t.Fatalf("Reconcile with the write failing = %+v, %v; want the failure reported", rep.Results, err)
			}
			if got := readSkill(t, m.moved); got != "B" {
				t.Errorf("the pending deployment %s holds %q after the write failed, want B kept", m.moved, got)
			}
			rec := e.state(t).Projections[m.key]
			if !slices.ContainsFunc(rec.entries(), func(p string) bool { return samePath(p, m.moved) }) || rec.Status != ProjectionError {
				t.Errorf("record = %+v, want %s still recorded with an error", rec, m.moved)
			}
			e.svc.NewProjector = func(reg projector.TargetRegistry) Projector {
				return projector.NewDriver(reg, func() bool { return false })
			}
			reconcileClean(t, e, 2)
			assertAbsent(t, m.moved)
			if got := readSkill(t, want); got != "B" {
				t.Errorf("%s holds %q, want B", want, got)
			}
			if rec := e.state(t).Projections[m.key]; rec.Status != ProjectionOK || rec.Pending != nil || !samePath(rec.TargetPath, want) {
				t.Errorf("record = %+v", rec)
			}
		})
	}
}
