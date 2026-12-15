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
	if _, err := NewObjectStore(p).Ingest("demo", src); err == nil || !strings.Contains(err.Error(), "outside the package") {
		t.Fatalf("Ingest of a source with a junction out of it = %v", err)
	}
	inside := skillSource(t, map[string]string{"SKILL.md": "x", "docs/a.md": "a"})
	junction(t, filepath.Join(inside, "j"), filepath.Join(inside, "docs"))
	rev, err := NewObjectStore(p).Ingest("demo", inside)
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
