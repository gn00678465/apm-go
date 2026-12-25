package deploy

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSkillPlacementProperty(t *testing.T) {
	type state struct {
		name                       string
		onDisk, same, project, own bool
	}
	states := []state{
		{name: "absent"},
		{name: "bundle's", onDisk: true, own: true},
		{name: "bundle's, deleted", own: true},
		{name: "project's", onDisk: true, project: true},
		{name: "project's, deleted", project: true},
		{name: "user's", onDisk: true},
		{name: "user's with the same bytes", onDisk: true, same: true},
	}
	rels := []string{"SKILL.md", "ref/a.md", "ref/b.md"}
	const dir = ".claude/skills/sk"
	differs := func(string) bool { return false }

	total := len(states) * len(states) * len(states)
	for n := range total {
		picked := []state{states[n%len(states)], states[n/len(states)%len(states)], states[n/len(states)/len(states)]}
		root := t.TempDir()
		m := &Managed{Paths: map[string]bool{}, Bundle: map[string]bool{}, Root: root}
		var recorded, there bool
		label := ""
		for i, st := range picked {
			label += fmt.Sprintf("%s: %s; ", rels[i], st.name)
			f := dir + "/" + rels[i]
			recorded = recorded || st.project || st.own
			there = there || st.onDisk
			if st.own || st.project {
				m.Paths[f] = true
			}
			if st.own {
				m.Bundle[f] = true
			}
			if st.onDisk {
				content := "OLD"
				if st.same {
					content = "NEW " + rels[i]
				}
				abs := filepath.Join(root, filepath.FromSlash(f))
				if err := errors.Join(os.MkdirAll(filepath.Dir(abs), 0o755), os.WriteFile(abs, []byte(content), 0o644)); err != nil {
					t.Fatal(err)
				}
			}
		}
		want := placeWrite
		if there && !recorded {
			want = placeSkip
		}
		if got := newUnmanagedGuard(m).skill("dep", dir, rels, differs); got != want {
			t.Errorf("%splacement %d, want %d", label, got, want)
		}
	}
}

func TestSkillDirectoryIsManaged(t *testing.T) {
	const dir = ".claude/skills/sk"
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, filepath.FromSlash(dir)), 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(root, ".claude", "SKILLS"))
	folds := err == nil
	tests := []struct {
		record          string
		bundle, managed bool
	}{
		{dir, false, true},
		{dir, true, true},
		{dir + "/SKILL.md", false, true},
		{dir + "/ref/a.md", true, true},
		{dir + "2/SKILL.md", true, false},
		{".claude/skills/other/SKILL.md", true, false},
		{".claude/skills", true, false},
		{".claude/agents/sk.md", true, false},
		{".agents/skills/sk/SKILL.md", true, false},
		{".claude/SKILLS/sk/SKILL.md", true, folds},
		{".claude/skills/SK/SKILL.md", true, folds},
		{".claude/skills/SK/SKILL.md", false, false},
	}
	for _, tt := range tests {
		m := &Managed{Paths: map[string]bool{tt.record: true}, Bundle: map[string]bool{}, Root: root}
		if tt.bundle {
			m.Bundle[tt.record] = true
		}
		if got := newUnmanagedGuard(m).managedDir(dir); got != tt.managed {
			t.Errorf("the lock records %s (bundle: %v): managed %v, want %v", tt.record, tt.bundle, got, tt.managed)
		}
	}
}

func TestPlaceFile_HookOverTheFileOfTheUser(t *testing.T) {
	root := t.TempDir()
	old := activeDeployMode.unmanaged
	t.Cleanup(func() { activeDeployMode.unmanaged = old })
	activeDeployMode.unmanaged = newUnmanagedGuard(&Managed{Paths: map[string]bool{}, Root: root})
	for f, want := range map[string]placement{".codex/hooks.json": placeWrite, ".github/hooks/p-h.json": placeSkip} {
		abs := filepath.Join(root, filepath.FromSlash(f))
		if err := errors.Join(os.MkdirAll(filepath.Dir(abs), 0o755), os.WriteFile(abs, []byte("MINE"), 0o644)); err != nil {
			t.Fatal(err)
		}
		if got := placeFile(Primitive{Type: TypeHooks, Name: "h"}, f); got != want {
			t.Errorf("%s: placement %d, want %d", f, got, want)
		}
	}
}
