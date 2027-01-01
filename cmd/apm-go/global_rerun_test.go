package main

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apm-go/apm/internal/globalskill"
	"github.com/apm-go/apm/internal/globalskill/projector"
)

type failingProjector struct {
	globalskill.Projector
	fail map[projector.TargetKey]bool
}

func (p failingProjector) Project(r projector.Request) (projector.Result, error) {
	if p.fail[r.Target] {
		return projector.Result{}, errors.New("the directory cannot be written")
	}
	return p.Projector.Project(r)
}

func (p failingProjector) Remove(r projector.Request) (projector.Result, error) {
	if p.fail[r.Target] {
		return projector.Result{}, errors.New("the directory cannot be written")
	}
	return p.Projector.Remove(r)
}

func newRerunEnv(t *testing.T, versions ...string) (*globalEnv, string, map[projector.TargetKey]bool) {
	t.Helper()
	e := newGlobalEnv(t)
	fail := map[projector.TargetKey]bool{}
	newService := e.deps.newService
	e.deps.newService = func(h string) (globalskill.Service, error) {
		svc, err := newService(h)
		inner := svc.NewProjector
		svc.NewProjector = func(r projector.TargetRegistry) globalskill.Projector {
			return failingProjector{Projector: inner(r), fail: fail}
		}
		return svc, err
	}
	src := filepath.Join(t.TempDir(), "demo")
	for i, v := range versions {
		writeSkillPackage(t, src, map[string]string{"SKILL.md": skillDoc("demo", v)})
		if i == 0 {
			e.mustRun("global", "install", src)
		} else {
			e.mustRun("global", "upgrade", "demo")
		}
	}
	return e, src, fail
}

func TestGlobalRerun_RollbackEndsAtTheFirstRunsRevision(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		for _, way := range []string{"rerun", "doctor"} {
			e, _, fail := newRerunEnv(t, "v1", "v2", "v3")
			want, rollback := "v2", []string{"global", "rollback", "demo"}
			if explicit {
				want = "v1"
				revs := e.state().Skills["demo"].Revisions
				rollback = append(rollback, "--rev", string(revs[len(revs)-1].Rev))
			}
			fail[projector.TargetCodex] = true
			e.runCode(1, rollback...)
			e.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v3"))
			clear(fail)
			out := e.runCode(1, "global", "doctor")
			if !strings.Contains(out, "stale-revision: codex:demo") || strings.Contains(out, "stale-revision: claude:demo") {
				t.Errorf("doctor after a partial rollback:\n%s", out)
			}
			if way == "rerun" {
				e.mustRun(rollback...)
			} else {
				e.mustRun("global", "doctor", "--fix")
			}
			for _, tk := range projector.TargetKeys() {
				e.assertSkill(tk, "demo", skillDoc("demo", want))
			}
			e.mustRun("global", "doctor")
			if !explicit {
				e.mustRun("global", "rollback", "demo")
				e.assertSkill(projector.TargetCodex, "demo", skillDoc("demo", "v1"))
			}
		}
	}
}

func TestGlobalRerun_UninstallFinishesByIDAndBySource(t *testing.T) {
	for _, by := range []string{"id", "bridge id", "bridge source"} {
		t.Run(by, func(t *testing.T) {
			e, src, fail := newRerunEnv(t, "v1")
			args := map[string][]string{"id": {"global", "uninstall", "demo"}, "bridge id": {"uninstall", "-g", "demo"}, "bridge source": {"uninstall", "-g", src}}[by]
			fail[projector.TargetCodex] = true
			e.runCode(1, args...)
			clear(fail)
			e.mustRun(args...)
			for _, tk := range projector.TargetKeys() {
				e.assertNoSkill(tk, "demo")
			}
			e.runCode(1, args...)
			e.mustRun("global", "doctor")
		})
	}
}

func TestGlobalRerun_UninstallWithoutTheStateFile(t *testing.T) {
	e, _, _ := newRerunEnv(t, "v1")
	mine := filepath.Join(e.skillPath(projector.TargetCodex, "demo"), "SKILL.md")
	if err := os.RemoveAll(filepath.Dir(mine)); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, mine, "mine\n")
	if err := os.Remove(filepath.Join(e.home, ".apm", "global", "state.json")); err != nil {
		t.Fatal(err)
	}
	out := e.mustRun("global", "uninstall", "demo")
	if !strings.Contains(out, "left "+filepath.Dir(mine)+" as it is") {
		t.Errorf("uninstall does not list the entry it left:\n%s", out)
	}
	if got := readTestFile(t, mine); got != "mine\n" {
		t.Errorf("the user's file = %q", got)
	}
	if info, err := os.Lstat(e.skillPath(projector.TargetClaude, "demo")); !os.IsNotExist(err) {
		t.Errorf("the link into the store is still there: %v %v", info, err)
	}
}

func TestGlobalRerun_DoctorKeepsALinkItCannotProve(t *testing.T) {
	e, _, _ := newRerunEnv(t, "v1")
	object := filepath.Join(e.home, ".apm", "global", "objects", "demo", string(e.state().Skills["demo"].ActiveRev))
	mine := e.skillPath(projector.TargetClaude, "mine")
	if err := os.Symlink(object, mine); err != nil {
		t.Skipf("needs symlinks: %v", err)
	}
	e.mustRun("global", "uninstall", "demo")
	for _, args := range [][]string{{"global", "doctor"}, {"global", "doctor", "--fix"}} {
		if out := e.runCode(1, args...); !strings.Contains(out, "dangling-link") || !strings.Contains(out, unprovenLinkNote) {
			t.Errorf("%v:\n%s", args, out)
		}
		if _, err := os.Lstat(mine); err != nil {
			t.Fatalf("%v removed the user's link: %v", args, err)
		}
	}
}

func TestGlobalRerun_UninstallOfAFileInTheStoreIsNotInstalled(t *testing.T) {
	e, _, _ := newRerunEnv(t, "v1")
	mine := filepath.Join(e.home, ".apm", "global", "objects", "never")
	writeTestFile(t, mine, "mine\n")
	for args, want := range map[string]string{"global uninstall never": "skill never is not installed", "uninstall -g never": "never is not an installed global skill"} {
		if out := e.runCode(1, strings.Fields(args)...); !strings.Contains(out, want) {
			t.Errorf("%s:\n%s", args, out)
		}
	}
	if got := readTestFile(t, mine); got != "mine\n" {
		t.Errorf("the user's file = %q", got)
	}
}

func TestGlobalRerun_UninstallListsALinkBehindALinkedStore(t *testing.T) {
	e, _, _ := newRerunEnv(t, "v1")
	mine := e.skillPath(projector.TargetClaude, "demo")
	if _, err := os.Readlink(mine); err != nil {
		t.Skipf("needs symlinks: %v", err)
	}
	root := filepath.Join(e.home, ".apm", "global")
	outside := filepath.Join(e.home, "outside")
	if err := errors.Join(os.Remove(filepath.Join(root, "state.json")), os.Rename(filepath.Join(root, "objects"), outside), os.Symlink(outside, filepath.Join(root, "objects"))); err != nil {
		t.Fatal(err)
	}
	if out := e.mustRun("global", "uninstall", "demo"); !strings.Contains(out, "left "+mine+" as it is") {
		t.Errorf("uninstall does not list the link it left:\n%s", out)
	}
	if _, err := os.Lstat(mine); err != nil {
		t.Error(err)
	}
	if err := errors.Join(os.RemoveAll(outside), os.Mkdir(outside, 0o755)); err != nil {
		t.Fatal(err)
	}
	if out := e.runCode(1, "global", "doctor", "--fix"); !strings.Contains(out, mine) || !strings.Contains(out, unprovenLinkNote) {
		t.Errorf("doctor --fix:\n%s", out)
	}
	if _, err := os.Lstat(mine); err != nil {
		t.Error(err)
	}
}

func TestGlobalRerun_AnUnreadableSkillIsNotUninstalled(t *testing.T) {
	for _, args := range [][]string{{"global", "uninstall"}, {"uninstall", "-g"}} {
		for _, id := range []string{"never", "demo"} {
			t.Run(strings.Join(args, " ")+" "+id, func(t *testing.T) {
				e, _, _ := newRerunEnv(t, "v1")
				objects := filepath.Join(e.home, ".apm", "global", "objects")
				writeTestFile(t, filepath.Join(objects, "never", "mine"), "mine\n")
				t.Run("unreadable", func(t *testing.T) {
					reason := makeUnreadable(t, filepath.Join(objects, id))
					out := e.runCode(1, append(slices.Clone(args), id)...)
					if !strings.Contains(out, "read "+filepath.Join(objects, id)) || !strings.Contains(out, reason) || strings.Contains(out, "+ Uninstalled") {
						t.Errorf("%v %s:\n%s", args, id, out)
					}
				})
				for _, tk := range projector.TargetKeys() {
					e.assertSkill(tk, "demo", skillDoc("demo", "v1"))
				}
				if _, ok := e.state().Skills["demo"]; !ok {
					t.Error("state.json lost demo")
				}
			})
		}
	}
}

func storeAndLinks(t *testing.T, e *globalEnv) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, tk := range projector.TargetKeys() {
		p := e.skillPath(tk, "demo")
		target, err := os.Readlink(p)
		if err != nil {
			t.Skipf("needs symlinks: %v", err)
		}
		out[p] = target
	}
	err := filepath.WalkDir(filepath.Join(e.home, ".apm", "global"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			out[p] = "directory"
			return err
		}
		data, err := os.ReadFile(p)
		out[p] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestGlobalRerun_TheStoreIsReadBeforeAnythingIsRemoved(t *testing.T) {
	for _, args := range [][]string{{"global", "uninstall", "demo"}, {"uninstall", "-g", "demo"}} {
		for _, state := range []string{"another case", "missing"} {
			t.Run(strings.Join(args, " ")+"/"+state, func(t *testing.T) {
				e, _, _ := newRerunEnv(t, "v1")
				objects := filepath.Join(e.home, ".apm", "global", "objects")
				dir, upper, denied := filepath.Join(objects, "demo"), filepath.Join(objects, "DEMO"), objects
				if state == "missing" {
					if err := os.Rename(dir, filepath.Join(e.home, "away")); err != nil {
						t.Fatal(err)
					}
				} else {
					denied = dir
					if _, err := os.Lstat(upper); err != nil {
						writeTestFile(t, filepath.Join(upper, "mine"), "mine\n")
						makeUnreadable(t, upper)
						e.mustRun(args...)
						e.assertNoSkill(projector.TargetClaude, "demo")
						return
					}
					if err := os.Rename(dir, upper); err != nil {
						t.Fatal(err)
					}
				}
				before := storeAndLinks(t, e)
				t.Run("unreadable", func(t *testing.T) {
					reason := makeUnreadable(t, denied)
					out := e.runCode(1, args...)
					if !strings.Contains(out, "read "+denied) || !strings.Contains(out, reason) || strings.Contains(out, "+ Uninstalled") {
						t.Errorf("%v:\n%s", args, out)
					}
				})
				if after := storeAndLinks(t, e); !maps.Equal(before, after) {
					t.Errorf("%v changed the disk: %v, want %v", args, after, before)
				}
				e.mustRun(args...)
				for _, tk := range projector.TargetKeys() {
					e.assertNoSkill(tk, "demo")
				}
				if _, err := os.Lstat(dir); !os.IsNotExist(err) {
					t.Errorf("the content is still stored: %v", err)
				}
			})
		}
	}
}

func TestGlobalRerun_AnUnrelatedUnreadableSkillBlocksNothing(t *testing.T) {
	for _, args := range [][]string{{"global", "uninstall", "demo"}, {"uninstall", "-g", "demo"}} {
		e, _, fail := newRerunEnv(t, "v1")
		never := filepath.Join(e.home, ".apm", "global", "objects", "never")
		writeTestFile(t, filepath.Join(never, "mine"), "mine\n")
		makeUnreadable(t, never)
		fail[projector.TargetCodex] = true
		e.runCode(1, args...)
		clear(fail)
		e.mustRun(args...)
		for _, tk := range projector.TargetKeys() {
			e.assertNoSkill(tk, "demo")
		}
	}
}

func TestGlobalRerun_LinksLeftAfterTheContentIsGoneAreListed(t *testing.T) {
	e, _, _ := newRerunEnv(t, "v1")
	mine := e.skillPath(projector.TargetClaude, "demo")
	if _, err := os.Readlink(mine); err != nil {
		t.Skipf("needs symlinks: %v", err)
	}
	root := filepath.Join(e.home, ".apm", "global")
	if err := errors.Join(os.Remove(filepath.Join(root, "state.json")), os.Remove(filepath.Join(root, "config.yaml")), os.RemoveAll(filepath.Join(root, "objects", "demo"))); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"global", "uninstall", "demo"}, {"uninstall", "-g", "demo"}} {
		if out := e.runCode(1, args...); !strings.Contains(out, "not installed") || !strings.Contains(out, "left "+mine+" as it is") || !strings.Contains(out, "delete it by hand") {
			t.Errorf("%v:\n%s", args, out)
		}
	}
	for _, args := range [][]string{{"global", "doctor"}, {"global", "doctor", "--fix"}, {"global", "doctor", "--json"}} {
		out := e.runCode(1, args...)
		if !strings.Contains(out, "dangling-link") || !strings.Contains(out, unprovenLinkNote) || strings.Contains(out, "fixed") && !strings.Contains(out, `"fixed": []`) || strings.Contains(out, `"fixable": true`) {
			t.Errorf("%v:\n%s", args, out)
		}
	}
	if _, err := os.Lstat(mine); err != nil {
		t.Error(err)
	}
}

func TestGlobalRerun_AnUnreadableStoreKeepsTheLinks(t *testing.T) {
	e, _, _ := newRerunEnv(t, "v1")
	mine := e.skillPath(projector.TargetClaude, "demo")
	if _, err := os.Readlink(mine); err != nil {
		t.Skipf("needs symlinks: %v", err)
	}
	root := filepath.Join(e.home, ".apm", "global")
	revs, err := filepath.Glob(filepath.Join(root, "objects", "demo", "*"))
	if err != nil || len(revs) != 1 {
		t.Fatal(revs, err)
	}
	if err := errors.Join(os.Remove(filepath.Join(root, "state.json")), os.Remove(filepath.Join(root, "config.yaml")), os.RemoveAll(revs[0])); err != nil {
		t.Fatal(err)
	}
	reason := makeUnreadable(t, filepath.Join(root, "objects"))
	for _, args := range [][]string{{"global", "uninstall", "demo"}, {"uninstall", "-g", "demo"}, {"global", "doctor"}, {"global", "doctor", "--fix"}} {
		if out := e.runCode(1, args...); !strings.Contains(out, mine) || !strings.Contains(out, reason) || strings.Contains(out, "+ Uninstalled") || strings.Contains(out, "+ fixed") {
			t.Errorf("%v:\n%s", args, out)
		}
		if _, err := os.Lstat(mine); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}
