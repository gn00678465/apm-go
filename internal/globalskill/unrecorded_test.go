package globalskill

import (
	"errors"
	"fmt"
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
				left, err := e.svc.UnfinishedUninstalls()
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
	if left, err := e.svc.UnfinishedUninstalls(); err != nil || len(left) != 1 {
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
