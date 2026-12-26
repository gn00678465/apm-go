package globalskill

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func junction(t *testing.T, link, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("mklink /J %s %s: %v: %s", link, target, err, out)
	}
}

func TestObjectStore_JunctionInSourceIsCheckedLikeASymlink(t *testing.T) {
	p := testPaths(t)
	src := skillSource(t, map[string]string{"SKILL.md": "x"})
	outside := filepath.Join(filepath.Dir(src), "outside")
	writeTree(t, outside, map[string]string{"secret.txt": "s"})
	junction(t, filepath.Join(src, "j"), outside)
	if _, _, err := NewObjectStore(p).Ingest("demo", src); err == nil || !strings.Contains(err.Error(), "outside the package") {
		t.Fatalf("Ingest of a source with a junction out of it = %v", err)
	}
	inside := skillSource(t, map[string]string{"SKILL.md": "x", "docs/a.md": "a"})
	junction(t, filepath.Join(inside, "j"), filepath.Join(inside, "docs"))
	rev, _, err := NewObjectStore(p).Ingest("demo", inside)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"SKILL.md": "x", "docs/": "", "docs/a.md": "a", "j/": "", "j/a.md": "a"}
	if got := readTree(t, p.ObjectDir("demo", rev)); !reflect.DeepEqual(got, want) {
		t.Errorf("object holds %v, want %v", got, want)
	}
}

func dirLinkKinds() map[string]func(t *testing.T, target, link string) {
	return map[string]func(t *testing.T, target, link string){
		"junction": func(t *testing.T, target, link string) { junction(t, link, target) },
		"symlink":  symlink,
	}
}

func TestDiscoverPackageSkills_ADirectoryLinkIsNoSkill(t *testing.T) {
	for kind, link := range dirLinkKinds() {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "pkg")
			writeTree(t, root, map[string]string{"skills/in/SKILL.md": "in", "docs/kept/SKILL.md": "kept"})
			writeTree(t, filepath.Join(base, "outside"), map[string]string{"SKILL.md": "out"})
			link(t, filepath.Join(base, "outside"), filepath.Join(root, "skills", "out"))
			link(t, filepath.Join(root, "docs", "kept"), filepath.Join(root, "skills", "near"))
			link(t, filepath.Join(base, "outside"), filepath.Join(root, "away"))
			link(t, filepath.Join(base, "outside"), filepath.Join(root, "skills", "leak", "inner"))
			symlink(t, filepath.Join(base, "outside", "SKILL.md"), filepath.Join(root, "skills", "leak", "SKILL.md"))
			got := DiscoverPackageSkills(root, Source{Ref: root})
			want := []SkillCandidate{{Name: "in", Subpath: "skills/in"}}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("candidates = %+v, want %+v", got, want)
			}
		})
	}
}
