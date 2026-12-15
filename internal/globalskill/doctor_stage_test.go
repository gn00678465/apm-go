package globalskill

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func TestDoctor_CleansOnlyTheStagingItOwns(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			env := newSvcEnv(t, true)
			skills := filepath.Join(env.home, ".claude", "skills")
			outside := filepath.Join(env.src, "outside")
			writeTree(t, outside, map[string]string{"keep.txt": "keep", "old/SKILL.md": "the user's"})
			onlyOld := filepath.Join(skills, projector.StagePrefix+"x")
			writeTree(t, filepath.Join(onlyOld, "old"), map[string]string{"SKILL.md": "the user's old"})
			empty := filepath.Join(skills, projector.StagePrefix+"y")
			if err := os.MkdirAll(empty, 0o755); err != nil {
				t.Fatal(err)
			}
			linked := filepath.Join(skills, projector.StagePrefix+"z")
			link(t, outside, linked)
			owned := filepath.Join(skills, projector.StagePrefix+"ours")
			writeTree(t, filepath.Join(owned, "old"), map[string]string{"SKILL.md": "a left-over copy"})
			writeTree(t, owned, map[string]string{projector.StageMarker: ""})
			link(t, outside, filepath.Join(owned, "new"))
			storeLink := filepath.Join(env.svc.Paths.StagingDir(), "linked")
			link(t, outside, storeLink)
			storeDir := filepath.Join(env.svc.Paths.StagingDir(), "dir")
			writeTree(t, storeDir, map[string]string{"x": "x"})
			link(t, outside, filepath.Join(storeDir, "inner"))
			outsideBefore := homeSnapshot(outside)

			rep, err := env.svc.Doctor(false)
			if err != nil {
				t.Fatal(err)
			}
			if want := []string{owned, storeDir, storeLink}; !slices.Equal(rep.Leftovers, want) {
				t.Errorf("leftovers = %v, want %v", rep.Leftovers, want)
			}
			if want := []string{onlyOld, empty, linked}; !slices.Equal(rep.Unowned, want) {
				t.Errorf("unowned = %v, want %v", rep.Unowned, want)
			}
			rep, err = env.svc.Doctor(true)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Warnings) != 0 {
				t.Errorf("warnings = %v", rep.Warnings)
			}
			for _, p := range []string{owned, storeDir, storeLink} {
				if _, err := os.Lstat(p); !os.IsNotExist(err) {
					t.Errorf("leftover %s is still there: %v", p, err)
				}
			}
			if got, err := os.ReadFile(filepath.Join(onlyOld, "old", "SKILL.md")); err != nil || string(got) != "the user's old" {
				t.Errorf("--fix removed the user's %s: %q, %v", onlyOld, got, err)
			}
			for _, p := range []string{empty, linked} {
				if _, err := os.Lstat(p); err != nil {
					t.Errorf("--fix removed the user's %s: %v", p, err)
				}
			}
			if got := homeSnapshot(outside); !reflect.DeepEqual(got, outsideBefore) {
				t.Errorf("cleaning a leftover changed what a link pointed at:\nbefore %v\nafter  %v", outsideBefore, got)
			}
		})
	}
}

func TestInstall_LeavesNoStagingBehind(t *testing.T) {
	env := newSvcEnv(t, true)
	a := env.skillDir(t, "demo", map[string]string{"SKILL.md": "A"})
	env.install(t, Source{Type: SourceLocalCopy, Ref: a}, "demo", projector.TargetClaude)
	skills := filepath.Join(env.home, ".claude", "skills")
	entries, err := os.ReadDir(skills)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "demo" {
			t.Errorf("a projection left %s behind", e.Name())
		}
	}
}
