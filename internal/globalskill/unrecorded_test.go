package globalskill

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func ignoresCase(t *testing.T) bool {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "probe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := os.Lstat(filepath.Join(dir, "PROBE"))
	return err == nil
}

func lostLedgerFixture(t *testing.T) (svcEnv, string) {
	t.Helper()
	e := newSvcEnv(t, true)
	src := e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})
	rev := e.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
	if err := os.Remove(e.svc.Paths.StateFile()); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(e.target(projector.TargetClaude, "demo")); err != nil {
		t.Fatal(err)
	}
	return e, e.svc.Paths.ObjectDir("demo", rev)
}

func linkText(t *testing.T, dir, name string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == name }) {
		t.Fatalf("%s no longer has %s: %v", dir, name, entries)
	}
	target, err := os.Readlink(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func wantUnproven(t *testing.T, warnings []error, p string) {
	t.Helper()
	if !slices.ContainsFunc(warnings, func(err error) bool {
		var ue *UnprovenEntryError
		return errors.As(err, &ue) && ue.Path == p
	}) {
		t.Errorf("the warnings do not list %s: %v", p, warnings)
	}
}

func wantUnprovenLink(t *testing.T, rep DoctorReport, p string) {
	t.Helper()
	if !slices.ContainsFunc(rep.Findings, func(f Finding) bool {
		return f.Kind == FindingDanglingLink && f.Path == p && !f.Fixable()
	}) {
		t.Errorf("doctor does not report %s as a link it leaves: %+v", p, rep.Findings)
	}
}

func TestUnrecorded_ALinkWhoseNameDiffersInCaseStays(t *testing.T) {
	if !ignoresCase(t) {
		t.Skip("this file system tells names apart by case, so DEMO is not at the skill's place")
	}
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			e, object := lostLedgerFixture(t)
			dir := filepath.Dir(e.target(projector.TargetClaude, "demo"))
			mine := filepath.Join(dir, "DEMO")
			link(t, object, mine)
			before := linkText(t, dir, "DEMO")
			res, err := e.svc.Uninstall("demo", false)
			if err != nil {
				t.Fatal(err)
			}
			wantUnproven(t, res.Warnings, mine)
			rep, err := e.svc.Doctor(true)
			if err != nil {
				t.Fatal(err)
			}
			wantUnprovenLink(t, rep, mine)
			if after := linkText(t, dir, "DEMO"); after != before {
				t.Errorf("the user's link names %s, want %s", after, before)
			}
		})
	}
}

func TestUnrecorded_ALinkedStoreProvesNothing(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, part := range []string{"objects", "skill", "revision"} {
			t.Run(kind+"/"+part, func(t *testing.T) {
				e, object := lostLedgerFixture(t)
				at := map[string]string{"objects": e.svc.Paths.ObjectsDir(), "skill": filepath.Dir(object), "revision": object}[part]
				outside := filepath.Join(filepath.Dir(e.home), "outside")
				if err := os.Rename(at, outside); err != nil {
					t.Fatal(err)
				}
				link(t, outside, at)
				mine := e.target(projector.TargetClaude, "demo")
				link(t, object, mine)
				before := linkText(t, filepath.Dir(mine), "demo")
				res, err := e.svc.Uninstall("demo", false)
				if err != nil {
					t.Fatal(err)
				}
				wantUnproven(t, res.Warnings, mine)
				if b, err := os.ReadFile(filepath.Join(mine, "SKILL.md")); err != nil || string(b) != "v1" {
					t.Errorf("the content behind the link is %q: %v", b, err)
				}
				if err := os.RemoveAll(outside); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(outside, 0o755); err != nil {
					t.Fatal(err)
				}
				if part == "revision" {
					if err := os.Remove(outside); err != nil {
						t.Fatal(err)
					}
				}
				rep, err := e.svc.Doctor(true)
				if err != nil {
					t.Fatal(err)
				}
				wantUnprovenLink(t, rep, mine)
				if after := linkText(t, filepath.Dir(mine), "demo"); after != before {
					t.Errorf("the user's link names %s, want %s", after, before)
				}
			})
		}
	}
}

func TestUnrecorded_ALinkApmGoWouldHaveRecordedStays(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			e := newSvcEnv(t, true)
			src := e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})
			rev := e.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetClaude).Skills[0].Rev
			mine := e.target(projector.TargetCodex, "demo")
			link(t, e.svc.Paths.ObjectDir("demo", rev), mine)
			before := linkText(t, filepath.Dir(mine), "demo")
			res, err := e.svc.Uninstall("demo", false)
			if err != nil {
				t.Fatal(err)
			}
			wantUnproven(t, res.Warnings, mine)
			if after := linkText(t, filepath.Dir(mine), "demo"); after != before {
				t.Errorf("the user's link names %s, want %s", after, before)
			}
		})
	}
}

func TestUnrecorded_ARelativeLinkStays(t *testing.T) {
	e, object := lostLedgerFixture(t)
	mine := e.target(projector.TargetClaude, "demo")
	rel, err := filepath.Rel(filepath.Dir(mine), object)
	if err != nil {
		t.Fatal(err)
	}
	symlink(t, rel, mine)
	res, err := e.svc.Uninstall("demo", false)
	if err != nil {
		t.Fatal(err)
	}
	wantUnproven(t, res.Warnings, mine)
	rep, err := e.svc.Doctor(true)
	if err != nil {
		t.Fatal(err)
	}
	wantUnprovenLink(t, rep, mine)
	if after := linkText(t, filepath.Dir(mine), "demo"); after != rel {
		t.Errorf("the user's link names %s, want %s", after, rel)
	}
}

func TestUnrecorded_OnlyStoredContentIsAnUnfinishedUninstall(t *testing.T) {
	plant := map[string]func(t *testing.T, p string){
		"file": func(t *testing.T, p string) {
			if err := os.WriteFile(p, []byte("mine"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"directory of the user's": func(t *testing.T, p string) { writeTree(t, p, map[string]string{"notes.txt": "mine"}) },
	}
	for kind, link := range dirLinkKinds() {
		plant[kind] = func(t *testing.T, p string) {
			outside := filepath.Join(t.TempDir(), "outside")
			writeTree(t, outside, map[string]string{"notes.txt": "mine"})
			link(t, outside, p)
		}
	}
	for kind, make := range plant {
		for _, installed := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%t", kind, installed), func(t *testing.T) {
				e := newSvcEnv(t, true)
				if installed {
					e.install(t, Source{Type: SourceLocalCopy, Ref: e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})}, "", projector.TargetClaude)
				} else if err := os.MkdirAll(e.svc.Paths.ObjectsDir(), 0o755); err != nil {
					t.Fatal(err)
				}
				p := e.svc.Paths.SkillObjectsDir("never")
				make(t, p)
				before := fingerprint(p)
				for range 2 {
					if _, err := e.svc.Uninstall("never", false); err == nil || !strings.Contains(err.Error(), "not installed") {
						t.Errorf("uninstall of a skill that was never installed = %v", err)
					}
				}
				left, err := e.svc.UnfinishedUninstalls("never")
				if err != nil {
					t.Fatal(err)
				}
				if _, ok := left["never"]; ok {
					t.Error("never is listed as an unfinished uninstall")
				}
				if after := fingerprint(p); after != before {
					t.Errorf("%s changed from %q to %q", p, before, after)
				}
			})
		}
	}
}

func TestUnrecorded_AnEmptiedObjectDirectoryIsAnUnfinishedUninstall(t *testing.T) {
	e := newSvcEnv(t, true)
	p := e.svc.Paths.SkillObjectsDir("demo")
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	if left, err := e.svc.UnfinishedUninstalls("demo"); err != nil || len(left) != 1 {
		t.Errorf("unfinished uninstalls = %v %v", left, err)
	}
	if _, err := e.svc.Uninstall("demo", false); err != nil {
		t.Error(err)
	}
	if !isMissing(p) {
		t.Errorf("%s remains", p)
	}
}

func TestUnrecorded_ALinkIntoTheStoreInAnotherCaseIsNoOtherSkill(t *testing.T) {
	if !ignoresCase(t) {
		t.Skip("this file system tells names apart by case, so objects/DEMO is another directory")
	}
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			e, object := lostLedgerFixture(t)
			dir := filepath.Dir(e.target(projector.TargetClaude, "demo"))
			mine := filepath.Join(dir, "DEMO")
			link(t, filepath.Join(e.svc.Paths.ObjectsDir(), "DEMO", filepath.Base(object)), mine)
			before := linkText(t, dir, "DEMO")
			if _, err := e.svc.Uninstall("DEMO", false); err == nil {
				t.Error("DEMO was uninstalled, and only demo was installed")
			}
			if err := os.RemoveAll(object); err != nil {
				t.Fatal(err)
			}
			rep, err := e.svc.Doctor(true)
			if err != nil {
				t.Fatal(err)
			}
			wantUnprovenLink(t, rep, mine)
			if after := linkText(t, dir, "DEMO"); after != before {
				t.Errorf("the user's link names %s, want %s", after, before)
			}
		})
	}
}

func whileUnreadable(t *testing.T, hold func(string) (func() error, error), p string, run func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("file modes do not bind root")
	}
	release, err := hold(p)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := release(); err != nil {
			t.Error(err)
		}
	}()
	run()
}

func wantReadError(t *testing.T, err error, parts ...string) {
	t.Helper()
	if err == nil {
		t.Fatal("no error, although the stored content cannot be read")
	}
	if strings.Contains(err.Error(), "not installed") {
		t.Errorf("the error hides that the content cannot be read: %v", err)
	}
	for _, part := range parts {
		if !strings.Contains(err.Error(), part) {
			t.Errorf("the error does not name %s: %v", part, err)
		}
	}
}

func TestUnrecorded_AnUnreadableStoreKeepsTheLink(t *testing.T) {
	names := []string{"demo"}
	if ignoresCase(t) {
		names = append(names, "DEMO")
	}
	for kind, link := range dirLinkKinds() {
		for how, hold := range unreadableKinds() {
			for _, name := range names {
				for _, part := range []string{"objects", "skill"} {
					if part == "skill" && name != "demo" {
						continue
					}
					t.Run(fmt.Sprintf("%s/%s/%s/%s", kind, how, name, part), func(t *testing.T) {
						e, object := lostLedgerFixture(t)
						denied := map[string]string{"objects": e.svc.Paths.ObjectsDir(), "skill": filepath.Dir(object)}[part]
						mine := filepath.Join(filepath.Dir(e.target(projector.TargetClaude, "demo")), name)
						link(t, filepath.Join(e.svc.Paths.ObjectsDir(), name, filepath.Base(object)), mine)
						before := homeSnapshot(e.home)
						var err error
						whileUnreadable(t, hold, denied, func() { _, err = e.svc.Uninstall(SkillID(name), false) })
						wantReadError(t, err, denied)
						if part == "objects" && !strings.Contains(err.Error(), mine) {
							t.Errorf("the error does not list the link %s: %v", mine, err)
						}
						if after := homeSnapshot(e.home); !maps.Equal(before, after) {
							t.Errorf("uninstall changed the disk: %v, want %v", after, before)
						}
						if part == "skill" {
							return
						}
						if err := os.RemoveAll(object); err != nil {
							t.Fatal(err)
						}
						text := linkText(t, filepath.Dir(mine), name)
						for _, fix := range []bool{false, true} {
							var rep DoctorReport
							whileUnreadable(t, hold, denied, func() { rep, err = e.svc.Doctor(fix) })
							if err != nil {
								t.Fatal(err)
							}
							if after := linkText(t, filepath.Dir(mine), name); after != text {
								t.Errorf("the link names %s, want %s", after, text)
							}
							if !strings.Contains(fmt.Sprint(rep.Warnings), mine) {
								wantUnprovenLink(t, rep, mine)
							}
						}
					})
				}
			}
		}
	}
}

func TestUnrecorded_TheUsersLinkOutlivesTheContent(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, name := range []string{"demo", "DEMO"} {
			t.Run(kind+"/"+name, func(t *testing.T) {
				var e svcEnv
				var object string
				if name == "DEMO" {
					if !ignoresCase(t) {
						t.Skip("this file system tells names apart by case, so DEMO is not at the skill's place")
					}
					e, object = lostLedgerFixture(t)
				} else {
					e = newSvcEnv(t, true)
					src := e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})
					object = e.svc.Paths.ObjectDir("demo", e.install(t, Source{Type: SourceLocalCopy, Ref: src}, "", projector.TargetCodex).Skills[0].Rev)
				}
				mine := filepath.Join(filepath.Dir(e.target(projector.TargetClaude, "demo")), name)
				link(t, filepath.Join(e.svc.Paths.ObjectsDir(), name, filepath.Base(object)), mine)
				before := linkText(t, filepath.Dir(mine), name)
				if _, err := e.svc.Uninstall("demo", false); err != nil {
					t.Fatal(err)
				}
				if _, err := e.svc.GC(0, false); err != nil {
					t.Fatal(err)
				}
				if !isMissing(e.svc.Paths.SkillObjectsDir("demo")) {
					t.Fatal("the content is still stored, so the test shows nothing")
				}
				for range 2 {
					rep, err := e.svc.Doctor(true)
					if err != nil {
						t.Fatal(err)
					}
					wantUnprovenLink(t, rep, mine)
				}
				if _, err := e.svc.Uninstall(SkillID(name), false); err == nil || !strings.Contains(err.Error(), "not installed") || !strings.Contains(err.Error(), mine) {
					t.Errorf("uninstall with only the link left = %v", err)
				}
				if after := linkText(t, filepath.Dir(mine), name); after != before {
					t.Errorf("the user's link names %s, want %s", after, before)
				}
			})
		}
	}
}

func TestUnrecorded_OnlyTheSkillToRemoveMustBeReadable(t *testing.T) {
	for how, hold := range unreadableKinds() {
		for _, id := range []SkillID{"never", "demo"} {
			t.Run(how+"/"+string(id), func(t *testing.T) {
				e := newSvcEnv(t, true)
				for _, name := range []string{"demo", "other"} {
					e.install(t, Source{Type: SourceLocalCopy, Ref: e.skillDir(t, name, map[string]string{"SKILL.md": name})}, "", projector.TargetClaude)
				}
				writeTree(t, e.svc.Paths.SkillObjectsDir("never"), map[string]string{"notes.txt": "mine"})
				dir := e.svc.Paths.SkillObjectsDir(id)
				before := homeSnapshot(e.home)
				var err error
				whileUnreadable(t, hold, dir, func() { _, err = e.svc.Uninstall(id, false) })
				wantReadError(t, err, dir)
				if after := homeSnapshot(e.home); !maps.Equal(before, after) {
					t.Errorf("uninstall changed the disk: %v, want %v", after, before)
				}
				whileUnreadable(t, hold, dir, func() { _, err = e.svc.Uninstall("other", false) })
				if err != nil {
					t.Errorf("%s cannot be read, and uninstall of other = %v", dir, err)
				}
				if !isMissing(e.target(projector.TargetClaude, "other")) || !isMissing(e.svc.Paths.SkillObjectsDir("other")) {
					t.Error("other is still there")
				}
			})
		}
	}
}

func TestUnrecorded_TheStoreIsReadBeforeAnythingIsRemoved(t *testing.T) {
	folds := ignoresCase(t)
	for how, hold := range unreadableKinds() {
		for _, state := range []string{"another case", "missing", "never installed"} {
			t.Run(how+"/"+state, func(t *testing.T) {
				if state == "another case" && !folds {
					t.Skip("this file system tells names apart by case, so objects/DEMO is another directory")
				}
				e := newSvcEnv(t, true)
				e.install(t, Source{Type: SourceLocalCopy, Ref: e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})}, "", projector.TargetClaude)
				id, denied, dir := SkillID("demo"), e.svc.Paths.ObjectsDir(), e.svc.Paths.SkillObjectsDir("demo")
				switch state {
				case "another case":
					denied = dir
					if err := os.Rename(dir, filepath.Join(filepath.Dir(dir), "DEMO")); err != nil {
						t.Fatal(err)
					}
				case "missing":
					if err := os.RemoveAll(dir); err != nil {
						t.Fatal(err)
					}
				case "never installed":
					id = "never"
				}
				before := homeSnapshot(e.home)
				var err error
				whileUnreadable(t, hold, denied, func() { _, err = e.svc.Uninstall(id, false) })
				wantReadError(t, err, denied)
				if after := homeSnapshot(e.home); !maps.Equal(before, after) {
					t.Errorf("uninstall changed the disk: %v, want %v", after, before)
				}
				_, err = e.svc.Uninstall(id, false)
				if state == "never installed" {
					if err == nil || !strings.Contains(err.Error(), "not installed") {
						t.Errorf("uninstall of a skill that was never installed = %v", err)
					}
					return
				}
				if err != nil || !isMissing(e.target(projector.TargetClaude, "demo")) || !isMissing(dir) {
					t.Errorf("uninstall once the store can be read = %v, and demo is still there", err)
				}
			})
		}
	}
}

func TestUnrecorded_AnotherSkillsDirectoryInUpperCaseBlocksNothing(t *testing.T) {
	if ignoresCase(t) {
		t.Skip("this file system ignores case, so objects/DEMO is the directory of demo")
	}
	for how, hold := range unreadableKinds() {
		for _, gone := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/content gone=%t", how, gone), func(t *testing.T) {
				e := newSvcEnv(t, true)
				e.install(t, Source{Type: SourceLocalCopy, Ref: e.skillDir(t, "demo", map[string]string{"SKILL.md": "v1"})}, "", projector.TargetClaude)
				if gone {
					if err := os.RemoveAll(e.svc.Paths.SkillObjectsDir("demo")); err != nil {
						t.Fatal(err)
					}
				}
				other := e.svc.Paths.SkillObjectsDir("DEMO")
				writeTree(t, other, map[string]string{"notes.txt": "mine"})
				var err error
				whileUnreadable(t, hold, other, func() { _, err = e.svc.Uninstall("demo", false) })
				if err != nil || !isMissing(e.target(projector.TargetClaude, "demo")) {
					t.Errorf("DEMO cannot be read, and uninstall of demo = %v", err)
				}
				if isMissing(filepath.Join(other, "notes.txt")) {
					t.Error("uninstall of demo removed the content of DEMO")
				}
			})
		}
	}
}

func TestUnrecorded_AnUnreadableTargetDirectoryKeepsTheLink(t *testing.T) {
	for how, hold := range unreadableKinds() {
		t.Run(how, func(t *testing.T) {
			e, object := lostLedgerFixture(t)
			mine := e.target(projector.TargetClaude, "demo")
			symlink(t, object, mine)
			var res UninstallResult
			var err error
			whileUnreadable(t, hold, filepath.Dir(mine), func() { res, err = e.svc.Uninstall("demo", false) })
			if err != nil {
				t.Fatal(err)
			}
			wantUnproven(t, res.Warnings, mine)
			if !strings.Contains(fmt.Sprint(res.Warnings), "cannot check whether it made it") {
				t.Errorf("the warnings hide that the directory cannot be read: %v", res.Warnings)
			}
			linkText(t, filepath.Dir(mine), "demo")
		})
	}
}

func TestUnrecorded_ALinkToContentThatCannotBeReadIsNotDangling(t *testing.T) {
	for how, hold := range unreadableKinds() {
		t.Run(how, func(t *testing.T) {
			e, object := lostLedgerFixture(t)
			mine := e.target(projector.TargetClaude, "demo")
			symlink(t, object, mine)
			var rep DoctorReport
			var err, statErr error
			whileUnreadable(t, hold, filepath.Dir(object), func() {
				_, statErr = os.Stat(mine)
				rep, err = e.svc.Doctor(true)
			})
			if err != nil {
				t.Fatal(err)
			}
			if slices.ContainsFunc(rep.Findings, func(f Finding) bool { return f.Kind == FindingDanglingLink }) {
				t.Errorf("a link to content that is there is reported as dangling: %+v", rep.Findings)
			}
			if statErr != nil {
				wantUnproven(t, rep.Warnings, mine)
			}
			linkText(t, filepath.Dir(mine), "demo")
		})
	}
}
