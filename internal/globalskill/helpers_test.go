package globalskill

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/apm-go/apm/internal/globalskill/projector"
)

func testPaths(t *testing.T) Paths {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPaths(filepath.Join(base, "home", ".apm", "global"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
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
	entries, err := projector.ListTree(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Dir {
			out[e.Rel+"/"] = ""
			continue
		}
		data, err := os.ReadFile(e.Abs)
		if err != nil {
			t.Fatal(err)
		}
		out[e.Rel] = string(data)
	}
	return out
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" {
			t.Skipf("cannot create a symlink on this account: %v", err)
		}
		t.Fatal(err)
	}
}

func staleTempFiles(t *testing.T, dir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(dir, ".apm-*.tmp"))
	if err != nil {
		t.Fatal(err)
	}
	return matches
}
