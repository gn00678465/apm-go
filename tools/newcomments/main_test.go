package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func TestNewComments(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "maintenance.auto=false", "-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run("init", "-q", "-b", "main")
	write("a.go", "package a\n\n// kept\nvar x = 1\n\n// stale\nvar y = 2\n")
	write("gone.go", "package a\n\n// moved\nvar z = 3\n")
	run("add", ".")
	run("commit", "-q", "-m", "base")
	run("switch", "-q", "-c", "work")

	write("a.go", "package a\r\n\r\nvar x = 1\r\n\r\n// kept\r\nvar y = 2\r\n")
	write("b.go", "//go:build linux\n\npackage a\n\n// moved\nvar z = `// text, not a comment`\n\nvar u = \"https://example.com\" //nolint\n")
	if err := os.Remove(filepath.Join(dir, "gone.go")); err != nil {
		t.Fatal(err)
	}
	got, err := newComments(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("a kept, moved or deleted comment, a directive and a string count as new: %q", got)
	}

	write("a.go", "package a\n\n// stale, in other words\nvar x = 1 // added\n")
	run("add", "a.go")
	write("b.go", "package a\n\n/* block\nsecond line */\nvar z = 3\n")
	got, err = newComments(dir, "main")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"a.go:3: // stale, in other words", "a.go:4: // added", "b.go:3: /* block"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}

	if _, err := newComments(dir, "no-such-ref"); err == nil {
		t.Error("a base that does not exist is not an error")
	}
}
