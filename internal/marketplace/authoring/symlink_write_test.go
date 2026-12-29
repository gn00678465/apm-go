package authoring

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMarketplaceEdits_PreserveSymlinkAndUpdateTarget(t *testing.T) {
	const base = "name: p\nversion: 1.0.0\ndescription: d\nmarketplace:\n  owner:\n    name: o\n  packages:\n    - name: a\n      source: ./a\n"
	const migrateBase = "name: p\nversion: 1.0.0\ndescription: d\n"
	const legacy = "name: mk\ndescription: d\nversion: 1.0.0\nowner:\n  name: o\npackages:\n  - name: a\n    source: ./a\n"

	cases := []struct {
		name  string
		seed  string
		setup func(t *testing.T, dir string)
		edit  func(dir string) error
		check string
	}{
		{
			name: "package add",
			seed: base,
			setup: func(t *testing.T, dir string) {
				if err := os.MkdirAll(filepath.Join(dir, "c"), 0o755); err != nil {
					t.Fatal(err)
				}
				writeFile(t, dir, filepath.Join("c", "apm.yml"), "name: c\nversion: 1.0.0\n")
			},
			edit: func(dir string) error {
				_, _, err := AddPackage(dir, "./c", AddOptions{Name: "c", NoVerify: true}, panicLister{})
				return err
			},
			check: "name: c",
		},
		{
			name: "package set",
			seed: base,
			edit: func(dir string) error {
				_, err := SetPackage(dir, "a", SetOptions{Tags: []string{"x"}}, panicLister{})
				return err
			},
			check: "tags: [x]",
		},
		{
			name: "package remove",
			seed: base,
			edit: func(dir string) error {
				_, err := RemovePackage(dir, "a")
				return err
			},
			check: "packages: []",
		},
		{
			name: "migrate",
			seed: migrateBase,
			setup: func(t *testing.T, dir string) {
				writeFile(t, dir, "marketplace.yml", legacy)
			},
			edit: func(dir string) error {
				_, err := Migrate(dir, MigrateOptions{Force: true})
				return err
			},
			check: "marketplace:",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			proj := filepath.Join(root, "proj")
			shared := filepath.Join(root, "shared")
			if err := os.MkdirAll(proj, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(shared, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(filepath.Join(proj, "a"), 0o755); err != nil {
				t.Fatal(err)
			}
			if tc.setup != nil {
				tc.setup(t, proj)
			}
			realPath := filepath.Join(shared, "real.yml")
			if err := os.WriteFile(realPath, []byte(tc.seed), 0o640); err != nil {
				t.Fatal(err)
			}
			relTarget := filepath.Join("..", "shared", "real.yml")
			linkPath := filepath.Join(proj, "apm.yml")
			if err := os.Symlink(relTarget, linkPath); err != nil {
				t.Skipf("cannot create symlink: %v", err)
			}

			if err := tc.edit(proj); err != nil {
				t.Fatal(err)
			}

			gotLink, err := os.Readlink(linkPath)
			if err != nil {
				t.Fatalf("apm.yml is no longer a symlink: %v", err)
			}
			if gotLink != relTarget {
				t.Errorf("symlink target = %q, want %q", gotLink, relTarget)
			}
			gotBody, err := os.ReadFile(realPath)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(gotBody), tc.check) {
				t.Errorf("target file missing %q:\n%s", tc.check, gotBody)
			}
			if runtime.GOOS != "windows" {
				info, err := os.Stat(realPath)
				if err != nil {
					t.Fatal(err)
				}
				if info.Mode().Perm() != 0o640 {
					t.Errorf("target mode = %o, want 640", info.Mode().Perm())
				}
			}
			assertNoTempFiles(t, proj)
			assertNoTempFiles(t, shared)
		})
	}
}

func TestWriteFileKeepingModeAndOwner_ChainedAndDanglingSymlinks(t *testing.T) {
	t.Run("chained symlinks update final target", func(t *testing.T) {
		dir := t.TempDir()
		realPath := filepath.Join(dir, "real.yml")
		if err := os.WriteFile(realPath, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		mid := filepath.Join(dir, "mid.yml")
		top := filepath.Join(dir, "apm.yml")
		if err := os.Symlink("real.yml", mid); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		if err := os.Symlink("mid.yml", top); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		if err := WriteFileKeepingModeAndOwner(top, []byte("new")); err != nil {
			t.Fatal(err)
		}
		if target, err := os.Readlink(top); err != nil || target != "mid.yml" {
			t.Errorf("top symlink = %q, %v", target, err)
		}
		if target, err := os.Readlink(mid); err != nil || target != "real.yml" {
			t.Errorf("mid symlink = %q, %v", target, err)
		}
		assertFile(t, dir, "real.yml", "new")
		assertNoTempFiles(t, dir)
	})

	t.Run("dangling symlink fails without removing link", func(t *testing.T) {
		dir := t.TempDir()
		top := filepath.Join(dir, "apm.yml")
		if err := os.Symlink("missing.yml", top); err != nil {
			t.Skipf("cannot create symlink: %v", err)
		}
		err := WriteFileKeepingModeAndOwner(top, []byte("new"))
		if err == nil || !strings.HasPrefix(err.Error(), "stat ") {
			t.Fatalf("error = %v, want stat error", err)
		}
		if target, err := os.Readlink(top); err != nil || target != "missing.yml" {
			t.Errorf("top symlink = %q, %v", target, err)
		}
		assertNoTempFiles(t, dir)
	})
}
