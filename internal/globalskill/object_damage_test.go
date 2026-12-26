package globalskill

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

var damageFiles = map[string]string{"SKILL.md": "good", "notes/detail.txt": "detail"}

type damage struct {
	do    func(t *testing.T, object string)
	kind  FindingKind
	says  string
	fault ObjectFault
}

func damages() map[string]damage {
	write := func(rel, body string) func(*testing.T, string) {
		return func(t *testing.T, object string) { writeTree(t, object, map[string]string{rel: body}) }
	}
	remove := func(rel string) func(*testing.T, string) {
		return func(t *testing.T, object string) {
			if err := os.RemoveAll(filepath.Join(object, rel)); err != nil {
				t.Fatal(err)
			}
		}
	}
	const changed = "a file was added, removed or changed"
	return map[string]damage{
		"SKILL.md changed":                {write("SKILL.md", "bad"), FindingModifiedObject, changed, ObjectModified},
		"SKILL.md deleted":                {remove("SKILL.md"), FindingModifiedObject, "SKILL.md is missing", ObjectModified},
		"another file deleted":            {remove("notes/detail.txt"), FindingModifiedObject, changed, ObjectModified},
		"a file added":                    {write("extra.txt", "x"), FindingModifiedObject, changed, ObjectModified},
		"a file named __pycache__":        {write("__pycache__", "x"), FindingModifiedObject, changed, ObjectModified},
		"a directory named .DS_Store":     {write(".DS_Store/x", "x"), FindingModifiedObject, changed, ObjectModified},
		"a file beside __pycache__ added": {func(t *testing.T, o string) { write("__pycache__/a.pyc", "x")(t, o); write("run.py", "x")(t, o) }, FindingModifiedObject, changed, ObjectModified},
		"the whole object deleted":        {remove("."), FindingMissingObject, "", ObjectMissing},
	}
}

func damagedEnv(t *testing.T, canLink bool) (svcEnv, Source, string) {
	t.Helper()
	env := newSvcEnv(t, canLink)
	src := Source{Type: SourceLocalCopy, Ref: env.skillDir(t, "demo", damageFiles)}
	rev := env.install(t, src, "", projector.TargetClaude).Skills[0].Rev
	return env, src, env.svc.Paths.ObjectDir("demo", rev)
}

func objectFindings(t *testing.T, env svcEnv, fix bool) ([]Finding, DoctorReport) {
	t.Helper()
	rep, err := env.svc.Doctor(fix)
	if err != nil {
		t.Fatal(err)
	}
	var out []Finding
	for _, f := range rep.Findings {
		if f.Kind == FindingMissingObject || f.Kind == FindingModifiedObject || f.Kind == FindingUnreadableObject {
			out = append(out, f)
		}
	}
	return out, rep
}

func wantFault(t *testing.T, what string, err error, want ObjectFault) {
	t.Helper()
	var oe *ObjectError
	if !errors.As(err, &oe) || oe.Fault != want {
		t.Errorf("%s = %v, want an *ObjectError %q", what, err, want)
	}
}

func problem(t *testing.T, rep ReconcileReport) error {
	t.Helper()
	p := rep.Problems()
	if len(p) != 1 {
		t.Fatalf("problems = %+v, want one", p)
	}
	return p[0].Err
}

func TestDamagedObject_DoctorReportsItAndNothingDeploysItButInstallAndUpgradeReplaceIt(t *testing.T) {
	for name, d := range damages() {
		for _, repair := range []string{"install", "install --force", "upgrade"} {
			for _, link := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s/%s/link=%v", name, repair, link), func(t *testing.T) {
					t.Parallel()
					env, src, object := damagedEnv(t, link)
					if link && !canMakeSymlinks(env.home) && runtime.GOOS != "windows" {
						t.Skip("needs symlinks")
					}
					d.do(t, object)
					projected := fingerprint(env.target(projector.TargetClaude, "demo"))
					damaged := homeSnapshot(object)

					found, _ := objectFindings(t, env, false)
					if len(found) != 1 || found[0].Kind != d.kind || found[0].Key.Skill != "demo" || found[0].Path != object || found[0].Detail != d.says {
						t.Fatalf("findings = %+v, want one %s of %s saying %q", found, d.kind, object, d.says)
					}
					if found[0].Kind.Fixable() {
						t.Errorf("%s is fixable; --fix never restores stored content", d.kind)
					}
					if again, _ := objectFindings(t, env, true); !reflect.DeepEqual(again, found) {
						t.Errorf("findings with --fix = %+v, want %+v", again, found)
					}
					en, err := env.svc.Enable("demo", on(tClaude, tCodex), false)
					if err != nil {
						t.Fatal(err)
					}
					if len(en.Reconcile.Problems()) != 2 {
						t.Fatalf("enable = %+v, want both targets refused", en.Reconcile)
					}
					for _, p := range en.Reconcile.Problems() {
						wantFault(t, "enable", p.Err, d.fault)
					}
					if _, err := os.Lstat(env.target(projector.TargetCodex, "demo")); !os.IsNotExist(err) {
						t.Errorf("enable deployed the damaged object: %v", err)
					}
					if got := fingerprint(env.target(projector.TargetClaude, "demo")); got != projected {
						t.Errorf("the projection that was there changed: %q -> %q", projected, got)
					}
					if got := homeSnapshot(object); !reflect.DeepEqual(got, damaged) {
						t.Errorf("doctor or enable changed the object: %v -> %v", damaged, got)
					}

					replaced := ""
					if repair == "upgrade" {
						res, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
						if err != nil || len(res.Skills[0].Reconcile.Problems()) != 0 || res.Skills[0].Err != nil {
							t.Fatalf("upgrade = %+v, %v", res, err)
						}
						replaced = res.Skills[0].Replaced
					} else {
						res, err := env.svc.Install(InstallRequest{Source: src, Targets: on(tClaude, tCodex), Force: repair != "install"})
						if err != nil || len(res.Reconcile.Problems()) != 0 {
							t.Fatalf("install = %+v, %v", res, err)
						}
						replaced = res.Skills[0].Replaced
					}
					if want := map[bool]string{true: object}[d.fault == ObjectModified]; replaced != want {
						t.Errorf("%s says it replaced %q, want %q", repair, replaced, want)
					}
					want := map[string]string{"SKILL.md": "good", "notes/": "", "notes/detail.txt": "detail"}
					for _, p := range []string{object, env.target(projector.TargetClaude, "demo"), env.target(projector.TargetCodex, "demo")} {
						if got := readTree(t, p); !reflect.DeepEqual(got, want) {
							t.Errorf("after %s %s holds %v", repair, p, got)
						}
					}
					if _, rep := objectFindings(t, env, false); slices.ContainsFunc(rep.Findings, func(f Finding) bool { return f.Kind != FindingDegradedCopy }) || len(rep.Leftovers) > 0 {
						t.Errorf("doctor after %s = %+v", repair, rep)
					}
				})
			}
		}
	}
}

func TestDamagedObject_ALinkToReplacedContentIsReportedAsRefreshed(t *testing.T) {
	env, src, object := damagedEnv(t, true)
	mode := env.state(t).Projections[ProjectionKey{Target: tClaude, Skill: "demo"}].Mode
	want := OutcomeRefreshed
	if mode == projector.ModeCopy {
		want = OutcomeUnchanged
	}
	for _, again := range []func() ReconcileReport{
		func() ReconcileReport { return env.install(t, src, "", tClaude).Reconcile },
		func() ReconcileReport {
			res, err := env.svc.Upgrade(UpgradeRequest{All: true})
			if err != nil {
				t.Fatal(err)
			}
			return res.Skills[0].Reconcile
		},
	} {
		writeTree(t, object, map[string]string{"SKILL.md": "bad"})
		if rep := again(); len(rep.Results) != 1 || rep.Results[0].Outcome != want {
			t.Errorf("results = %+v, want %s", rep.Results, want)
		}
		if rep := again(); len(rep.Results) != 1 || rep.Results[0].Outcome != OutcomeUnchanged {
			t.Errorf("results of an install over good content = %+v, want unchanged", rep.Results)
		}
	}
}

func TestDamagedObject_FilesLeftByUseAreNotDamage(t *testing.T) {
	env, src, object := damagedEnv(t, true)
	writeTree(t, object, map[string]string{"__pycache__/a.pyc": "x", "notes/__pycache__/deep/b.pyc": "x", ".DS_Store": "x", "notes/.DS_Store": "x"})
	before := homeSnapshot(object)
	if found, _ := objectFindings(t, env, false); len(found) != 0 {
		t.Errorf("findings = %+v", found)
	}
	res, err := env.svc.Enable("demo", on(tCodex), false)
	if err != nil || len(res.Reconcile.Problems()) != 0 {
		t.Errorf("enable = %+v, %v", res, err)
	}
	if got := env.install(t, src, "", tClaude); got.Skills[0].Replaced != "" || got.Skills[0].Fetched {
		t.Errorf("install replaced an object that is whole: %+v", got.Skills[0])
	}
	if got := homeSnapshot(object); !reflect.DeepEqual(got, before) {
		t.Errorf("the object changed: %v -> %v", before, got)
	}
}

func TestDamagedObject_APackageThatShipsAPycacheIsWhole(t *testing.T) {
	env := newSvcEnv(t, true)
	src := Source{Type: SourceLocalCopy, Ref: env.skillDir(t, "demo", map[string]string{"SKILL.md": "x", "__pycache__/a.pyc": "x"})}
	env.install(t, src, "", tClaude)
	if found, _ := objectFindings(t, env, false); len(found) != 0 {
		t.Errorf("findings = %+v", found)
	}
}

func TestDamagedObject_ALinkInItIsDamage(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, name := range []string{"__pycache__", "linked"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				env, src, object := damagedEnv(t, true)
				outside := filepath.Join(env.src, "outside")
				writeTree(t, outside, map[string]string{"keep.txt": "keep"})
				link(t, outside, filepath.Join(object, name))
				found, _ := objectFindings(t, env, false)
				if len(found) != 1 || found[0].Kind != FindingModifiedObject {
					t.Fatalf("findings = %+v", found)
				}
				env.install(t, src, "", tClaude)
				if got := readTree(t, object); len(got) != 3 {
					t.Errorf("the object holds %v", got)
				}
				if got := readTree(t, outside); got["keep.txt"] != "keep" {
					t.Errorf("replacing the object removed what its link pointed at: %v", got)
				}
			})
		}
	}
}

func TestDamagedObject_UnreadableContentIsNotJudgedAndNotReplaced(t *testing.T) {
	env, src, object := damagedEnv(t, true)
	if !canHoldUnreadable(env.home) {
		t.Skip("this user can read everything")
	}
	state, before := env.state(t), homeSnapshot(object)
	release, err := holdUnreadable(filepath.Join(object, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	found, _ := objectFindings(t, env, false)
	if len(found) != 1 || found[0].Kind != FindingUnreadableObject || found[0].Detail == "" {
		t.Errorf("findings = %+v, want one %s", found, FindingUnreadableObject)
	}
	_, err = env.svc.Install(InstallRequest{Source: src, Targets: on(tClaude)})
	wantFault(t, "install", err, ObjectUnreadable)
	up, err := env.svc.Upgrade(UpgradeRequest{Skills: []SkillID{"demo"}})
	if err != nil {
		t.Fatal(err)
	}
	wantFault(t, "upgrade", up.Skills[0].Err, ObjectUnreadable)
	en, err := env.svc.Enable("demo", on(tCodex), false)
	if err != nil {
		t.Fatal(err)
	}
	wantFault(t, "enable", problem(t, en.Reconcile), ObjectUnreadable)
	if err := release(); err != nil {
		t.Fatal(err)
	}
	if got := homeSnapshot(object); !reflect.DeepEqual(got, before) {
		t.Errorf("the object changed: %v -> %v", before, got)
	}
	if got := env.state(t).Skills["demo"]; got.ActiveRev != state.Skills["demo"].ActiveRev || len(got.Revisions) != 1 {
		t.Errorf("state = %+v", got)
	}
	if found, _ := objectFindings(t, env, false); len(found) != 0 {
		t.Errorf("findings once it is readable = %+v", found)
	}
}

func TestDamagedObject_RollbackRefusesItAndChangesNothing(t *testing.T) {
	env, _, object := damagedEnv(t, true)
	upgradeTo(t, env, filepath.Join(env.src, "demo"), "v2")
	writeTree(t, object, map[string]string{"SKILL.md": "bad"})
	before := homeSnapshot(env.home)
	for _, to := range []projector.Digest{"", projector.Digest(filepath.Base(object))} {
		_, err := env.svc.Rollback("demo", to)
		wantFault(t, "rollback "+string(to), err, ObjectModified)
	}
	if got := homeSnapshot(env.home); !reflect.DeepEqual(got, before) {
		t.Error("the refused rollback changed the home directory")
	}
	if found, _ := objectFindings(t, env, false); len(found) != 0 {
		t.Errorf("doctor reports a revision that is neither active nor projected: %+v", found)
	}
}

func TestDamagedObject_DoctorChecksAnOlderRevisionAProjectionStillUses(t *testing.T) {
	env, _, object := damagedEnv(t, true)
	env.fail[tClaude] = errors.New("injected")
	upgradeTo(t, env, filepath.Join(env.src, "demo"), "v2")
	delete(env.fail, tClaude)
	writeTree(t, object, map[string]string{"SKILL.md": "bad"})
	found, _ := objectFindings(t, env, false)
	if len(found) != 1 || found[0].Kind != FindingModifiedObject || found[0].Path != object {
		t.Errorf("findings = %+v, want the older revision %s", found, object)
	}
}

func TestDamagedObject_DisableAndUninstallStillWork(t *testing.T) {
	for _, link := range []bool{true, false} {
		for name, d := range damages() {
			t.Run(fmt.Sprintf("%s/link=%v", name, link), func(t *testing.T) {
				env, src, object := damagedEnv(t, link)
				env.install(t, src, "", tCodex)
				d.do(t, object)
				dis, err := env.svc.Disable("demo", on(tCodex))
				if err != nil || len(dis.Reconcile.Problems()) != 0 {
					t.Errorf("disable = %+v, %v", dis, err)
				}
				un, err := env.svc.Uninstall("demo", false)
				if err != nil || len(un.Reconcile.Problems()) != 0 {
					t.Errorf("uninstall = %+v, %v", un, err)
				}
				for _, tg := range on(tClaude, tCodex) {
					if _, err := os.Lstat(env.target(tg, "demo")); !os.IsNotExist(err) {
						t.Errorf("%s still has the skill: %v", tg, err)
					}
				}
				if _, err := os.Lstat(object); !os.IsNotExist(err) {
					t.Errorf("the damaged object is still in the store: %v", err)
				}
			})
		}
	}
}

func TestDamagedObject_ABatchReplacesOnlyTheDamagedOne(t *testing.T) {
	env := newSvcEnv(t, true)
	src := Source{Type: SourceLocalCopy, Ref: env.skillDir(t, "pkg", map[string]string{"skills/a/SKILL.md": "a", "skills/b/SKILL.md": "b"})}
	req := InstallRequest{Source: src, Skills: selection(t, "a", "b"), Targets: on(tClaude)}
	first, err := env.svc.Install(req)
	if err != nil {
		t.Fatal(err)
	}
	object := env.svc.Paths.ObjectDir("b", first.Skills[1].Rev)
	writeTree(t, object, map[string]string{"SKILL.md": "bad"})
	res, err := env.svc.Install(req)
	if err != nil {
		t.Fatal(err)
	}
	if res.Skills[0].Replaced != "" || res.Skills[1].Replaced != object {
		t.Errorf("replaced = %+v", res.Skills)
	}
	if got := readTree(t, object)["SKILL.md"]; got != "b" {
		t.Errorf("b holds %q", got)
	}
}

func TestDamagedObject_AFailedInstallKeepsTheContentItPutBack(t *testing.T) {
	env, src, object := damagedEnv(t, true)
	writeTree(t, object, map[string]string{"SKILL.md": "bad"})
	env.svc.stateFault = func() error { return errors.New("injected state failure") }
	if _, err := env.svc.Install(InstallRequest{Source: src, Targets: on(tClaude)}); err == nil {
		t.Fatal("the install succeeded")
	}
	env.svc.stateFault = nil
	if got := readTree(t, object)["SKILL.md"]; got != "good" {
		t.Errorf("the object holds %q after the failed install", got)
	}
}

func TestObjectStore_ReplaceKeepsAWholeOrTheOldObjectWhenARenameFails(t *testing.T) {
	injected := errors.New("injected rename failure")
	for name, fails := range map[string][]int{"the old content cannot be moved": {1}, "the new content cannot be moved": {2}, "nothing can be moved back": {2, 3}} {
		t.Run(name, func(t *testing.T) {
			_, s, object, _ := storeWithObject(t)
			writeTree(t, object, map[string]string{"SKILL.md": "bad"})
			n := 0
			s.rename = func(from, to string) error {
				if n++; slices.Contains(fails, n) {
					return injected
				}
				return os.Rename(from, to)
			}
			src := skillSource(t, map[string]string{"SKILL.md": "v1"})
			if _, did, err := s.Ingest("first", src); !errors.Is(err, injected) || did.Replaced || did.New {
				t.Fatalf("Ingest = %+v, %v", did, err)
			} else if len(fails) == 2 {
				var stranded *StrandedObjectError
				if !errors.As(err, &stranded) || !strings.Contains(err.Error(), stranded.Kept) {
					t.Fatalf("Ingest = %v, want a *StrandedObjectError that names where the content is", err)
				}
				if got := readTree(t, stranded.Kept)["SKILL.md"]; got != "bad" {
					t.Errorf("%s holds %q", stranded.Kept, got)
				}
			} else if got := readTree(t, object)["SKILL.md"]; got != "bad" {
				t.Errorf("the object holds %q, want its old content", got)
			}
			s.rename = os.Rename
			if _, did, err := s.Ingest("first", src); err != nil || did.New == did.Replaced {
				t.Fatalf("the next Ingest = %+v, %v", did, err)
			}
			if got := readTree(t, object)["SKILL.md"]; got != "v1" {
				t.Errorf("the object holds %q", got)
			}
		})
	}
}

func TestObjectStore_ReplaceDoesNotFollowALinkInTheChangedContent(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			env, src, object := damagedEnv(t, true)
			outside := filepath.Join(env.src, "outside")
			writeTree(t, outside, map[string]string{"keep.txt": "keep"})
			link(t, outside, filepath.Join(object, "linked"))
			res, err := env.svc.Install(InstallRequest{Source: src, Targets: on(tClaude)})
			if err != nil || res.Skills[0].Replaced != object {
				t.Fatalf("install = %+v, %v", res.Skills, err)
			}
			if got := readTree(t, outside); !reflect.DeepEqual(got, map[string]string{"keep.txt": "keep"}) {
				t.Errorf("the directory the link names holds %v", got)
			}
			if _, err := os.Lstat(filepath.Join(object, "linked")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the object still holds the link: %v", err)
			}
		})
	}
}

func TestDoctor_KeepsTheContentOfAReplaceThatDidNotFinish(t *testing.T) {
	injected := errors.New("injected rename failure")
	for name, tc := range map[string]struct {
		run  func(s ObjectStore, src string) error
		kept bool
	}{
		"nothing could be moved back": {kept: true, run: func(s ObjectStore, src string) error {
			n := 0
			s.rename = func(from, to string) error {
				if n++; n > 1 {
					return injected
				}
				return os.Rename(from, to)
			}
			_, _, err := s.Ingest("demo", src)
			return err
		}},
		"the process stopped between the renames": {kept: true, run: func(s ObjectStore, src string) (err error) {
			n := 0
			s.rename = func(from, to string) error {
				if n++; n > 1 {
					panic(injected)
				}
				return os.Rename(from, to)
			}
			s.removeAll = func(string) error { return nil }
			defer func() { err, _ = recover().(error) }()
			_, _, err = s.Ingest("demo", src)
			return err
		}},
		"the replace finished and its cleanup failed": {run: func(s ObjectStore, src string) error {
			s.removeAll = func(string) error { return injected }
			_, _, err := s.Ingest("demo", src)
			return err
		}},
	} {
		t.Run(name, func(t *testing.T) {
			env, src, object := damagedEnv(t, true)
			writeTree(t, object, map[string]string{"SKILL.md": "the user's edit"})
			if err := tc.run(NewObjectStore(env.svc.Paths), src.Ref); !errors.Is(err, injected) {
				t.Fatalf("Ingest = %v", err)
			}
			stages, err := filepath.Glob(filepath.Join(env.svc.Paths.StagingDir(), "*"))
			if err != nil || len(stages) != 1 {
				t.Fatalf("staging holds %v, %v", stages, err)
			}
			old := filepath.Join(stages[0], "old")
			rep, err := env.svc.Doctor(true)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.kept {
				if len(rep.Kept) != 0 || !slices.Equal(rep.Cleaned, stages) {
					t.Errorf("kept = %v, cleaned = %v", rep.Kept, rep.Cleaned)
				}
				return
			}
			if !slices.Equal(rep.Kept, []string{old}) || len(rep.Leftovers) != 0 || len(rep.Cleaned) != 0 {
				t.Errorf("kept = %v, leftovers = %v, cleaned = %v, want %s kept", rep.Kept, rep.Leftovers, rep.Cleaned, old)
			}
			if got := readTree(t, old)["SKILL.md"]; got != "the user's edit" {
				t.Errorf("%s holds %q", old, got)
			}
		})
	}
}

func TestReconciler_WholeDoesNotTrustADamagedObject(t *testing.T) {
	env, _, object := damagedEnv(t, true)
	rev := projector.Digest(filepath.Base(object))
	st := State{Skills: map[SkillID]SkillState{"demo": {Revisions: []SkillRevision{{Rev: rev}}}}}
	r := Reconciler{Paths: env.svc.Paths}
	intact, broken := filepath.Join(env.src, "intact"), filepath.Join(env.src, "broken")
	writeTree(t, intact, damageFiles)
	writeTree(t, broken, map[string]string{"SKILL.md": "good"})
	if err := os.RemoveAll(filepath.Join(object, "notes")); err != nil {
		t.Fatal(err)
	}
	for place, want := range map[string]bool{intact: true, broken: false} {
		got, err := r.whole(st, SkillProjection{SkillID: "demo", TargetPath: place, SourcePath: object, Mode: projector.ModeCopy}, object)
		if err != nil || got != want {
			t.Errorf("whole(%s) = %v, %v, want %v", filepath.Base(place), got, err, want)
		}
	}
}
