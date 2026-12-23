package projector

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCreateJunction_ReadsBackAndRemovesOnlyTheLink(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "body", "docs/a.md": "a"})
	link := filepath.Join(home, "j")
	if err := createJunction(src, link); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(link)
	if err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("Lstat of the junction = %v, %v; want ModeSymlink under winsymlink=0", info, err)
	}
	if m, err := linkMode(link); err != nil || m != ModeJunction {
		t.Errorf("linkMode = %s, %v; want junction", m, err)
	}
	if got, err := os.Readlink(link); err != nil || got != src {
		t.Errorf("Readlink = %q, %v; want %q", got, err, src)
	}
	if data, err := os.ReadFile(filepath.Join(link, "docs", "a.md")); err != nil || string(data) != "a" {
		t.Errorf("reading through the junction = %q, %v", data, err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(link); !os.IsNotExist(err) {
		t.Errorf("the junction is still there: %v", err)
	}
	assertTree(t, src, map[string]string{"SKILL.md": "body", "docs/": "", "docs/a.md": "a"})
}

func TestCreateJunction_RefusesATargetOffADriveAndLeavesNothing(t *testing.T) {
	home := testHome(t)
	for _, target := range []string{`relative\dir`, `\\server\share\dir`} {
		link := filepath.Join(home, "j")
		if err := createJunction(target, link); err == nil {
			t.Errorf("createJunction(%q) = nil error", target)
		}
		if _, err := os.Lstat(link); !os.IsNotExist(err) {
			t.Errorf("createJunction(%q) left %s: %v", target, link, err)
		}
	}
}

func TestLinkMode_TellsASymlinkFromAJunction(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "x"})
	makeSymlink(t, src, filepath.Join(home, "s"))
	if m, err := linkMode(filepath.Join(home, "s")); err != nil || m != ModeSymlink {
		t.Errorf("linkMode of a symlink = %s, %v", m, err)
	}
	if _, err := linkMode(src); err == nil {
		t.Error("linkMode of a plain directory = nil error")
	}
}

func TestRecreateLink_KeepsTheKindOfTheLink(t *testing.T) {
	home := testHome(t)
	src := skillSource(t, home, "demo", map[string]string{"SKILL.md": "body"})
	from := map[Mode]string{ModeJunction: filepath.Join(home, "j"), ModeSymlink: filepath.Join(home, "s")}
	if err := createJunction(src, from[ModeJunction]); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, from[ModeSymlink]); err != nil {
		t.Skipf("no symlink on this machine: %v", err)
	}
	for mode, path := range from {
		link := path + "-again"
		if err := RecreateLink(path, link, src); err != nil {
			t.Fatal(err)
		}
		if got, err := linkMode(link); err != nil || got != mode {
			t.Errorf("RecreateLink of a %s made %s, %v", mode, got, err)
		}
		if target, err := os.Readlink(link); err != nil || target != src {
			t.Errorf("RecreateLink of a %s points at %q, %v; want %q", mode, target, err, src)
		}
	}
	if err := RecreateLink(filepath.Join(home, "absent"), filepath.Join(home, "x"), src); err == nil {
		t.Error("RecreateLink of a missing link = nil error")
	}
}
