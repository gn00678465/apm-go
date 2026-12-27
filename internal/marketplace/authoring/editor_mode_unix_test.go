//go:build !windows

package authoring

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestEditsOfApmYMLKeepItsMode(t *testing.T) {
	const legacy = "name: demo\ndescription: d\nversion: 1.0.0\nowner:\n  name: me\npackages: []\n"
	const block = "name: demo\ndescription: d\nversion: 1.0.0\nmarketplace:\n  owner:\n    name: me\n  packages:\n    - name: old\n      source: ./old\n"
	tag := "v{version}"
	for name, tc := range map[string]struct {
		files map[string]string
		edit  func(dir string) error
	}{
		"package add": {map[string]string{"apm.yml": block}, func(dir string) error {
			_, _, err := AddPackage(dir, "./new", AddOptions{}, panicLister{})
			return err
		}},
		"package set": {map[string]string{"apm.yml": block}, func(dir string) error {
			_, err := SetPackage(dir, "old", SetOptions{TagPattern: &tag}, panicLister{})
			return err
		}},
		"package remove": {map[string]string{"apm.yml": block}, func(dir string) error {
			_, err := RemovePackage(dir, "old")
			return err
		}},
		"migrate": {map[string]string{"apm.yml": "name: demo\nversion: 1.0.0\n", "marketplace.yml": legacy}, func(dir string) error {
			_, err := Migrate(dir, MigrateOptions{})
			return err
		}},
	} {
		for _, mode := range []os.FileMode{0o644, 0o664, 0o600} {
			t.Run(name+" "+mode.String(), func(t *testing.T) {
				old := syscall.Umask(0o022)
				defer syscall.Umask(old)
				dir := t.TempDir()
				for file, content := range tc.files {
					if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
						t.Fatal(err)
					}
				}
				for _, pkg := range []string{"old", "new"} {
					if err := os.Mkdir(filepath.Join(dir, pkg), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				path := filepath.Join(dir, "apm.yml")
				if err := os.Chmod(path, mode); err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if err := tc.edit(dir); err != nil {
					t.Fatal(err)
				}
				after, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				info, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				if string(after) == string(before) || info.Mode().Perm() != mode {
					t.Errorf("mode %o after the edit, want %o; content changed: %v", info.Mode().Perm(), mode, string(after) != string(before))
				}
			})
		}
	}
}
