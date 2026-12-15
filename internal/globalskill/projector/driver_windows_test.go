package projector

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDriver_ALockedCopyStaysUntilItCanBeSwapped(t *testing.T) {
	home := testHome(t)
	old := skillSource(t, home, "old", map[string]string{"SKILL.md": "v1"})
	src := skillSource(t, home, "new", map[string]string{"SKILL.md": "v2"})
	d := testDriver(t, home, false)
	first, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: old, Policy: NoClobber{}})
	if err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(filepath.Join(first.Path, "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	recorded := Recorded{Mode: ModeCopy, SourceHash: first.SourceHash, SourcePath: old}
	_, err = d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: recorded})
	held.Close()
	if err == nil {
		t.Fatal("Project over a copy with an open file = nil error")
	}
	assertTree(t, first.Path, map[string]string{"SKILL.md": "v1"})
	assertNoStaging(t, filepath.Dir(first.Path))
	res, err := d.Project(Request{Target: TargetAntigravity, Name: "demo", Source: src, Policy: recorded})
	if err != nil || !res.Changed {
		t.Fatalf("Project once the file is closed = %+v, %v", res, err)
	}
	assertTree(t, res.Path, map[string]string{"SKILL.md": "v2"})
}
