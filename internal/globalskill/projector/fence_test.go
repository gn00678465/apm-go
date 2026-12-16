package projector

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

type fenceFixture struct {
	home, store, object, src, entry, linksrc string
}

func newFenceFixture(t *testing.T, link func(t *testing.T, target, link string)) fenceFixture {
	t.Helper()
	home := testHome(t)
	f := fenceFixture{home: home, store: filepath.Join(home, ".apm", "global")}
	f.object = filepath.Join(f.store, "objects", "demo", "sha256-a")
	writeTree(t, f.object, map[string]string{"SKILL.md": "A"})
	f.src = filepath.Join(f.store, "objects", "demo", "sha256-b")
	writeTree(t, f.src, map[string]string{"SKILL.md": "B"})
	f.entry = filepath.Join(home, ".claude", "skills", "demo")
	link(t, f.object, f.entry)
	f.linksrc = filepath.Join(home, "dev", "mine")
	writeTree(t, f.linksrc, map[string]string{"SKILL.md": "M"})
	return f
}

func (f fenceFixture) driver(t *testing.T, skillsDir string) Driver {
	t.Helper()
	reg, err := NewTargetRegistry(f.home, map[TargetKey]string{TargetClaude: skillsDir})
	if err != nil {
		t.Fatal(err)
	}
	return NewDriver(reg, func() bool { return true })
}

func TestLocate_ALinkOnTheWayIsAStepAndSoIsWhereItLeads(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(string(kind), func(t *testing.T) {
			home := testHome(t)
			real := filepath.Join(home, "real")
			writeTree(t, real, map[string]string{"x": ""})
			alias := filepath.Join(home, "alias")
			link(t, real, alias)
			tr, err := Locate(filepath.Join(alias, "sub", "demo"))
			if err != nil {
				t.Fatal(err)
			}
			want := []string{alias, real, filepath.Join(real, "sub"), filepath.Join(real, "sub", "demo")}
			for _, w := range want {
				found := false
				for _, s := range tr.Steps {
					found = found || samePath(s, w)
				}
				if !found {
					t.Errorf("steps %v miss %s", tr.Steps, w)
				}
			}
			if !samePath(tr.At(), filepath.Join(real, "sub", "demo")) {
				t.Errorf("At = %s", tr.At())
			}
		})
	}
}

func TestLocate_TheLastLinkIsNotFollowed(t *testing.T) {
	home := testHome(t)
	real := filepath.Join(home, "real")
	writeTree(t, real, map[string]string{"x": ""})
	link := filepath.Join(home, "skills", "demo")
	makeSymlink(t, real, link)
	tr, err := Locate(link)
	if err != nil {
		t.Fatal(err)
	}
	if !samePath(tr.At(), link) {
		t.Errorf("At = %s, want the link itself", tr.At())
	}
	got, err := Resolve(link)
	if err != nil || !samePath(got, real) {
		t.Errorf("Resolve = %s, %v", got, err)
	}
}

func TestLocate_ALoopIsAnError(t *testing.T) {
	home := testHome(t)
	loop := filepath.Join(home, "loop")
	makeSymlink(t, loop, loop)
	if _, err := Locate(filepath.Join(loop, "demo")); err == nil {
		t.Fatal("Locate through a self-loop returned no error")
	}
}

func TestFenceCheck_DestinationsThatReachWhatApmGoMustNotWrite(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		cases := map[string]func(t *testing.T, f fenceFixture) (string, Fence){
			"under an entry linked into the store": func(t *testing.T, f fenceFixture) (string, Fence) {
				return filepath.Join(f.entry, "sub", "demo"), Fence{Store: f.store}
			},
			"under a known entry": func(t *testing.T, f fenceFixture) (string, Fence) {
				return filepath.Join(f.entry, "sub", "demo"), Fence{Entries: []string{f.entry}}
			},
			"under the own old entry": func(t *testing.T, f fenceFixture) (string, Fence) {
				return filepath.Join(f.entry, "sub", "demo"), Fence{Own: []string{f.entry}}
			},
			"through two links into the store": func(t *testing.T, f fenceFixture) (string, Fence) {
				mid := filepath.Join(f.home, "mid")
				link(t, f.entry, mid)
				outer := filepath.Join(f.home, "outer")
				link(t, mid, outer)
				return filepath.Join(outer, "sub", "demo"), Fence{Store: f.store}
			},
			"through an alias of the skills directory into a local-link source": func(t *testing.T, f fenceFixture) (string, Fence) {
				entry := filepath.Join(f.home, ".claude", "skills", "mine")
				link(t, f.linksrc, entry)
				alias := filepath.Join(f.home, "alias")
				link(t, filepath.Dir(entry), alias)
				return filepath.Join(alias, "mine", "sub", "demo"), Fence{Sources: []string{f.linksrc}}
			},
			"through an alias of the entry into a local-link source": func(t *testing.T, f fenceFixture) (string, Fence) {
				entry := filepath.Join(f.home, ".claude", "skills", "mine")
				link(t, f.linksrc, entry)
				alias := filepath.Join(f.home, "alias")
				link(t, entry, alias)
				return filepath.Join(alias, "sub", "demo"), Fence{Entries: []string{entry}}
			},
			"another key's entry itself": func(t *testing.T, f fenceFixture) (string, Fence) {
				return f.entry, Fence{Entries: []string{f.entry}}
			},
			"a path that holds the store": func(t *testing.T, f fenceFixture) (string, Fence) {
				return filepath.Join(f.home, ".apm"), Fence{Store: f.store}
			},
			"a path with .. into the store": func(t *testing.T, f fenceFixture) (string, Fence) {
				return filepath.Join(f.home, ".claude", "..", ".apm", "global", "objects", "x"), Fence{Store: f.store}
			},
		}
		for name, c := range cases {
			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				f := newFenceFixture(t, link)
				dst, fence := c(t, f)
				var re *ReservedError
				if err := fence.Check(dst); !errors.As(err, &re) {
					t.Fatalf("Check(%s) = %v, want a *ReservedError", dst, err)
				}
			})
		}
	}
}

func TestFenceCheck_TheOwnEntryItselfAndAnUnrelatedLoopPass(t *testing.T) {
	f := newFenceFixture(t, makeSymlink)
	loop := filepath.Join(f.home, "old")
	makeSymlink(t, loop, loop)
	other := filepath.Join(f.home, "elsewhere", "demo")
	fence := Fence{Store: f.store, Own: []string{f.entry}, Entries: []string{filepath.Join(loop, "demo"), other}, Sources: []string{f.linksrc}}
	if err := fence.Check(f.entry); err != nil {
		t.Errorf("Check(own entry) = %v", err)
	}
	if err := fence.Check(filepath.Join(f.home, "new", "demo")); err != nil {
		t.Errorf("Check(unrelated place) = %v", err)
	}
}

func TestFenceCheck_AStoreThatCannotBeResolvedIsRefused(t *testing.T) {
	home := testHome(t)
	loop := filepath.Join(home, "loop")
	makeSymlink(t, loop, loop)
	if err := (Fence{Store: filepath.Join(loop, "global")}).Check(filepath.Join(home, "skills", "demo")); err == nil {
		t.Fatal("Check with a looping store returned no error")
	}
}

func TestFenceCheck_ACaseVariantOfTheStoreIsRefusedOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("file names ignore case on Windows only")
	}
	f := newFenceFixture(t, makeSymlink)
	dst := filepath.Join(strings.ToUpper(f.store), "OBJECTS", "x")
	var re *ReservedError
	if err := (Fence{Store: f.store}).Check(dst); !errors.As(err, &re) {
		t.Fatalf("Check(%s) = %v, want a *ReservedError", dst, err)
	}
}

func TestProject_ADestinationThroughALinkIntoTheStoreWritesNothing(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		for name, fence := range map[string]func(f fenceFixture) Fence{
			"the store":     func(f fenceFixture) Fence { return Fence{Store: f.store} },
			"a known entry": func(f fenceFixture) Fence { return Fence{Entries: []string{f.entry}} },
		} {
			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				f := newFenceFixture(t, link)
				before := readTree(t, f.store)
				r := Request{Target: TargetClaude, Name: "demo", Source: f.src, Policy: UserConfirmed{}, Fence: fence(f)}
				_, err := f.driver(t, filepath.Join(f.entry, "sub")).Project(r)
				var re *ReservedError
				if !errors.As(err, &re) {
					t.Fatalf("Project = %v, want a *ReservedError", err)
				}
				if got := readTree(t, f.store); !reflect.DeepEqual(got, before) {
					t.Errorf("the store changed:\nbefore %v\nafter  %v", before, got)
				}
				if _, err := os.Lstat(filepath.Join(f.object, "sub")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("a directory was made in the object: %v", err)
				}
			})
		}
	}
}

func TestProject_ADestinationThatIsTheOwnEntryIsNoReservation(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	dst := filepath.Join(home, ".claude", "skills", "demo")
	reg, err := NewTargetRegistry(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := NewDriver(reg, func() bool { return false }).Project(Request{Target: TargetClaude, Name: "demo", Source: src, Policy: NoClobber{}, Fence: Fence{Store: filepath.Join(home, ".apm", "global"), Own: []string{dst}, Entries: []string{filepath.Join(home, "elsewhere", "demo")}}})
	if err != nil || res.Path != dst {
		t.Fatalf("Project = %+v, %v", res, err)
	}
}

func TestProject_ADestinationThatHoldsTheStoreIsRefused(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	store := filepath.Join(home, "skills", "apm", "global")
	writeTree(t, store, map[string]string{"state.json": "{}"})
	reg, err := NewTargetRegistry(home, map[TargetKey]string{TargetClaude: filepath.Join(home, "skills")})
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewDriver(reg, func() bool { return false }).Project(Request{Target: TargetClaude, Name: "apm", Source: src, Policy: UserConfirmed{}, Fence: Fence{Store: store}})
	var re *ReservedError
	if !errors.As(err, &re) {
		t.Fatalf("Project = %v, want a *ReservedError", err)
	}
	if data, err := os.ReadFile(filepath.Join(store, "state.json")); err != nil || string(data) != "{}" {
		t.Errorf("the store holds %q, %v", data, err)
	}
}

func TestRemove_AnEntryInsideTheStoreIsRefused(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(string(kind), func(t *testing.T) {
			f := newFenceFixture(t, link)
			inner := filepath.Join(f.object, "sub", "demo")
			makeSymlink(t, f.src, inner)
			before := readTree(t, f.store)
			_, err := f.driver(t, filepath.Join(f.entry, "sub")).Remove(Request{Target: TargetClaude, Name: "demo", Source: f.src, Policy: UserConfirmed{}, Fence: Fence{Store: f.store, Own: []string{filepath.Join(f.entry, "sub", "demo")}}})
			var re *ReservedError
			if !errors.As(err, &re) {
				t.Fatalf("Remove = %v, want a *ReservedError", err)
			}
			if got := readTree(t, f.store); !reflect.DeepEqual(got, before) {
				t.Errorf("the store changed:\nbefore %v\nafter  %v", before, got)
			}
		})
	}
}
