package authoring

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPackageEditEncodingPreservesOriginal(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for _, path := range []string{"apm.yml", "marketplace.yml"} {
		dir := t.TempDir()
		for range 32 {
			data := fmt.Sprintf("name: demo\nowner: acme\npackages:\n  - name: tool\n    source: ./tool\n# %d\n", rng.Int())
			if path == "apm.yml" {
				data = "marketplace:\n  " + strings.ReplaceAll(data, "\n", "\n  ")
			}
			for _, prefix := range []string{"\xff\xfe", "\xfe\xff", "\x80", "\ufeff"} {
				writeFile(t, dir, path, prefix+data)
				_, err := RemovePackage(dir, "tool")
				if prefix == "\ufeff" {
					if err != nil {
						t.Fatalf("%s with UTF-8 BOM: %v", path, err)
					}
					continue
				}
				if err == nil || !strings.Contains(err.Error(), "UTF-8") {
					t.Fatalf("%s with %q: %v", path, prefix, err)
				}
				if got, err := os.ReadFile(filepath.Join(dir, path)); err != nil || string(got) != prefix+data {
					t.Fatalf("%s changed or unreadable: %v", path, err)
				}
			}
		}
	}
}
