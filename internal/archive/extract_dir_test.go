package archive

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io/fs"
	"maps"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func packed(t *testing.T, files map[string]string) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: int64(len(files[name])), Mode: 0o644}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(files[name])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return bytes.NewReader(buf.Bytes())
}

func filesOn(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	if err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		files[filepath.ToSlash(rel)] = string(data)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return files
}

func TestSafeExtractDir_ADirectoryThatIsNotThereLeavesTheOldPackage(t *testing.T) {
	root := t.TempDir()
	dest := filepath.Join(root, "pkg", "sub")
	if err := os.MkdirAll(dest, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "old"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{"nope": "not in the package", "su": "not in the package", "SUB": "not in the package", "sub/f": "not a directory", "../pkg": "not in the package"} {
		_, err := SafeExtractDir(packed(t, map[string]string{"top": "t", "sub/f": "f"}), dest, dir, Limits{})
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), dir) {
			t.Errorf("%q: %v, want %q", dir, err, want)
		}
		if got := filesOn(t, root); !maps.Equal(got, map[string]string{"pkg/sub/old": "old"}) {
			t.Errorf("%q left %v", dir, got)
		}
	}
}

func TestSafeExtractDir_WritesTheDirectoryAloneProperty(t *testing.T) {
	r := rand.New(rand.NewSource(62))
	names := []string{"a", "ab", "b", "a.b"}
	taken := 0
	for i := 0; i < 250; i++ {
		files := map[string]string{}
		for n := 1 + r.Intn(6); n > 0; n-- {
			p := "f"
			for d := r.Intn(4); d > 0; d-- {
				p = names[r.Intn(len(names))] + "/" + p
			}
			files[p] = p
		}
		dir := names[r.Intn(len(names))]
		if r.Intn(2) == 0 {
			dir += "/" + names[r.Intn(len(names))]
		}
		want := map[string]string{}
		for p, body := range files {
			if strings.HasPrefix(p, dir+"/") {
				want["out/pkg/"+p[len(dir)+1:]] = body
			}
		}
		root := t.TempDir()
		got, err := SafeExtractDir(packed(t, files), filepath.Join(root, "out", "pkg"), dir, Limits{})
		if (err == nil) != (len(want) > 0) {
			t.Fatalf("%q of %v: %v", dir, files, err)
		}
		if on := filesOn(t, root); !maps.Equal(on, want) {
			t.Fatalf("%q of %v wrote %v, want %v", dir, files, on, want)
		}
		if err == nil {
			taken++
			if len(got.Files) != len(want) {
				t.Fatalf("%q of %v reports %v", dir, files, got.Files)
			}
		}
	}
	if taken < 40 || taken > 230 {
		t.Fatalf("the generated archives are one-sided: %d of 250 taken", taken)
	}
}
