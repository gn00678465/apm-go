package projector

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
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type injected struct{}

func (injected) Error() string { return "injected failure" }

func renamesInOneStep() bool { return runtime.GOOS != "windows" }

func TestDriver_ALinkReplacesANonDirectoryInOneRename(t *testing.T) {
	setups := map[string]func(t *testing.T, home, dst string) ReplacePolicy{
		"recorded symlink": func(t *testing.T, home, dst string) ReplacePolicy {
			old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
			makeSymlink(t, old, dst)
			return Recorded{Mode: ModeSymlink, SourcePath: old}
		},
		"foreign symlink": func(t *testing.T, home, dst string) ReplacePolicy {
			other := skillSource(t, home, "other", map[string]string{"SKILL.md": "theirs"})
			makeSymlink(t, other, dst)
			return UserConfirmed{}
		},
		"real file": func(t *testing.T, _, dst string) ReplacePolicy {
			writeTree(t, filepath.Dir(dst), map[string]string{"demo": "mine"})
			return UserConfirmed{}
		},
	}
	for name, setup := range setups {
		t.Run(name, func(t *testing.T) {
			home := testHome(t)
			src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
			dir, _ := mustRegistry(t, home).SkillsDir(TargetClaude)
			dst := filepath.Join(dir, "demo")
			p := setup(t, home, dst)
			d := testDriver(t, home, true)
			var movedAside bool
			d.rename = func(from, to string) error {
				if from == dst {
					movedAside = true
				}
				return os.Rename(from, to)
			}
			res, err := d.Project(Request{Target: TargetClaude, Name: "demo", Source: src, Policy: p})
			if err != nil || res.Mode != ModeSymlink || !res.Changed || res.Leftover != "" {
				t.Fatalf("Project = %+v, %v", res, err)
			}
			if got, err := os.Readlink(dst); err != nil || got != src {
				t.Errorf("the link reads %q, %v; want %q", got, err, src)
			}
			if movedAside == renamesInOneStep() {
				t.Errorf("on %s the old entry was moved aside = %v, want %v", runtime.GOOS, movedAside, !renamesInOneStep())
			}
			assertNoStaging(t, dir)
		})
	}
}

func TestDriver_ReadersNeverMissAReplacedSymlink(t *testing.T) {
	if !renamesInOneStep() {
		t.Skip("Windows cannot rename over a directory link; the path is absent between the two renames")
	}
	home := testHome(t)
	a := skillSource(t, home, "a", map[string]string{"SKILL.md": "A"})
	b := skillSource(t, home, "b", map[string]string{"SKILL.md": "B"})
	d := testDriver(t, home, true)
	first, err := d.Project(Request{Target: TargetClaude, Name: "demo", Source: a, Policy: NoClobber{}})
	if err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(first.Path, "SKILL.md")
	var stop atomic.Bool
	var missing, reads atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			data, err := os.ReadFile(skill)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				missing.Add(1)
			case err != nil:
				t.Errorf("read %s: %v", skill, err)
			case string(data) != "A" && string(data) != "B":
				t.Errorf("read %q from %s", data, skill)
			}
			reads.Add(1)
		}
	}()
	prev, next := a, b
	for range 40 {
		res, err := d.Project(Request{Target: TargetClaude, Name: "demo", Source: next, Policy: Recorded{Mode: ModeSymlink, SourcePath: prev}})
		if err != nil || !res.Changed || res.Mode != ModeSymlink {
			t.Errorf("swap to %s = %+v, %v", next, res, err)
			break
		}
		prev, next = next, prev
	}
	stop.Store(true)
	wg.Wait()
	if n := missing.Load(); n != 0 {
		t.Errorf("%d of %d reads found no %s during 40 swaps", n, reads.Load(), skill)
	}
	t.Logf("40 swaps; %d of %d reads found no %s", missing.Load(), reads.Load(), skill)
}

func versionTree(v string) map[string]string {
	files := map[string]string{"SKILL.md": v}
	for i := range 40 {
		files[fmt.Sprintf("docs/%02d.md", i)] = strings.Repeat(v, 512)
	}
	return files
}

func withDirs(files map[string]string) map[string]string {
	out := map[string]string{}
	for rel, body := range files {
		out[rel] = body
		for dir := filepath.ToSlash(filepath.Dir(rel)); dir != "."; dir = filepath.ToSlash(filepath.Dir(dir)) {
			out[dir+"/"] = ""
		}
	}
	return out
}

func readRoot(dir string) (map[string]string, bool, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, false, err
	}
	defer r.Close()
	out := map[string]string{}
	err = fs.WalkDir(r.FS(), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || p == "." {
			return err
		}
		if e.IsDir() {
			out[p+"/"] = ""
			return nil
		}
		data, err := r.ReadFile(p)
		out[p] = string(data)
		return err
	})
	return out, true, err
}

func TestDriver_ReadersNeverSeeAPartialCopy(t *testing.T) {
	home := testHome(t)
	a := skillSource(t, home, "a", versionTree("A"))
	b := skillSource(t, home, "b", versionTree("B"))
	want := map[string]map[string]string{"A": withDirs(versionTree("A")), "B": withDirs(versionTree("B"))}
	d := testDriver(t, home, false)
	d.removeAll = func(p string) error {
		if filepath.Base(p) == "old" {
			return nil
		}
		return os.RemoveAll(p)
	}
	first, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: a, Policy: NoClobber{}})
	if err != nil || first.Mode != ModeCopy {
		t.Fatalf("Project = %+v, %v", first, err)
	}
	var stop atomic.Bool
	var whole, absent, unopened, partial atomic.Int64
	var mu sync.Mutex
	var seen []string
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for !stop.Load() {
			view, opened, err := readRoot(first.Path)
			switch {
			case !opened && errors.Is(err, fs.ErrNotExist):
				absent.Add(1)
			case !opened:
				unopened.Add(1)
			case err == nil && (reflect.DeepEqual(view, want["A"]) || reflect.DeepEqual(view, want["B"])):
				whole.Add(1)
			default:
				if partial.Add(1) <= 3 {
					mu.Lock()
					seen = append(seen, fmt.Sprintf("%d entries, SKILL.md %q, error %v", len(view), view["SKILL.md"], err))
					mu.Unlock()
				}
			}
			time.Sleep(100 * time.Microsecond)
		}
	}()
	hashes := map[string]Digest{"A": first.SourceHash}
	prev, next := "A", "B"
	sources := map[string]string{"A": a, "B": b}
	swaps, attempts := 0, 0
	for ; swaps < 20 && attempts < 2000; attempts++ {
		res, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: sources[next], Policy: Recorded{Mode: ModeCopy, SourceHash: hashes[prev], SourcePath: sources[prev]}})
		if err != nil {
			if lstatKind(t, first.Path) != "dir" {
				t.Fatalf("a failed swap left %s as a %s: %v", first.Path, lstatKind(t, first.Path), err)
			}
			continue
		}
		swaps++
		hashes[next] = res.SourceHash
		prev, next = next, prev
	}
	stop.Store(true)
	wg.Wait()
	if swaps < 20 {
		t.Errorf("only %d of %d swaps succeeded", swaps, attempts)
	}
	if n := partial.Load(); n != 0 {
		t.Errorf("%d reads opened %s and found neither whole version, among them %v", n, first.Path, seen)
	}
	if whole.Load() == 0 {
		t.Error("the reader never read a whole version")
	}
	if got, err := HashTree(first.Path); err != nil || got != hashes[prev] {
		t.Errorf("after the swaps the copy has digest %s, %v; want %s", got, err, hashes[prev])
	}
	t.Logf("%d of %d swaps; reads: %d whole, %d with the path absent, %d that could not open it", swaps, attempts, whole.Load(), absent.Load(), unopened.Load())
}

type swapCase struct {
	name    string
	project func(t *testing.T, home string) (Driver, Request, func(t *testing.T, path string))
}

func swapCases() []swapCase {
	cases := []swapCase{{"copy", func(t *testing.T, home string) (Driver, Request, func(t *testing.T, path string)) {
		d := testDriver(t, home, false)
		old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1", "a/b.md": "b"})
		first, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: old, Policy: NoClobber{}})
		if err != nil || first.Mode != ModeCopy {
			t.Fatalf("Project = %+v, %v", first, err)
		}
		src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
		return d, Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: Recorded{Mode: ModeCopy, SourceHash: first.SourceHash, SourcePath: old}},
			func(t *testing.T, path string) {
				t.Helper()
				if got, err := HashTree(path); err != nil || got != first.SourceHash {
					t.Errorf("%s has digest %s, %v; want the old copy's %s", path, got, err, first.SourceHash)
				}
				assertTree(t, path, map[string]string{"SKILL.md": "v1", "a/": "", "a/b.md": "b"})
			}
	}}}
	for kind, link := range dirLinkKinds() {
		cases = append(cases, swapCase{string(kind), func(t *testing.T, home string) (Driver, Request, func(t *testing.T, path string)) {
			old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
			dir, _ := mustRegistry(t, home).SkillsDir(TargetClaude)
			link(t, old, filepath.Join(dir, "demo"))
			src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
			return testDriver(t, home, true), Request{Target: TargetClaude, Name: "demo", Source: src, Policy: Recorded{Mode: kind, SourcePath: old}},
				func(t *testing.T, path string) {
					t.Helper()
					if got := lstatKind(t, path); got != string(kind) {
						t.Errorf("%s is a %s, want the old %s", path, got, kind)
					}
					if got, err := os.Readlink(path); err != nil || got != old {
						t.Errorf("%s reads %q, %v; want the old source %s", path, got, err, old)
					}
					assertTree(t, old, map[string]string{"SKILL.md": "v1"})
				}
		}})
	}
	return cases
}

func failRename(dst string, names ...string) func(string, string) error {
	return func(from, to string) error {
		if to == dst && slices.Contains(names, filepath.Base(from)) {
			return fmt.Errorf("rename %s: %w", from, injected{})
		}
		return os.Rename(from, to)
	}
}

func TestDriver_AFailedPlacementPutsTheOldEntryBack(t *testing.T) {
	for _, c := range swapCases() {
		t.Run(c.name, func(t *testing.T) {
			home := testHome(t)
			d, req, holdsOld := c.project(t, home)
			dst, _, _ := d.dest(req)
			d.rename = failRename(dst, "new")
			res, err := d.Project(req)
			if !errors.Is(err, injected{}) || res.Changed || res.Leftover != "" {
				t.Fatalf("Project = %+v, %v; want the injected failure and nothing left over", res, err)
			}
			holdsOld(t, dst)
			assertNoStaging(t, filepath.Dir(dst))
		})
	}
}

func TestDriver_AFailedRestoreNamesWhereTheOldEntryIs(t *testing.T) {
	for _, c := range swapCases() {
		if c.name != string(ModeCopy) && renamesInOneStep() {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			home := testHome(t)
			d, req, holdsOld := c.project(t, home)
			dst, _, _ := d.dest(req)
			d.rename = failRename(dst, "new", "old")
			res, err := d.Project(req)
			if !errors.Is(err, injected{}) || res.Changed || res.Leftover == "" {
				t.Fatalf("Project = %+v, %v; want the injected failure and a Leftover", res, err)
			}
			kept := filepath.Join(res.Leftover, "old")
			if !strings.Contains(err.Error(), kept) {
				t.Errorf("the error %q does not name %s", err, kept)
			}
			if got := lstatKind(t, dst); got != "absent" {
				t.Errorf("after a failed restore %s is a %s", dst, got)
			}
			holdsOld(t, kept)
			entries, err := os.ReadDir(res.Leftover)
			var names []string
			for _, e := range entries {
				names = append(names, e.Name())
			}
			if err != nil || !slices.Equal(names, []string{StageMarker, "old"}) {
				t.Errorf("Leftover %s holds %v, %v; want the marker and the old entry", res.Leftover, names, err)
			}
		})
	}
}

func TestDriver_AnOldEntryThatCannotBeDeletedIsLeftOver(t *testing.T) {
	for _, c := range swapCases() {
		if c.name != string(ModeCopy) && renamesInOneStep() {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			home := testHome(t)
			d, req, holdsOld := c.project(t, home)
			dst, _, _ := d.dest(req)
			refuse := func(p string) error {
				if filepath.Base(p) == "old" {
					return fmt.Errorf("remove %s: %w", p, injected{})
				}
				return os.Remove(p)
			}
			d.remove = refuse
			d.removeAll = refuse
			res, err := d.Project(req)
			if err != nil || !res.Changed || res.Leftover == "" {
				t.Fatalf("Project = %+v, %v; want the new entry in place and a Leftover", res, err)
			}
			if data, err := os.ReadFile(filepath.Join(dst, "SKILL.md")); err != nil || string(data) != "v2" {
				t.Errorf("SKILL.md at %s = %q, %v; want v2", dst, data, err)
			}
			holdsOld(t, filepath.Join(res.Leftover, "old"))
		})
	}
}

func TestDriver_RemoveReportsWhatItCouldNotDelete(t *testing.T) {
	setup := func(t *testing.T) (Driver, Request, string) {
		home := testHome(t)
		src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x", "a/b.md": "b"})
		d := testDriver(t, home, false)
		res, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: NoClobber{}})
		if err != nil || res.Mode != ModeCopy {
			t.Fatalf("Project = %+v, %v", res, err)
		}
		return d, Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: Recorded{Mode: ModeCopy, SourceHash: res.SourceHash, SourcePath: src}}, res.Path
	}
	copyTree := map[string]string{"SKILL.md": "x", "a/": "", "a/b.md": "b"}
	t.Run("the moved copy cannot be deleted", func(t *testing.T) {
		d, req, dst := setup(t)
		d.removeAll = func(p string) error { return fmt.Errorf("remove %s: %w", p, injected{}) }
		res, err := d.Remove(req)
		if err != nil || !res.Changed || res.Leftover == "" {
			t.Fatalf("Remove = %+v, %v; want the path cleared and a Leftover", res, err)
		}
		if got := lstatKind(t, dst); got != "absent" {
			t.Errorf("after Remove %s is a %s", dst, got)
		}
		assertTree(t, filepath.Join(res.Leftover, "old"), copyTree)
	})
	t.Run("the copy cannot be moved aside", func(t *testing.T) {
		d, req, dst := setup(t)
		d.rename = func(from, to string) error { return fmt.Errorf("rename %s: %w", from, injected{}) }
		res, err := d.Remove(req)
		if !errors.Is(err, injected{}) || res.Changed || res.Leftover != "" {
			t.Fatalf("Remove = %+v, %v; want the injected failure", res, err)
		}
		assertTree(t, dst, copyTree)
		assertNoStaging(t, filepath.Dir(dst))
	})
	for kind, link := range dirLinkKinds() {
		t.Run("a "+string(kind)+" that cannot be deleted", func(t *testing.T) {
			home := testHome(t)
			src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
			dir, _ := mustRegistry(t, home).SkillsDir(TargetCodex)
			dst := filepath.Join(dir, "demo")
			link(t, src, dst)
			d := testDriver(t, home, true)
			d.remove = func(p string) error { return fmt.Errorf("remove %s: %w", p, injected{}) }
			res, err := d.Remove(Request{Target: TargetCodex, Name: "demo", Source: src, Policy: NoClobber{}})
			if !errors.Is(err, injected{}) || res.Changed {
				t.Fatalf("Remove = %+v, %v; want the injected failure", res, err)
			}
			if got := lstatKind(t, dst); got != string(kind) {
				t.Errorf("after a failed Remove %s is a %s, want a %s", dst, got, kind)
			}
			assertTree(t, src, map[string]string{"SKILL.md": "x"})
		})
	}
}
