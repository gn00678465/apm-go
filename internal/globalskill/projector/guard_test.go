package projector

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

type guardFixture struct {
	home, dst, src, old, other string
}

func newGuardFixture(t *testing.T) guardFixture {
	t.Helper()
	home := testHome(t)
	f := guardFixture{
		home:  home,
		dst:   filepath.Join(home, ".claude", "skills", "demo"),
		src:   skillSource(t, home, "demo", map[string]string{"SKILL.md": "new"}),
		old:   filepath.Join(home, ".apm", "global", "objects", "demo", "sha256-old"),
		other: filepath.Join(home, "elsewhere", "demo"),
	}
	writeTree(t, f.old, map[string]string{"SKILL.md": "old"})
	writeTree(t, f.other, map[string]string{"SKILL.md": "theirs"})
	return f
}

func policyKind(p ReplacePolicy) string {
	switch p.(type) {
	case NoClobber:
		return "NoClobber"
	case Recorded:
		return "Recorded"
	case UserConfirmed:
		return "UserConfirmed"
	}
	return fmt.Sprintf("%T", p)
}

func TestOwnershipGuard_DecisionTable(t *testing.T) {
	type cell struct {
		name   string
		state  TargetState
		setup  func(t *testing.T, f guardFixture)
		policy func(t *testing.T, f guardFixture) ReplacePolicy
		allow  bool
	}
	none := func(*testing.T, guardFixture) {}
	fixed := func(p ReplacePolicy) func(*testing.T, guardFixture) ReplacePolicy {
		return func(*testing.T, guardFixture) ReplacePolicy { return p }
	}
	recordedAt := func(m Mode) func(*testing.T, guardFixture) ReplacePolicy {
		return func(_ *testing.T, f guardFixture) ReplacePolicy { return Recorded{Mode: m, SourcePath: f.old} }
	}
	recordedCopyOfDst := func(t *testing.T, f guardFixture) ReplacePolicy {
		h, err := HashTree(f.dst)
		if err != nil {
			t.Fatal(err)
		}
		return Recorded{Mode: ModeCopy, SourceHash: h, SourcePath: f.old}
	}
	staleCopy := fixed(Recorded{Mode: ModeCopy, SourceHash: Digest("sha256-" + fmt.Sprintf("%064d", 7)), SourcePath: "/x"})
	realDir := func(t *testing.T, f guardFixture) {
		writeTree(t, f.dst, map[string]string{"SKILL.md": "mine", "notes/a.md": "a"})
	}
	realFile := func(t *testing.T, f guardFixture) {
		writeTree(t, filepath.Dir(f.dst), map[string]string{"demo": "a file"})
	}
	var cells []cell
	for _, p := range []ReplacePolicy{NoClobber{}, Recorded{Mode: ModeSymlink, SourcePath: "/x"}, Recorded{Mode: ModeCopy, SourcePath: "/x"}, UserConfirmed{}} {
		cells = append(cells, cell{"absent", Absent, none, fixed(p), true})
	}
	for kind, link := range dirLinkKinds() {
		toSrc := func(t *testing.T, f guardFixture) { link(t, f.src, f.dst) }
		toOld := func(t *testing.T, f guardFixture) { link(t, f.old, f.dst) }
		toOther := func(t *testing.T, f guardFixture) { link(t, f.other, f.dst) }
		dangling := func(t *testing.T, f guardFixture) {
			link(t, f.old, f.dst)
			if err := os.RemoveAll(f.old); err != nil {
				t.Fatal(err)
			}
		}
		k := string(kind)
		cells = append(cells,
			cell{k + " to the source", LinkToSource, toSrc, fixed(NoClobber{}), true},
			cell{k + " to the source", LinkToSource, toSrc, recordedAt(ModeSymlink), true},
			cell{k + " to the source", LinkToSource, toSrc, fixed(Recorded{Mode: ModeCopy, SourcePath: "/x"}), true},
			cell{k + " to the source", LinkToSource, toSrc, fixed(UserConfirmed{}), true},
			cell{k + " elsewhere", ForeignLink, toOther, fixed(NoClobber{}), false},
			cell{k + " to the old store, recorded symlink", ForeignLink, toOld, recordedAt(ModeSymlink), true},
			cell{k + " to the old store, recorded junction", ForeignLink, toOld, recordedAt(ModeJunction), true},
			cell{k + " elsewhere, recorded symlink", ForeignLink, toOther, recordedAt(ModeSymlink), false},
			cell{k + " to the old store, recorded copy", ForeignLink, toOld, recordedAt(ModeCopy), false},
			cell{k + " dangling at the recorded source", ForeignLink, dangling, recordedAt(ModeSymlink), true},
			cell{k + " dangling", ForeignLink, dangling, fixed(NoClobber{}), false},
			cell{k + " elsewhere", ForeignLink, toOther, fixed(UserConfirmed{}), true},
		)
	}
	cells = append(cells,
		cell{"real dir", RealDir, realDir, fixed(NoClobber{}), false},
		cell{"real dir as copied", RealDir, realDir, recordedCopyOfDst, true},
		cell{"real dir edited since the copy", RealDir, realDir, staleCopy, false},
		cell{"real dir, recorded symlink", RealDir, realDir, recordedAt(ModeSymlink), false},
		cell{"real dir, recorded junction", RealDir, realDir, recordedAt(ModeJunction), false},
		cell{"real dir", RealDir, realDir, fixed(UserConfirmed{}), true},
		cell{"real file", RealFile, realFile, fixed(NoClobber{}), false},
		cell{"real file, recorded copy", RealFile, realFile, fixed(Recorded{Mode: ModeCopy, SourceHash: Digest("sha256-" + fmt.Sprintf("%064d", 7)), SourcePath: "/x"}), false},
		cell{"real file, recorded symlink", RealFile, realFile, recordedAt(ModeSymlink), false},
		cell{"real file", RealFile, realFile, fixed(UserConfirmed{}), true},
	)
	covered := map[string]bool{}
	for _, c := range cells {
		f := newGuardFixture(t)
		c.setup(t, f)
		p := c.policy(t, f)
		key := c.state.String() + " x " + policyKind(p)
		covered[key] = true
		t.Run(key+"/"+c.name, func(t *testing.T) {
			before := readTree(t, f.home)
			o, err := Authorize(f.dst, f.src, p)
			if o.State != c.state {
				t.Errorf("state = %s, want %s", o.State, c.state)
			}
			var ce *ConflictError
			switch {
			case c.allow && err != nil:
				t.Errorf("Authorize = %v, want it allowed", err)
			case !c.allow && !errors.As(err, &ce):
				t.Errorf("Authorize = %v, want a *ConflictError", err)
			case !c.allow && ce.State != c.state:
				t.Errorf("ConflictError.State = %s, want %s", ce.State, c.state)
			}
			assertTree(t, f.home, before)
		})
	}
	if len(covered) != 15 {
		t.Errorf("the table covers %d of the 15 cells: %v", len(covered), covered)
	}
}

func TestOwnershipGuard_ClassifiesLinksWithLstat(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(string(kind), func(t *testing.T) {
			f := newGuardFixture(t)
			link(t, f.other, f.dst)
			o, err := Inspect(f.dst, f.src)
			if err != nil || o.State != ForeignLink || !samePath(o.LinkTarget, f.other) {
				t.Errorf("Inspect of a %s to a real directory = %+v, %v; want a ForeignLink to %s", kind, o, err, f.other)
			}
			if err := os.Remove(f.dst); err != nil {
				t.Fatal(err)
			}
			link(t, f.src, f.dst)
			if o, err := Inspect(f.dst, f.src); err != nil || o.State != LinkToSource {
				t.Errorf("Inspect of a %s to the source = %+v, %v; want LinkToSource", kind, o, err)
			}
			if o, err := Inspect(f.dst, f.old); err != nil || o.State != ForeignLink {
				t.Errorf("Inspect of a %s to the source, asked about another source = %+v, %v; want ForeignLink", kind, o, err)
			}
		})
	}
}

func TestOwnershipGuard_RefusesOverlappingSourceAndTarget(t *testing.T) {
	home := testHome(t)
	skills := filepath.Join(home, ".claude", "skills")
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	cases := []struct{ name, dst, src string }{
		{"same path", src, src},
		{"source inside the target", filepath.Join(skills, "demo"), filepath.Join(skills, "demo", "inner")},
		{"target inside the source", filepath.Join(src, "nested"), src},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var oe *OverlapError
			if _, err := Authorize(c.dst, c.src, UserConfirmed{}); !errors.As(err, &oe) {
				t.Errorf("Authorize(%s, %s) = %v, want an *OverlapError", c.dst, c.src, err)
			}
		})
	}
	for kind, link := range dirLinkKinds() {
		t.Run("target dir linked into the source/"+string(kind), func(t *testing.T) {
			home := testHome(t)
			src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
			link(t, src, filepath.Join(home, ".claude", "skills"))
			var oe *OverlapError
			if _, err := Authorize(filepath.Join(home, ".claude", "skills", "demo"), src, UserConfirmed{}); !errors.As(err, &oe) {
				t.Errorf("Authorize through a %s into the source = %v, want an *OverlapError", kind, err)
			}
		})
	}
}

func TestOwnershipGuard_NilPolicyIsRefused(t *testing.T) {
	f := newGuardFixture(t)
	if _, err := Authorize(f.dst, f.src, nil); err == nil {
		t.Error("Authorize with no policy = nil error")
	}
}
