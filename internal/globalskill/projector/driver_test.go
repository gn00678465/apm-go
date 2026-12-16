package projector

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func testDriver(t *testing.T, home string, canSymlink bool) Driver {
	t.Helper()
	return NewDriver(mustRegistry(t, home), func() bool { return canSymlink })
}

func expectedMode(target TargetKey, canSymlink bool) Mode {
	switch {
	case canSymlink:
		return ModeSymlink
	case runtime.GOOS == "windows" && target != TargetAntigravity:
		return ModeJunction
	}
	return ModeCopy
}

func wantKind(m Mode) string {
	if m == ModeCopy {
		return "dir"
	}
	return string(m)
}

func assertNoStaging(t *testing.T, dir string) {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".apm-stage-*"))
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) > 0 {
		t.Errorf("staging left behind: %v", matches)
	}
}

func assertNoSharedSkills(t *testing.T, home string) {
	t.Helper()
	if _, err := os.Lstat(filepath.Join(home, ".agents")); !os.IsNotExist(err) {
		t.Errorf("~/.agents exists after a projection: %v", err)
	}
}

func TestDriver_ProjectsWithTheFirstAllowedModeThatWorks(t *testing.T) {
	for _, target := range TargetKeys() {
		for _, canSymlink := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/symlink=%v", target, canSymlink), func(t *testing.T) {
				home := testHome(t)
				src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "body", "docs/a.md": "a"})
				res, err := testDriver(t, home, canSymlink).Project(Request{Target: target, Name: "demo", Source: src, Policy: NoClobber{}})
				if err != nil {
					t.Fatal(err)
				}
				want := expectedMode(target, canSymlink)
				dir, _ := mustRegistry(t, home).SkillsDir(target)
				if res.Mode != want || !res.Changed || res.Path != filepath.Join(dir, "demo") {
					t.Errorf("Project = %+v, want mode %s at %s", res, want, filepath.Join(dir, "demo"))
				}
				if got := lstatKind(t, res.Path); got != wantKind(want) {
					t.Errorf("on disk the projection is a %s, want a %s", got, wantKind(want))
				}
				if data, err := os.ReadFile(filepath.Join(res.Path, "docs", "a.md")); err != nil || string(data) != "a" {
					t.Errorf("docs/a.md through the projection = %q, %v", data, err)
				}
				if (res.Fallback == nil) != (want == ModeSymlink) {
					t.Errorf("Fallback = %v for mode %s", res.Fallback, want)
				}
				if want == ModeCopy && res.SourceHash == "" {
					t.Error("a copy deploy returned no SourceHash")
				}
				assertNoStaging(t, dir)
				assertNoSharedSkills(t, home)
			})
		}
	}
}

func TestDriver_AFailedSymlinkFallsBack(t *testing.T) {
	for _, target := range TargetKeys() {
		t.Run(string(target), func(t *testing.T) {
			home := testHome(t)
			src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
			d := testDriver(t, home, true)
			d.symlink = func(string, string) error { return errors.New("injected symlink failure") }
			res, err := d.Project(Request{Target: target, Name: "demo", Source: src, Policy: NoClobber{}})
			if err != nil {
				t.Fatal(err)
			}
			if want := expectedMode(target, false); res.Mode != want {
				t.Errorf("mode = %s, want %s", res.Mode, want)
			}
			if res.Fallback == nil || !strings.Contains(res.Fallback.Error(), "injected symlink failure") {
				t.Errorf("Fallback = %v, want the symlink failure", res.Fallback)
			}
		})
	}
}

func TestDriver_ProjectIsIdempotent(t *testing.T) {
	for _, target := range TargetKeys() {
		for _, canSymlink := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/symlink=%v", target, canSymlink), func(t *testing.T) {
				home := testHome(t)
				src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
				d := testDriver(t, home, canSymlink)
				first, err := d.Project(Request{Target: target, Name: "demo", Source: src, Policy: NoClobber{}})
				if err != nil {
					t.Fatal(err)
				}
				before, err := os.Lstat(filepath.Join(first.Path, "SKILL.md"))
				if err != nil {
					t.Fatal(err)
				}
				var again ReplacePolicy = NoClobber{}
				if first.Mode == ModeCopy {
					again = Recorded{Mode: ModeCopy, SourceHash: first.SourceHash, SourcePath: src}
				}
				second, err := d.Project(Request{Target: target, Name: "demo", Source: src, Policy: again})
				if err != nil {
					t.Fatal(err)
				}
				if second.Changed || second.Mode != first.Mode {
					t.Errorf("second Project = %+v, want no change in mode %s", second, first.Mode)
				}
				after, err := os.Lstat(filepath.Join(second.Path, "SKILL.md"))
				if err != nil || !os.SameFile(before, after) || !after.ModTime().Equal(before.ModTime()) {
					t.Errorf("the second Project rewrote SKILL.md")
				}
			})
		}
	}
}

func TestDriver_CopyHasTheSourceDigest(t *testing.T) {
	home := testHome(t)
	files := map[string]string{"SKILL.md": "body\r\n", "a/b/c.txt": "c", "empty.md": ""}
	src := skillSource(t, home, "demo", files)
	if err := os.Mkdir(filepath.Join(src, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := testDriver(t, home, false).Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: NoClobber{}})
	if err != nil {
		t.Fatal(err)
	}
	want, err := HashTree(src)
	if err != nil {
		t.Fatal(err)
	}
	got, err := HashTree(res.Path)
	if err != nil || got != want || res.SourceHash != want {
		t.Errorf("HashTree(copy) = %s, %v; SourceHash = %s; want the source's %s", got, err, res.SourceHash, want)
	}
	assertTree(t, res.Path, readTree(t, src))
}

func TestDriver_UpgradeMovesALinkToTheNewSource(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(string(kind), func(t *testing.T) {
			home := testHome(t)
			old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
			src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
			dir, _ := mustRegistry(t, home).SkillsDir(TargetClaude)
			link(t, old, filepath.Join(dir, "demo"))
			res, err := testDriver(t, home, true).Project(Request{Target: TargetClaude, Name: "demo", Source: src, Policy: Recorded{Mode: kind, SourcePath: old}})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.Readlink(res.Path); err != nil || got != src || res.Mode != ModeSymlink || !res.Changed {
				t.Errorf("after the upgrade the link reads %q, %v; result %+v", got, err, res)
			}
			assertTree(t, old, map[string]string{"SKILL.md": "v1"})
			assertNoStaging(t, dir)
		})
	}
}

func TestDriver_UpgradeReplacesARecordedCopy(t *testing.T) {
	home := testHome(t)
	old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1", "gone.md": "g"})
	src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
	d := testDriver(t, home, false)
	first, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: old, Policy: NoClobber{}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: Recorded{Mode: ModeCopy, SourceHash: first.SourceHash, SourcePath: old}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Changed || res.Mode != ModeCopy || res.SourceHash == first.SourceHash {
		t.Errorf("Project = %+v", res)
	}
	assertTree(t, res.Path, map[string]string{"SKILL.md": "v2"})
	assertTree(t, old, map[string]string{"SKILL.md": "v1", "gone.md": "g"})
	assertNoStaging(t, filepath.Dir(res.Path))
}

func TestDriver_AFailureBeforeTheSwapKeepsTheDeployment(t *testing.T) {
	home := testHome(t)
	old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
	d := testDriver(t, home, false)
	first, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: old, Policy: NoClobber{}})
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(home, "outside")
	writeTree(t, outside, map[string]string{"secret": "s"})
	bad := skillSource(t, home, "bad", map[string]string{"SKILL.md": "v2"})
	makeSymlink(t, outside, filepath.Join(bad, "escape"))
	_, err = d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: bad, Policy: Recorded{Mode: ModeCopy, SourceHash: first.SourceHash, SourcePath: old}})
	if err == nil {
		t.Fatal("Project of a source with a symlink out of it = nil error")
	}
	assertTree(t, first.Path, map[string]string{"SKILL.md": "v1"})
	assertNoStaging(t, filepath.Dir(first.Path))

	for kind, link := range dirLinkKinds() {
		t.Run("every mode fails over a "+string(kind), func(t *testing.T) {
			home := testHome(t)
			old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
			src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
			dir, _ := mustRegistry(t, home).SkillsDir(TargetClaude)
			dst := filepath.Join(dir, "demo")
			link(t, old, dst)
			d := testDriver(t, home, true)
			d.symlink = func(string, string) error { return errors.New("no symlink") }
			d.junction = func(string, string) error { return errors.New("no junction") }
			makeSymlink(t, filepath.Join(src, "missing"), filepath.Join(src, "dangling"))
			if _, err := d.Project(Request{Target: TargetClaude, Name: "demo", Source: src, Policy: Recorded{Mode: kind, SourcePath: old}}); err == nil {
				t.Fatal("Project with every mode failing = nil error")
			}
			if got, err := os.Readlink(dst); err != nil || got != old {
				t.Errorf("the old link now reads %q, %v; want %q", got, err, old)
			}
			assertNoStaging(t, dir)
		})
	}
}

func TestDriver_RefusesUserEntriesWithoutTouchingThem(t *testing.T) {
	setups := map[string]func(t *testing.T, home, dst string){
		"real dir":  func(t *testing.T, _, dst string) { writeTree(t, dst, map[string]string{"SKILL.md": "mine"}) },
		"real file": func(t *testing.T, _, dst string) { writeTree(t, filepath.Dir(dst), map[string]string{"demo": "mine"}) },
		"foreign link": func(t *testing.T, home, dst string) {
			other := filepath.Join(home, "other")
			writeTree(t, other, map[string]string{"SKILL.md": "theirs"})
			makeSymlink(t, other, dst)
		},
	}
	for name, setup := range setups {
		for _, p := range []ReplacePolicy{NoClobber{}, Recorded{Mode: ModeSymlink, SourcePath: "/nowhere"}} {
			t.Run(name+"/"+policyKind(p), func(t *testing.T) {
				home := testHome(t)
				src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
				dir, _ := mustRegistry(t, home).SkillsDir(TargetCodex)
				dst := filepath.Join(dir, "demo")
				setup(t, home, dst)
				before := readTree(t, home)
				d := testDriver(t, home, true)
				var ce *ConflictError
				if _, err := d.Project(Request{Target: TargetCodex, Name: "demo", Source: src, Policy: p}); !errors.As(err, &ce) {
					t.Errorf("Project = %v, want a *ConflictError", err)
				}
				if _, err := d.Remove(Request{Target: TargetCodex, Name: "demo", Source: src, Policy: p}); !errors.As(err, &ce) {
					t.Errorf("Remove = %v, want a *ConflictError", err)
				}
				assertTree(t, home, before)
			})
		}
	}
}

func TestDriver_UserConfirmedReplacesAUserDirectory(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	dir, _ := mustRegistry(t, home).SkillsDir(TargetClaude)
	writeTree(t, filepath.Join(dir, "demo"), map[string]string{"SKILL.md": "mine"})
	res, err := testDriver(t, home, true).Project(Request{Target: TargetClaude, Name: "demo", Source: src, Policy: UserConfirmed{}})
	if err != nil || res.Mode != ModeSymlink || lstatKind(t, res.Path) != "symlink" {
		t.Fatalf("Project = %+v, %v", res, err)
	}
	assertNoStaging(t, dir)
}

func TestDriver_AntigravityReplacesAJunctionToItsSource(t *testing.T) {
	link, ok := dirLinkKinds()[ModeJunction]
	if !ok {
		t.Skip("junctions exist only on Windows")
	}
	for _, canSymlink := range []bool{true, false} {
		home := testHome(t)
		src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
		dir, _ := mustRegistry(t, home).SkillsDir(TargetAntigravity)
		link(t, src, filepath.Join(dir, "demo"))
		res, err := testDriver(t, home, canSymlink).Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: NoClobber{}})
		if err != nil {
			t.Fatal(err)
		}
		want := expectedMode(TargetAntigravity, canSymlink)
		if res.Mode != want || !res.Changed || lstatKind(t, res.Path) != wantKind(want) {
			t.Errorf("symlink=%v: Project over a junction = %+v, on disk %s; want %s", canSymlink, res, lstatKind(t, res.Path), want)
		}
	}
}

func TestDriver_RemoveDeletesOnlyTheLink(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for _, p := range []ReplacePolicy{NoClobber{}, Recorded{Mode: kind, SourcePath: "/old"}} {
			t.Run(string(kind)+"/"+policyKind(p), func(t *testing.T) {
				home := testHome(t)
				src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x", "d/e.md": "e"})
				dir, _ := mustRegistry(t, home).SkillsDir(TargetCodex)
				link(t, src, filepath.Join(dir, "demo"))
				res, err := testDriver(t, home, true).Remove(Request{Target: TargetCodex, Name: "demo", Source: src, Policy: p})
				if err != nil || !res.Changed {
					t.Fatalf("Remove = %+v, %v", res, err)
				}
				if got := lstatKind(t, res.Path); got != "absent" {
					t.Errorf("after Remove the path is a %s", got)
				}
				assertTree(t, src, map[string]string{"SKILL.md": "x", "d/": "", "d/e.md": "e"})
			})
		}
		t.Run(string(kind)+" to the recorded old source", func(t *testing.T) {
			home := testHome(t)
			old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
			src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
			dir, _ := mustRegistry(t, home).SkillsDir(TargetCodex)
			link(t, old, filepath.Join(dir, "demo"))
			if _, err := testDriver(t, home, true).Remove(Request{Target: TargetCodex, Name: "demo", Source: src, Policy: Recorded{Mode: kind, SourcePath: old}}); err != nil {
				t.Fatal(err)
			}
			assertTree(t, old, map[string]string{"SKILL.md": "v1"})
		})
	}
}

func TestDriver_RemoveOfACopy(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	d := testDriver(t, home, false)
	res, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: NoClobber{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(res.Path, "SKILL.md"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	recorded := Recorded{Mode: ModeCopy, SourceHash: res.SourceHash, SourcePath: src}
	var ce *ConflictError
	if _, err := d.Remove(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: recorded}); !errors.As(err, &ce) {
		t.Fatalf("Remove of an edited copy = %v, want a *ConflictError", err)
	}
	if err := os.WriteFile(filepath.Join(res.Path, "SKILL.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	gone, err := d.Remove(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: recorded})
	if err != nil || !gone.Changed || gone.Leftover != "" || lstatKind(t, res.Path) != "absent" {
		t.Fatalf("Remove of the recorded copy = %+v, %v", gone, err)
	}
	assertTree(t, src, map[string]string{"SKILL.md": "x"})
	assertNoStaging(t, filepath.Dir(res.Path))
	if again, err := d.Remove(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: recorded}); err != nil || again.Changed {
		t.Errorf("Remove of an absent path = %+v, %v", again, err)
	}
}

func TestDriver_RejectsBadRequests(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	d := testDriver(t, home, true)
	bad := []Request{
		{Target: "cursor", Name: "demo", Source: src, Policy: NoClobber{}},
		{Target: TargetClaude, Name: "", Source: src, Policy: NoClobber{}},
		{Target: TargetClaude, Name: "..", Source: src, Policy: NoClobber{}},
		{Target: TargetClaude, Name: "a/b", Source: src, Policy: NoClobber{}},
		{Target: TargetClaude, Name: `a\b`, Source: src, Policy: NoClobber{}},
		{Target: TargetClaude, Name: "C:", Source: src, Policy: NoClobber{}},
		{Target: TargetClaude, Name: "demo", Source: "relative", Policy: NoClobber{}},
		{Target: TargetClaude, Name: "demo", Source: filepath.Join(src, "SKILL.md"), Policy: NoClobber{}},
		{Target: TargetClaude, Name: "demo", Source: src},
	}
	for _, r := range bad {
		if _, err := d.Project(r); err == nil {
			t.Errorf("Project(%+v) = nil error", r)
		}
	}
	if _, err := os.Lstat(filepath.Join(home, ".claude")); !os.IsNotExist(err) {
		t.Errorf("a refused request created ~/.claude: %v", err)
	}
}

func TestNewDriver_DefaultProbeMatchesWhatTheAccountCanDo(t *testing.T) {
	dir := t.TempDir()
	can := os.Symlink(dir, filepath.Join(dir, "l")) == nil
	if got := NewDriver(mustRegistry(t, testHome(t)), nil).canSymlink; got != can {
		t.Errorf("the default probe says %v, os.Symlink in a temporary directory says %v", got, can)
	}
}
