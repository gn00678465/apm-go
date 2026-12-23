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
		{name: "user's", onDisk: true},
		{name: "user's with the same bytes", onDisk: true, same: true},
	}
	rels := []string{"SKILL.md", "ref/a.md", "ref/b.md"}
	const dir = ".claude/skills/sk"
	writes := func(rel string) ([]byte, error) { return []byte("NEW " + rel), nil }
	differs := func(string) bool { return false }

	total := len(states) * len(states) * len(states)
	for n := range total {
		picked := []state{states[n%len(states)], states[n/len(states)%len(states)], states[n/len(states)/len(states)]}
		root := t.TempDir()
		m := &Managed{Paths: map[string]bool{}, Bundle: map[string]bool{}, Root: root}
		var project, bundled, users, there bool
		label := ""
		for i, st := range picked {
			label += fmt.Sprintf("%s: %s; ", rels[i], st.name)
			f := dir + "/" + rels[i]
			project = project || st.project
			bundled = bundled || st.own
			users = users || st.onDisk && !st.same && !st.own && !st.project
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
		if there && !project && (users || !bundled) {
			want = placeSkip
		}
		if got := newUnmanagedGuard(m).skill("dep", dir, rels, writes, differs); got != want {
			t.Errorf("%splacement %d, want %d", label, got, want)
		}
	}
}
