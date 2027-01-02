package deploy

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPartialWrite(t *testing.T) {
	root := t.TempDir()
	old := filepath.Join(root, "old")
	writeFiles(t, root, map[string]string{"path": "before"})
	if err := os.Link(filepath.Join(root, "path"), old); err != nil {
		t.Fatal(err)
	}
	if err := writeDeployed(root, "path", []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(old); err != nil || string(data) != "before" {
		t.Fatalf("old inode overwritten: %q %v", data, err)
	}
}

func TestPartialWriteReadOnly(t *testing.T) {
	root := t.TempDir()
	name := filepath.Join(root, "path")
	writeFiles(t, root, map[string]string{"path": "old"})
	if err := os.Chmod(name, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(name, 0o600)
	if err := writeDeployed(root, "path", []byte("new"), 0o644); err == nil {
		t.Fatal("replaced read-only file")
	}
	got, err := os.ReadFile(name)
	if err != nil || string(got) != "old" {
		t.Fatalf("old file: %q %v", got, err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("left temp: %v %v", entries, err)
	}
}

func TestPartialWriteSymlink(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"target": "before"})
	link := filepath.Join(root, "path")
	if err := os.Symlink("target", link); err != nil {
		t.Skip(err)
	}
	if err := writeDeployed(root, "path", []byte("after"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(root, "target")); err != nil || string(got) != "after" {
		t.Fatalf("target: %q %v", got, err)
	}
}
