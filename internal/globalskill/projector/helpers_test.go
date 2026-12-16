package projector

import (
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
)

func testHome(t *testing.T) string {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(base, "home")
	if err := os.Mkdir(home, 0o755); err != nil {
		t.Fatal(err)
	}
	return home
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for rel, body := range files {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == dir {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			target, err := os.Readlink(p)
			out[rel+"@"] = target
			return err
		}
		if d.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		data, err := os.ReadFile(p)
		out[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertTree(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	if got := readTree(t, dir); !reflect.DeepEqual(got, want) {
		t.Errorf("%s holds %v, want %v", dir, got, want)
	}
}

func makeSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", link, target, err)
	}
}

func makeJunction(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := createJunction(target, link); err != nil {
		t.Fatalf("junction %s -> %s: %v", link, target, err)
	}
}

func dirLinkKinds() map[Mode]func(t *testing.T, target, link string) {
	kinds := map[Mode]func(t *testing.T, target, link string){ModeSymlink: makeSymlink}
	if runtime.GOOS == "windows" {
		kinds[ModeJunction] = makeJunction
	}
	return kinds
}

func mustRegistry(t *testing.T, home string) TargetRegistry {
	t.Helper()
	r, err := NewTargetRegistry(home, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func skillSource(t *testing.T, home, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(home, "src", name)
	writeTree(t, dir, files)
	return dir
}

func lstatKind(t *testing.T, p string) string {
	t.Helper()
	info, err := os.Lstat(p)
	switch {
	case os.IsNotExist(err):
		return "absent"
	case err != nil:
		t.Fatal(err)
	case info.Mode()&os.ModeSymlink != 0:
		m, err := linkMode(p)
		if err != nil {
			t.Fatal(err)
		}
		return string(m)
	case info.IsDir():
		return "dir"
	}
	return "file"
}
