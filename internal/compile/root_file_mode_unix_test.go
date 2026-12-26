//go:build !windows

package compile

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/apm-go/apm/internal/manifest"
)

func withUmask(t *testing.T, umask int) {
	t.Helper()
	old := syscall.Umask(umask)
	t.Cleanup(func() { syscall.Umask(old) })
}

func permOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

func compileBoth(t *testing.T, dir string) (*Result, ClaudeMD) {
	t.Helper()
	result, err := Run(dir, &manifest.Manifest{})
	if err != nil {
		t.Fatal(err)
	}
	claude, err := WriteClaudeMD(dir)
	if err != nil {
		t.Fatal(err)
	}
	return result, claude
}

func TestRootFilesAreReadableByOthersUnlessTheUmaskSaysNo(t *testing.T) {
	for umask, fresh := range map[int]os.FileMode{0o022: 0o644, 0o077: 0o600, 0o002: 0o644, 0o027: 0o640} {
		t.Run(fmt.Sprintf("umask %03o", umask), func(t *testing.T) {
			dir := projectWithInstruction(t)
			withUmask(t, umask)
			agents, claude := filepath.Join(dir, "AGENTS.md"), filepath.Join(dir, "CLAUDE.md")
			compileBoth(t, dir)
			if got := permOf(t, agents); got != fresh {
				t.Errorf("new AGENTS.md has mode %o, want %o", got, fresh)
			}
			if got := permOf(t, claude); got != fresh {
				t.Errorf("new CLAUDE.md has mode %o, want %o", got, fresh)
			}

			for before, want := range map[os.FileMode]os.FileMode{0o600: fresh, 0o640: 0o640, 0o664: 0o664, 0o644: 0o644, 0o444: 0o444} {
				for _, changed := range []bool{true, false} {
					if changed {
						mkFile(t, dir, ".apm/instructions/a.instructions.md", fmt.Sprintf("Body %o.\n", before))
					}
					for _, path := range []string{agents, claude} {
						if err := os.Chmod(path, before); err != nil {
							t.Fatal(err)
						}
					}
					result, wroteClaude := compileBoth(t, dir)
					if result.Wrote != changed || wroteClaude.Wrote {
						t.Errorf("wrote AGENTS.md %v and CLAUDE.md %v, want %v and false", result.Wrote, wroteClaude.Wrote, changed)
					}
					if got := permOf(t, agents); got != want {
						t.Errorf("AGENTS.md of mode %o has mode %o (changed %v), want %o", before, got, changed, want)
					}
					if got := permOf(t, claude); got != want {
						t.Errorf("CLAUDE.md of mode %o has mode %o, want %o", before, got, want)
					}
				}
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".*.tmp")); len(left) > 0 {
				t.Errorf("temporary files left: %v", left)
			}
		})
	}
}

func TestRootFilesOfTheUserKeepTheirMode(t *testing.T) {
	dir := projectWithInstruction(t)
	withUmask(t, 0o022)
	mkFile(t, dir, "AGENTS.md", "my own rules\n")
	mkFile(t, dir, "CLAUDE.md", "my notes\n@AGENTS.md\n")
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if err := os.Chmod(filepath.Join(dir, name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	compileBoth(t, dir)
	for _, name := range []string{"AGENTS.md", "CLAUDE.md"} {
		if got := permOf(t, filepath.Join(dir, name)); got != 0o600 {
			t.Errorf("%s has mode %o, want 600", name, got)
		}
	}
}

func TestAgentsMDKeepsItsGroup(t *testing.T) {
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	other := -1
	for _, g := range groups {
		if g != os.Getegid() {
			other = g
		}
	}
	if os.Geteuid() == 0 {
		other = 12345
	}
	if other < 0 {
		t.Skip("the user is in one group")
	}
	dir := projectWithInstruction(t)
	path := filepath.Join(dir, "AGENTS.md")
	compileBoth(t, dir)
	if err := os.Chown(path, -1, other); err != nil {
		t.Fatal(err)
	}
	mkFile(t, dir, ".apm/instructions/a.instructions.md", "Body B.\n")
	compileBoth(t, dir)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := int(info.Sys().(*syscall.Stat_t).Gid); got != other {
		t.Errorf("AGENTS.md has group %d, want %d", got, other)
	}
}
